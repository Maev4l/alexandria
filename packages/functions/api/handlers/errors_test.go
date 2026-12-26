package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"alexandria.isnan.eu/functions/internal/domain"
)

func TestRespondError_MapsSentinelsToStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"typed not found", domain.ErrLibraryNotFound, http.StatusNotFound},
		{"wrapped not found", fmt.Errorf("wrap: %w", domain.ErrItemNotFound), http.StatusNotFound},
		{"conflict", fmt.Errorf("%w: already shared", domain.ErrConflict), http.StatusConflict},
		{"unavailable", fmt.Errorf("boom: %w", domain.ErrUnavailable), http.StatusBadGateway},
		{"unknown error", errors.New("boom"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)

			respondError(c, tt.err, "Failed.")

			if recorder.Code != tt.want {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.want)
			}
			// A server side failure answers with the caller's message.
			if tt.want >= http.StatusInternalServerError && !strings.Contains(recorder.Body.String(), "Failed.") {
				t.Errorf("%d body %q must carry the fallback message", recorder.Code, recorder.Body.String())
			}
			if strings.Contains(recorder.Body.String(), "boom") {
				t.Errorf("body %q leaks the error", recorder.Body.String())
			}
		})
	}
}
