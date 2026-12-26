package resolvers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

var googleCode = domain.NewBookCode("9782070358724")

// googleServer stands in for Google Books and records what it was asked.
type googleServer struct {
	// Set before the first request.
	searchStatus, volumeStatus int
	searchBody, volumeBody     string

	mu       sync.Mutex
	requests []*http.Request
}

func (s *googleServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r)
	s.mu.Unlock()

	status, body := s.searchStatus, s.searchBody
	if r.URL.Path != "/" && r.URL.Path != "" {
		status, body = s.volumeStatus, s.volumeBody
	}
	if status != 0 {
		w.WriteHeader(status)
	}
	_, _ = w.Write([]byte(body))
}

func (s *googleServer) seen() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func secretKey(context.Context) (string, error) { return "secret", nil }

func googleSourceAt(url string) *googleBooksSource {
	source := NewGoogleBooksSource(secretKey).(*googleBooksSource)
	source.url = url
	return source
}

func googleLookup(t *testing.T, server *googleServer) ports.BookAnswer {
	t.Helper()
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	return googleSourceAt(httpServer.URL).Lookup(context.Background(), googleCode)
}

// googleItem builds a volume that lists the given identifiers, with info merged in.
func googleItem(id string, info map[string]any, identifiers ...string) map[string]any {
	listed := []map[string]any{}
	for _, identifier := range identifiers {
		listed = append(listed, map[string]any{"identifier": identifier})
	}
	volumeInfo := map[string]any{"industryIdentifiers": listed}
	for key, value := range info {
		volumeInfo[key] = value
	}
	return map[string]any{"id": id, "volumeInfo": volumeInfo}
}

func googleJSON(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(body)
}

func googleSearchBody(t *testing.T, items ...map[string]any) string {
	t.Helper()
	return googleJSON(t, map[string]any{"totalItems": len(items), "items": items})
}

// googleFound is a server that knows one book, described by both answers.
func googleFound(t *testing.T, search, volume map[string]any) *googleServer {
	t.Helper()
	return &googleServer{
		searchBody: googleSearchBody(t, googleItem("abc", search, "9782070358724")),
		volumeBody: googleJSON(t, googleItem("abc", volume, "9782070358724")),
	}
}

func TestGoogleBooks_Source(t *testing.T) {
	source := NewGoogleBooksSource(secretKey)

	if source.Name() != "Google" || source.Timeout() != 5*time.Second {
		t.Errorf("name = %q, timeout = %s", source.Name(), source.Timeout())
	}
	if got := source.(*googleBooksSource).url; got != "https://www.googleapis.com/books/v1/volumes" {
		t.Errorf("url = %q", got)
	}
}

func TestGoogleBooks_KeyInHeaderOnly(t *testing.T) {
	server := googleFound(t, map[string]any{"title": "Dune"}, map[string]any{"title": "Dune"})

	googleLookup(t, server)

	requests := server.seen()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	for _, r := range requests {
		if got := r.Header.Get("X-Goog-Api-Key"); got != "secret" {
			t.Errorf("%s: key header = %q", r.URL, got)
		}
		if url := r.URL.String(); strings.Contains(url, "secret") || strings.Contains(url, "key=") {
			t.Errorf("key in URL %s", url)
		}
	}
	if got := requests[0].URL.RawQuery; got != "q=isbn:9782070358724" {
		t.Errorf("search query = %q", got)
	}
	if got := requests[1].URL.String(); got != "/abc?country=FR" {
		t.Errorf("volume request = %q", got)
	}
}

func TestGoogleBooks_NoKeyNoRequest(t *testing.T) {
	server := &googleServer{}
	httpServer := httptest.NewServer(server)
	defer httpServer.Close()

	reads := 0
	unreadable := errors.New("no access")
	source := googleSourceAt(httpServer.URL)
	source.readKey = func(context.Context) (string, error) {
		reads++
		return "", unreadable
	}

	for range 2 {
		answer := source.Lookup(context.Background(), googleCode)
		if answer.Outcome != ports.BookFailed || !errors.Is(answer.Err, unreadable) {
			t.Errorf("answer = %+v", answer)
		}
	}
	if reads != 2 {
		t.Errorf("key reads = %d, want 2", reads)
	}
	if got := len(server.seen()); got != 0 {
		t.Errorf("requests = %d, want 0", got)
	}
}

func TestGoogleBooks_MergesBothAnswers(t *testing.T) {
	long := map[string]any{"title": "Dune", "description": "A much longer summary", "authors": []string{"A"}}
	many := map[string]any{"title": "Dune", "description": "Short", "authors": []string{"A", "B"}}

	for name, server := range map[string]*googleServer{
		"search has the summary": googleFound(t, long, many),
		"volume has the summary": googleFound(t, many, long),
	} {
		t.Run(name, func(t *testing.T) {
			book := googleLookup(t, server).Book

			if book.Summary != "A much longer summary" {
				t.Errorf("summary = %q", book.Summary)
			}
			if !slices.Equal(book.Authors, []string{"A", "B"}) {
				t.Errorf("authors = %v", book.Authors)
			}
		})
	}
}

func TestGoogleBooks_SummaryIsComparedClean(t *testing.T) {
	// The markup makes the first one the longer of the two before cleaning.
	server := googleFound(t,
		map[string]any{"title": "Dune", "description": "<p><b>Court</b></p>"},
		map[string]any{"title": "Dune", "description": "Un peu plus long"})

	if got := googleLookup(t, server).Book.Summary; got != "Un peu plus long" {
		t.Errorf("summary = %q", got)
	}
}

// The search result is still used when the second request fails. The log line is then the only trace
// of why the book lacks a summary or a cover, and it must not hold the key.
func TestGoogleBooks_VolumeRequestFails(t *testing.T) {
	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	defer func() { log.Logger = previous }()

	server := googleFound(t, map[string]any{"title": "Dune"}, nil)
	server.volumeStatus = http.StatusInternalServerError

	answer := googleLookup(t, server)

	if answer.Outcome != ports.BookFound || answer.Book.Title != "Dune" {
		t.Errorf("answer = %+v", answer)
	}
	logged := output.String()
	for _, want := range []string{`"level":"warn"`, `"source":"Google"`, `"volume":"abc"`, `"status":500`} {
		if !strings.Contains(logged, want) {
			t.Errorf("log %q lacks %s", logged, want)
		}
	}
	if strings.Contains(logged, "secret") {
		t.Errorf("the key is in the log: %q", logged)
	}
}

// A volume request that never ends must not take the search result with it: the
// source has to answer before its own limit.
func TestGoogleBooks_VolumeRequestStalls(t *testing.T) {
	release := make(chan struct{})
	search := googleSearchBody(t, googleItem("abc", map[string]any{"title": "Dune"}, "9782070358724"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/abc" {
			<-release
			return
		}
		_, _ = w.Write([]byte(search))
	}))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	answer := googleSourceAt(server.URL).Lookup(ctx, googleCode)

	if answer.Outcome != ports.BookFound || answer.Book.Title != "Dune" {
		t.Errorf("answer = %+v", answer)
	}
	if ctx.Err() != nil {
		t.Error("answered after the limit")
	}
}

func TestGoogleBooks_PicksTheVolumeThatListsTheIsbn(t *testing.T) {
	titled := func(title string) map[string]any { return map[string]any{"title": title} }

	t.Run("the first that lists the ISBN-13", func(t *testing.T) {
		server := &googleServer{
			searchBody: googleSearchBody(t,
				googleItem("one", titled("Other"), "9780000000002"),
				googleItem("two", titled("Second"), "9782070358724"),
				googleItem("three", titled("Third"), "9782070358724")),
			volumeBody: "{}",
		}

		if got := googleLookup(t, server).Book.Title; got != "Second" {
			t.Errorf("title = %q", got)
		}
		if requests := server.seen(); len(requests) != 2 || requests[1].URL.Path != "/two" {
			t.Errorf("requests = %v", requests)
		}
	})

	t.Run("the ISBN-10 alone", func(t *testing.T) {
		server := &googleServer{
			searchBody: googleSearchBody(t, googleItem("one", titled("Dune"), googleCode.Isbn10)),
			volumeBody: "{}",
		}

		if got := googleLookup(t, server).Outcome; got != ports.BookFound {
			t.Errorf("outcome = %q", got)
		}
	})

	t.Run("none", func(t *testing.T) {
		// An identifier that is empty must not match a code without ISBN-10.
		server := &googleServer{
			searchBody: googleSearchBody(t, googleItem("one", titled("Other"), "9780000000002", "")),
		}
		httpServer := httptest.NewServer(server)
		defer httpServer.Close()

		for _, code := range []domain.BookCode{googleCode, domain.NewBookCode("9791026823384")} {
			answer := googleSourceAt(httpServer.URL).Lookup(context.Background(), code)
			if answer.Outcome != ports.BookNotFound {
				t.Errorf("%s: outcome = %q", code.Isbn13, answer.Outcome)
			}
		}
		if got := len(server.seen()); got != 2 {
			t.Errorf("requests = %d, want the two searches only", got)
		}
	})
}

func TestGoogleBooks_Statuses(t *testing.T) {
	for name, tt := range map[string]struct {
		server  *googleServer
		outcome ports.BookOutcome
		status  int
	}{
		"quota":      {&googleServer{searchStatus: 429}, ports.BookFailed, 429},
		"forbidden":  {&googleServer{searchStatus: 403}, ports.BookFailed, 403},
		"error":      {&googleServer{searchStatus: 500}, ports.BookFailed, 500},
		"no item":    {&googleServer{searchBody: `{"totalItems":0}`}, ports.BookNotFound, 200},
		"unreadable": {&googleServer{searchBody: `<html>`}, ports.BookFailed, 200},
	} {
		t.Run(name, func(t *testing.T) {
			answer := googleLookup(t, tt.server)

			if answer.Outcome != tt.outcome || answer.Status != tt.status {
				t.Errorf("answer = %+v", answer)
			}
			if (answer.Err != nil) != (tt.outcome == ports.BookFailed) {
				t.Errorf("err = %v", answer.Err)
			}
		})
	}
}

func TestGoogleBooks_Cover(t *testing.T) {
	links := func(thumbnail, small string) map[string]any {
		return map[string]any{
			"title":      "Dune",
			"imageLinks": map[string]any{"thumbnail": thumbnail, "smallThumbnail": small},
		}
	}
	bare := map[string]any{"title": "Dune"}

	for name, tt := range map[string]struct {
		search, volume map[string]any
		want           string
	}{
		"thumbnail first":          {links("https://big", "https://small"), bare, "https://big"},
		"small thumbnail":          {links("", "https://small"), bare, "https://small"},
		"search before volume":     {links("", "https://small"), links("https://big", ""), "https://small"},
		"volume when search lacks": {bare, links("https://big", ""), "https://big"},
		"always https":             {links("http://big/c?a=1", ""), bare, "https://big/c?a=1"},
		"no links":                 {bare, bare, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := googleLookup(t, googleFound(t, tt.search, tt.volume)).Book.PictureUrl; got != tt.want {
				t.Errorf("PictureUrl = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGoogleBooks_TitleWithoutSubtitle(t *testing.T) {
	info := map[string]any{"title": "Dune", "subtitle": "roman"}

	answer := googleLookup(t, googleFound(t, info, info))

	if answer.Book.Title != "Dune" {
		t.Errorf("title = %q", answer.Book.Title)
	}
}

func TestGoogleBooks_StalledBody(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	answer := googleSourceAt(server.URL).Lookup(ctx, googleCode)

	if answer.Outcome != ports.BookFailed || !errors.Is(answer.Err, context.DeadlineExceeded) {
		t.Errorf("answer = %+v", answer)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("elapsed = %s", elapsed)
	}
}
