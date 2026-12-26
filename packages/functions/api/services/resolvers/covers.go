package resolvers

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
)

const (
	coverTimeout = 5 * time.Second
	// Amazon answers 200 with a 43-byte picture when it has no cover, while a real
	// cover weighs several kilobytes. Anything smaller than this is not one.
	amazonMinCoverBytes = 1000
)

// coverSource is a site that serves covers at an address built from the ISBN. It
// gives nothing else about the book.
type coverSource struct {
	name   string
	client *http.Client
	url    string
	// path returns the address of the cover under url, or "" when the site cannot
	// be asked about this book.
	path func(code domain.BookCode) string
	// check reads a 200 answer: false without an error means that there is no cover.
	check func(response *http.Response) (bool, error)
}

// NewOpenLibrarySource returns the Open Library covers source.
func NewOpenLibrarySource() ports.BookSource {
	return &coverSource{
		name:   "Open Library",
		client: &http.Client{},
		url:    "https://covers.openlibrary.org",
		path: func(code domain.BookCode) string {
			// Without default=false a missing cover is a blank picture instead of a 404.
			return "/b/isbn/" + code.Isbn13 + "-L.jpg?default=false"
		},
		check: isPicture,
	}
}

// NewAmazonSource returns the Amazon covers source.
func NewAmazonSource() ports.BookSource {
	return &coverSource{
		name:   "Amazon",
		client: &http.Client{},
		url:    "https://images-na.ssl-images-amazon.com",
		path: func(code domain.BookCode) string {
			// Amazon files books under their ISBN-10, which 979 codes do not have.
			if code.Isbn10 == "" {
				return ""
			}
			return "/images/P/" + code.Isbn10 + ".08.LZZZZZZZ.jpg"
		},
		check: isAmazonCover,
	}
}

func (s *coverSource) Name() string { return s.name }

func (s *coverSource) Timeout() time.Duration { return coverTimeout }

func (s *coverSource) Lookup(ctx context.Context, code domain.BookCode) ports.BookAnswer {
	path := s.path(code)
	if path == "" {
		return ports.BookAnswer{Outcome: ports.BookSkipped}
	}
	address := s.url + path

	response, err := get(ctx, s.client, address, nil)
	if err != nil {
		return failed(0, err)
	}
	defer func() { _ = response.Body.Close() }()

	status := response.StatusCode
	notFound := ports.BookAnswer{Outcome: ports.BookNotFound, Status: status}
	switch {
	case status == http.StatusNotFound:
		return notFound
	case status != http.StatusOK:
		return failed(status, fmt.Errorf("unexpected status %d", status))
	}

	found, err := s.check(response)
	if err != nil {
		return failed(status, err)
	}
	if !found {
		return notFound
	}
	// The address asked for, not the one a redirect led to: where a site stores its
	// pictures may change.
	return ports.BookAnswer{
		Outcome: ports.BookFound,
		Status:  status,
		Book:    domain.BookRecord{PictureUrl: address},
	}
}

// isPicture refuses anything but a picture: an error or robot check page served
// with a 200 would otherwise become the cover of the book.
func isPicture(response *http.Response) (bool, error) {
	contentType := response.Header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "image/") {
		return false, fmt.Errorf("unexpected content type %q", contentType)
	}
	return true, nil
}

func isAmazonCover(response *http.Response) (bool, error) {
	if found, err := isPicture(response); !found {
		return false, err
	}
	// The size is measured rather than taken from Content-Length, which may be
	// missing. Only as much as needed to decide is read.
	start, err := io.ReadAll(io.LimitReader(response.Body, amazonMinCoverBytes))
	if err != nil {
		return false, fmt.Errorf("reading the picture: %w", err)
	}
	return len(start) >= amazonMinCoverBytes, nil
}
