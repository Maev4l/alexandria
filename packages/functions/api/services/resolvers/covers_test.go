package resolvers

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
)

var coverCode = domain.NewBookCode("9782070358724")

// coverServer stands in for a cover site: it answers every request the same way
// and records the addresses asked for.
type coverServer struct {
	*httptest.Server

	mu       sync.Mutex
	requests []string
}

func newCoverServer(t *testing.T, status int, contentType string, size int) *coverServer {
	t.Helper()
	server := &coverServer{}
	server.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.mu.Lock()
		server.requests = append(server.requests, r.URL.RequestURI())
		server.mu.Unlock()

		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write(bytes.Repeat([]byte{'x'}, size))
	}))
	t.Cleanup(server.Close)
	return server
}

func (s *coverServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func openLibraryAt(url string) *coverSource {
	source := NewOpenLibrarySource().(*coverSource)
	source.url = url
	return source
}

func amazonAt(url string) *coverSource {
	source := NewAmazonSource().(*coverSource)
	source.url = url
	return source
}

// checkCover compares the whole answer, so that a cover source never fills
// anything but the address of the picture.
func checkCover(t *testing.T, answer ports.BookAnswer, outcome ports.BookOutcome, status int, address string) {
	t.Helper()
	if answer.Outcome != outcome || answer.Status != status {
		t.Errorf("outcome, status = %q, %d, want %q, %d (err: %v)",
			answer.Outcome, answer.Status, outcome, status, answer.Err)
	}
	if want := (domain.BookRecord{PictureUrl: address}); !reflect.DeepEqual(answer.Book, want) {
		t.Errorf("book = %+v, want %+v", answer.Book, want)
	}
	if (answer.Err != nil) != (outcome == ports.BookFailed) {
		t.Errorf("err = %v with outcome %q", answer.Err, outcome)
	}
}

func TestCoverSources(t *testing.T) {
	tests := []struct {
		source  ports.BookSource
		name    string
		timeout time.Duration
	}{
		{NewOpenLibrarySource(), "Open Library", 5 * time.Second},
		{NewAmazonSource(), "Amazon", 5 * time.Second},
	}
	for _, tt := range tests {
		if tt.source.Name() != tt.name || tt.source.Timeout() != tt.timeout {
			t.Errorf("name, timeout = %q, %v, want %q, %v",
				tt.source.Name(), tt.source.Timeout(), tt.name, tt.timeout)
		}
	}
}

func TestOpenLibrary(t *testing.T) {
	const path = "/b/isbn/9782070358724-L.jpg?default=false"

	tests := []struct {
		name        string
		status      int
		contentType string
		outcome     ports.BookOutcome
	}{
		{"cover", http.StatusOK, "image/jpeg", ports.BookFound},
		{"no cover", http.StatusNotFound, "text/plain", ports.BookNotFound},
		{"server error", http.StatusInternalServerError, "text/plain", ports.BookFailed},
		{"a page instead of a picture", http.StatusOK, "text/html", ports.BookFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newCoverServer(t, tt.status, tt.contentType, 20_000)

			answer := openLibraryAt(server.URL).Lookup(context.Background(), coverCode)

			address := ""
			if tt.outcome == ports.BookFound {
				address = server.URL + path
			}
			checkCover(t, answer, tt.outcome, tt.status, address)
			if got := server.seen(); !slices.Equal(got, []string{path}) {
				t.Errorf("requests = %q, want %q", got, path)
			}
		})
	}
}

func TestOpenLibrary_FollowsRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/archive.jpg" {
			http.Redirect(w, r, "/archive.jpg", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("picture"))
	}))
	defer server.Close()

	answer := openLibraryAt(server.URL).Lookup(context.Background(), coverCode)

	// The address it redirects to is a storage detail that may move.
	checkCover(t, answer, ports.BookFound, http.StatusOK,
		server.URL+"/b/isbn/9782070358724-L.jpg?default=false")
}

func TestAmazon(t *testing.T) {
	const path = "/images/P/2070358720.08.LZZZZZZZ.jpg"

	tests := []struct {
		status      int
		contentType string
		size        int
		outcome     ports.BookOutcome
	}{
		{http.StatusOK, "image/jpeg", 20_000, ports.BookFound},
		{http.StatusOK, "image/jpeg", 1000, ports.BookFound},
		{http.StatusOK, "image/jpeg", 999, ports.BookNotFound},
		// The "no cover" picture.
		{http.StatusOK, "image/gif", 43, ports.BookNotFound},
		{http.StatusNotFound, "text/html", 2000, ports.BookNotFound},
		{http.StatusServiceUnavailable, "text/html", 2000, ports.BookFailed},
		{http.StatusOK, "text/html", 2000, ports.BookFailed},
	}
	for _, tt := range tests {
		name := strconv.Itoa(tt.status) + " " + tt.contentType + " " + strconv.Itoa(tt.size)
		t.Run(name, func(t *testing.T) {
			server := newCoverServer(t, tt.status, tt.contentType, tt.size)

			answer := amazonAt(server.URL).Lookup(context.Background(), coverCode)

			address := ""
			if tt.outcome == ports.BookFound {
				address = server.URL + path
			}
			checkCover(t, answer, tt.outcome, tt.status, address)
			if got := server.seen(); !slices.Equal(got, []string{path}) {
				t.Errorf("requests = %q, want %q", got, path)
			}
		})
	}
}

func TestAmazon_BrokenBody(t *testing.T) {
	// The announced length is never reached, so the size of the picture is unknown.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Length", "20000")
		_, _ = w.Write([]byte("cut"))
	}))
	defer server.Close()

	answer := amazonAt(server.URL).Lookup(context.Background(), coverCode)

	checkCover(t, answer, ports.BookFailed, http.StatusOK, "")
}

func TestAmazon_SkippedWithoutIsbn10(t *testing.T) {
	server := newCoverServer(t, http.StatusOK, "image/jpeg", 20_000)

	answer := amazonAt(server.URL).Lookup(context.Background(), domain.NewBookCode("9791026823384"))

	checkCover(t, answer, ports.BookSkipped, 0, "")
	if got := server.seen(); len(got) != 0 {
		t.Errorf("requests = %q, want none", got)
	}
}

func TestOpenLibrary_Unreachable(t *testing.T) {
	server := newCoverServer(t, http.StatusOK, "image/jpeg", 20_000)
	server.Close()

	answer := openLibraryAt(server.URL).Lookup(context.Background(), coverCode)

	checkCover(t, answer, ports.BookFailed, 0, "")
}
