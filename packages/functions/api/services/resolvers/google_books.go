package resolvers

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
	"github.com/rs/zerolog/log"
)

const (
	googleBooksTimeout = 5 * time.Second
	// googleVolumeReserve is what the second request leaves of the time limit, so that
	// the search result can still be returned in time when that request hangs.
	googleVolumeReserve = 200 * time.Millisecond
)

type googleBooksSource struct {
	client  *http.Client
	url     string
	readKey func(ctx context.Context) (string, error)
}

type googleImageLinks struct {
	Thumbnail      string `json:"thumbnail"`
	SmallThumbnail string `json:"smallThumbnail"`
}

// googleVolume is one book, as both the search and the volume request describe it.
type googleVolume struct {
	Id         string `json:"id"`
	VolumeInfo struct {
		Title       string   `json:"title"`
		Authors     []string `json:"authors"`
		Description string   `json:"description"`
		Identifiers []struct {
			Identifier string `json:"identifier"`
		} `json:"industryIdentifiers"`
		ImageLinks googleImageLinks `json:"imageLinks"`
	} `json:"volumeInfo"`
}

type googleVolumes struct {
	Total int            `json:"totalItems"`
	Items []googleVolume `json:"items"`
}

// NewGoogleBooksSource returns the Google Books source. readKey is called on every
// lookup: caching is its job.
func NewGoogleBooksSource(readKey func(ctx context.Context) (string, error)) ports.BookSource {
	return &googleBooksSource{
		client:  &http.Client{},
		url:     "https://www.googleapis.com/books/v1/volumes",
		readKey: readKey,
	}
}

func (s *googleBooksSource) Name() string { return "Google" }

func (s *googleBooksSource) Timeout() time.Duration { return googleBooksTimeout }

func (s *googleBooksSource) Lookup(ctx context.Context, code domain.BookCode) ports.BookAnswer {
	// Without a key the request would use the public quota, which is shared by
	// everyone and usually used up.
	key, err := s.readKey(ctx)
	if err != nil {
		return failed(0, fmt.Errorf("reading the Google Books key: %w", err))
	}
	// A header, unlike a query parameter, does not show up in errors and logs.
	header := http.Header{}
	header.Set("X-Goog-Api-Key", key)

	var search googleVolumes
	status, err := s.read(ctx, s.url+"?q=isbn:"+code.Isbn13, header, &search)
	if err != nil {
		return failed(status, err)
	}

	// A volume about another book must not put its summary or cover under this one.
	index := slices.IndexFunc(search.Items, func(v googleVolume) bool { return listsIsbn(v, code) })
	if search.Total == 0 || index < 0 {
		return ports.BookAnswer{Outcome: ports.BookNotFound, Status: status}
	}

	found := search.Items[index]
	return ports.BookAnswer{
		Outcome: ports.BookFound,
		Status:  status,
		Book:    googleRecord(found, s.volume(ctx, found.Id, header)),
	}
}

// volume reads the volume on its own, which sometimes says more than the search.
// It is only a complement: when it fails, the volume returned is empty.
func (s *googleBooksSource) volume(ctx context.Context, id string, header http.Header) googleVolume {
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-googleVolumeReserve))
		defer cancel()
	}

	// country replaces the location that Google guesses from the caller's address,
	// which for a Lambda is that of a data centre.
	var volume googleVolume
	if status, err := s.read(ctx, s.url+"/"+url.PathEscape(id)+"?country=FR", header, &volume); err != nil {
		// The lookup still reports Google as found, so without this line nothing would explain
		// a missing summary or cover. The status is 0 when no HTTP answer came.
		log.Warn().Err(err).Str("source", s.Name()).Str("volume", id).Int("status", status).
			Msg("Google Books: volume request failed, using the search result alone")
		// A partly decoded answer is not used.
		return googleVolume{}
	}
	return volume
}

// read decodes the JSON answer to one request into target. The status is 0 when no
// HTTP answer came.
func (s *googleBooksSource) read(ctx context.Context, address string, header http.Header, target any) (int, error) {
	response, err := get(ctx, s.client, address, header)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()

	// A refusal, such as a used up quota, says nothing about the book.
	if response.StatusCode != http.StatusOK {
		return response.StatusCode, fmt.Errorf("unexpected status %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(target); err != nil {
		return response.StatusCode, fmt.Errorf("reading the answer: %w", err)
	}
	return response.StatusCode, nil
}

func listsIsbn(volume googleVolume, code domain.BookCode) bool {
	for _, listed := range volume.VolumeInfo.Identifiers {
		// A 979 code has no ISBN-10, and the empty form must not match anything.
		if listed.Identifier != "" &&
			(listed.Identifier == code.Isbn13 || strings.EqualFold(listed.Identifier, code.Isbn10)) {
			return true
		}
	}
	return false
}

// googleRecord merges the two descriptions of a book. Neither is always the fuller
// one, so the longer summary and the longer author list are kept.
func googleRecord(search, volume googleVolume) domain.BookRecord {
	first, second := search.VolumeInfo, volume.VolumeInfo

	// Compared once cleaned, so that markup does not count as text.
	summary := cleanSummary(first.Description)
	if other := cleanSummary(second.Description); utf8.RuneCountInString(other) > utf8.RuneCountInString(summary) {
		summary = other
	}

	authors := cleanNames(first.Authors)
	if other := cleanNames(second.Authors); len(other) > len(authors) {
		authors = other
	}

	cover := cmp.Or(
		first.ImageLinks.Thumbnail, first.ImageLinks.SmallThumbnail,
		second.ImageLinks.Thumbnail, second.ImageLinks.SmallThumbnail,
	)
	// The web client is served over https and Google still hands out http addresses.
	if rest, ok := strings.CutPrefix(cover, "http://"); ok {
		cover = "https://" + rest
	}

	return domain.BookRecord{
		// The subtitle is a separate field, deliberately not read.
		Title:      cmp.Or(cleanText(first.Title), cleanText(second.Title)),
		Authors:    authors,
		Summary:    summary,
		PictureUrl: cover,
	}
}

// cleanNames tidies names and drops those that hold nothing.
func cleanNames(names []string) []string {
	var cleaned []string
	for _, name := range names {
		if name = cleanText(name); name != "" {
			cleaned = append(cleaned, name)
		}
	}
	return cleaned
}
