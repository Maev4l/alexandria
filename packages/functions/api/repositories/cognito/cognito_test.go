package cognito

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"alexandria.isnan.eu/functions/internal/domain"
)

// The emulator cannot parse the production ListUsers filter, so the not-found mapping is
// pinned against a local HTTP server answering an empty page, reached through the SDK's
// endpoint override instead of a production seam.
func TestGetUserIdFromUserName_NoMatchingUser_WrapsUserNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_, _ = w.Write([]byte(`{"Users":[]}`))
	}))
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL", srv.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")

	_, err := NewIdp("eu-central-1").GetUserIdFromUserName("nobody@example.com")
	if !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("err = %v, want it to wrap domain.ErrUserNotFound", err)
	}
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want it to be a domain.ErrNotFound so the API answers 404", err)
	}
}
