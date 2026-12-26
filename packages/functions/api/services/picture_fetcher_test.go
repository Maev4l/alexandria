package services

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// pictureServer is a stand-in for a cover site: it answers every request the same way and counts them.
func pictureServer(t *testing.T, status int, contentType string, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	requests := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func TestFetchPicture_FetchesDirectly(t *testing.T) {
	picture := []byte{0xFF, 0xD8, 0xFF, 0xE0}
	server, requests := pictureServer(t, http.StatusOK, "image/jpeg", picture)

	got, err := fetchPicture(server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(got, picture) {
		t.Errorf("got %v, want %v", got, picture)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("the server saw %d requests, want 1", n)
	}
}

func TestFetchPicture_RejectsNon2xx(t *testing.T) {
	server, _ := pictureServer(t, http.StatusNotFound, "image/jpeg", nil)
	if _, err := fetchPicture(server.URL); err == nil {
		t.Error("want an error")
	}
}

func TestFetchPicture_RejectsHTML(t *testing.T) {
	server, _ := pictureServer(t, http.StatusOK, "text/html", []byte("<html></html>"))
	if _, err := fetchPicture(server.URL); err == nil {
		t.Error("want an error")
	}
}

// The address is typed by the user, so one that does not parse must come back as an error: the
// picture fetch is best-effort and a panic would lose the whole item.
func TestFetchPicture_RejectsMalformedURL(t *testing.T) {
	for _, address := range []string{"https://exa mple/x.jpg", "http://host/%zz"} {
		if _, err := fetchPicture(address); err == nil {
			t.Errorf("%q: want an error", address)
		}
	}
}

// The lookup accepts a cover that takes up to 5 s to answer. A shorter limit here would lose, with
// only a line in the logs, a cover that the reader has just seen on the results screen.
func TestFetchPicture_WaitsForSlowCover(t *testing.T) {
	t.Parallel()
	const slowestAcceptedCover = 5 * time.Second
	picture := []byte{0xFF, 0xD8, 0xFF, 0xE0}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(slowestAcceptedCover)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(picture)
	}))
	t.Cleanup(server.Close)

	got, err := fetchPicture(server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(got, picture) {
		t.Errorf("got %v, want %v", got, picture)
	}
}
