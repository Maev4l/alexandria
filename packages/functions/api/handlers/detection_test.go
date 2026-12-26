package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"alexandria.isnan.eu/functions/internal/domain"
	"github.com/gin-gonic/gin"
)

// detect posts a detection request to the handler, served by s.
func detect(s *stubServices, payload string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/detections", strings.NewReader(payload))
	NewHTTPHandler(s).RequestDetection(c)
	return recorder
}

func detectBook(s *stubServices, code string) *httptest.ResponseRecorder {
	return detect(s, fmt.Sprintf(`{"type":0,"code":%q}`, code))
}

// onlyBook returns the single book of a successful answer.
func onlyBook(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	books, _ := decodeBody(t, recorder)["detectedBooks"].([]any)
	if len(books) != 1 {
		t.Fatalf("body %q must hold exactly one book", recorder.Body.String())
	}
	book, _ := books[0].(map[string]any)
	return book
}

func TestDetectBook_OneBook(t *testing.T) {
	cover := "https://covers.example/dune.jpg"
	// The same book, asked for with either form of its ISBN.
	for _, code := range []string{"9780441013593", "0441013597"} {
		t.Run(code, func(t *testing.T) {
			s := &stubServices{book: &domain.ResolvedBook{
				Id:         "9780441013593",
				Title:      "Dune",
				Authors:    []string{"Frank Herbert"},
				Summary:    "Arrakis",
				PictureUrl: &cover,
				Source:     "BnF, Google",
			}}

			book := onlyBook(t, detectBook(s, code))

			if s.gotCode != code {
				t.Errorf("code looked up = %q, want %q", s.gotCode, code)
			}
			want := map[string]any{
				"id":         "9780441013593",
				"title":      "Dune",
				"summary":    "Arrakis",
				"pictureUrl": cover,
				"isbn":       code,
				"source":     "BnF, Google",
			}
			for key, value := range want {
				if book[key] != value {
					t.Errorf("%s = %v, want %v", key, book[key], value)
				}
			}
			authors, _ := book["authors"].([]any)
			if len(authors) != 1 || authors[0] != "Frank Herbert" {
				t.Errorf("authors = %v, want [Frank Herbert]", book["authors"])
			}
			if _, present := book["error"]; present {
				t.Errorf("a book carries no error: %v", book)
			}
		})
	}
}

func TestDetectBook_NoCover(t *testing.T) {
	s := &stubServices{book: &domain.ResolvedBook{Id: "9780441013593", Title: "Dune", Authors: []string{}}}

	book := onlyBook(t, detectBook(s, "9780441013593"))

	if _, present := book["pictureUrl"]; present {
		t.Errorf("pictureUrl present without a cover: %v", book)
	}
	if authors, ok := book["authors"].([]any); !ok || len(authors) != 0 {
		t.Errorf("authors = %v, want []", book["authors"])
	}
}

func TestDetectBook_Unknown(t *testing.T) {
	recorder := detectBook(&stubServices{}, "9780441013593")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if got, want := recorder.Body.String(), `{"detectedBooks":[]}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestDetectBook_SourcesFailed(t *testing.T) {
	s := &stubServices{bookErr: fmt.Errorf("book sources %w", domain.ErrUnavailable)}

	recorder := detectBook(s, "9780441013593")

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", recorder.Code)
	}
	want := "The book sources did not answer. Try again in a moment."
	if got := decodeBody(t, recorder)["message"]; got != want {
		t.Errorf("message = %v, want %q", got, want)
	}
}

func TestDetectVideo_ResponseIsUnchanged(t *testing.T) {
	msg := "No movies found for title: Dune"
	s := &stubServices{videos: []domain.ResolvedVideo{{Source: "TMDB", Error: &msg}}}

	recorder := detect(s, `{"type":1,"title":"Dune"}`)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	body := decodeBody(t, recorder)
	if _, present := body["detectedBooks"]; present {
		t.Errorf("a film answer has no books: %v", body)
	}
	videos, _ := body["detectedVideos"].([]any)
	if len(videos) != 1 {
		t.Fatalf("detectedVideos = %v, want one film", body["detectedVideos"])
	}
	video, _ := videos[0].(map[string]any)
	if video["source"] != "TMDB" || video["error"] != msg {
		t.Errorf("film = %v, want its source and error", video)
	}
}
