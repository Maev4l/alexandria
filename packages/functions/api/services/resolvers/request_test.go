package resolvers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/api/ports"
)

func TestIsTimeout(t *testing.T) {
	// The server answers only once the test is over, so the client always gives up first.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-release
	}))
	defer server.Close()
	defer close(release)

	response, clientErr := (&http.Client{Timeout: 10 * time.Millisecond}).Get(server.URL)
	if clientErr == nil {
		_ = response.Body.Close()
		t.Fatal("want the client to time out")
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"deadline", context.DeadlineExceeded, true},
		{"wrapped deadline", fmt.Errorf("lookup: %w", context.DeadlineExceeded), true},
		{"client timeout", clientErr, true},
		{"another error", errors.New("boom"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isTimeout(tt.err); got != tt.want {
				t.Errorf("isTimeout(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestGet(t *testing.T) {
	var received http.Header
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received = r.Header.Clone()
	}))
	defer server.Close()

	header := http.Header{}
	header.Set("X-Goog-Api-Key", "secret")

	response, err := get(context.Background(), server.Client(), server.URL, header)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	_ = response.Body.Close()

	if got := received.Get("X-Goog-Api-Key"); got != "secret" {
		t.Errorf("header = %q, want %q", got, "secret")
	}
	if got := received.Get("User-Agent"); got == "" || strings.HasPrefix(got, "Go-http-client") {
		t.Errorf("User-Agent = %q, want a browser one", got)
	}
	// The caller's header is reused across requests, so it must not be altered.
	if header.Get("User-Agent") != "" {
		t.Error("get changed the caller's header")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if response, err := get(ctx, server.Client(), server.URL, nil); !errors.Is(err, context.Canceled) {
		if response != nil {
			_ = response.Body.Close()
		}
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestFailed(t *testing.T) {
	cause := errors.New("boom")

	answer := failed(503, cause)

	if answer.Outcome != ports.BookFailed || answer.Status != 503 || !errors.Is(answer.Err, cause) {
		t.Errorf("failed(503, boom) = %+v", answer)
	}
}
