package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// fakeSource stands for a source of books, so that the tests decide who answers,
// when, and with what.
type fakeSource struct {
	name    string
	timeout time.Duration
	answer  ports.BookAnswer
	delay   time.Duration // answers after this long
	release chan struct{} // when set, answers only once closed
	deaf    bool          // ignores its context while waiting
	stopped chan struct{} // closed when the context ends the wait
}

func (f *fakeSource) Name() string           { return f.name }
func (f *fakeSource) Timeout() time.Duration { return f.timeout }

func (f *fakeSource) Lookup(ctx context.Context, _ domain.BookCode) ports.BookAnswer {
	time.Sleep(f.delay)
	if f.release == nil {
		return f.answer
	}
	if f.deaf {
		<-f.release
		return f.answer
	}
	select {
	case <-f.release:
		return f.answer
	case <-ctx.Done():
		close(f.stopped)
		return ports.BookAnswer{Outcome: ports.BookFailed, Err: ctx.Err()}
	}
}

func source(name string, answer ports.BookAnswer) *fakeSource {
	return &fakeSource{name: name, timeout: 5 * time.Second, answer: answer}
}

// blocked never answers: only the end of its context gets rid of it.
func blocked(name string) *fakeSource {
	f := source(name, ports.BookAnswer{})
	f.release = make(chan struct{})
	f.stopped = make(chan struct{})
	return f
}

func found(book domain.BookRecord) ports.BookAnswer {
	return ports.BookAnswer{Outcome: ports.BookFound, Book: book, Status: 200}
}

var (
	notFound = ports.BookAnswer{Outcome: ports.BookNotFound, Status: 200}
	broken   = ports.BookAnswer{Outcome: ports.BookFailed, Status: 500, Err: errors.New("boom")}
	skipped  = ports.BookAnswer{Outcome: ports.BookSkipped}
)

var googleComplete = domain.BookRecord{
	Title:      "G title",
	Authors:    []string{"G"},
	Summary:    "G summary",
	PictureUrl: "https://g",
}

var testCode = domain.NewBookCode("9782207304662")

// lookup runs lookupBook and fails the test instead of hanging when it waits for a
// source it should have left behind.
func lookup(t *testing.T, sources bookSources) (*domain.ResolvedBook, error) {
	t.Helper()
	type result struct {
		book *domain.ResolvedBook
		err  error
	}
	done := make(chan result, 1)
	go func() {
		book, err := lookupBook(testCode, sources)
		done <- result{book, err}
	}()
	select {
	case r := <-done:
		return r.book, r.err
	case <-time.After(time.Second):
		t.Fatal("lookupBook did not return within 1 s")
		return nil, nil
	}
}

func mustFind(t *testing.T, sources bookSources) *domain.ResolvedBook {
	t.Helper()
	book, err := lookup(t, sources)
	if err != nil {
		t.Fatalf("lookupBook: %v", err)
	}
	if book == nil {
		t.Fatal("lookupBook: no book")
	}
	return book
}

func cover(book *domain.ResolvedBook) string {
	if book.PictureUrl == nil {
		return ""
	}
	return *book.PictureUrl
}

func assertGoogleAlone(t *testing.T, book *domain.ResolvedBook) {
	t.Helper()
	url := "https://g"
	want := &domain.ResolvedBook{
		Id:         "9782207304662",
		Title:      "G title",
		Authors:    []string{"G"},
		Summary:    "G summary",
		PictureUrl: &url,
		Source:     "Google",
	}
	if !reflect.DeepEqual(book, want) {
		t.Errorf("book = %+v (cover %q), want %+v", book, cover(book), want)
	}
}

func TestLookupBook_GoogleCompleteWinsWithoutWaiting(t *testing.T) {
	bnf, openLibrary, amazon := blocked("BnF"), blocked("Open Library"), blocked("Amazon")

	book := mustFind(t, bookSources{bnf, source("Google", found(googleComplete)), openLibrary, amazon})

	assertGoogleAlone(t, book)
	for _, f := range []*fakeSource{bnf, openLibrary, amazon} {
		select {
		case <-f.stopped:
		case <-time.After(time.Second):
			t.Errorf("the context of %s was not cancelled", f.name)
		}
	}
}

func TestLookupBook_GoogleCompleteWinsAfterBnf(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{
		Title: "BnF title", Authors: []string{"BnF author"}, Summary: "A much longer BnF summary",
	}))
	google := source("Google", found(googleComplete))
	google.delay = 20 * time.Millisecond

	book := mustFind(t, bookSources{bnf, google, source("Open Library", notFound), source("Amazon", notFound)})

	assertGoogleAlone(t, book)
}

func TestLookupBook_BnfFirstOtherwise(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "Le zoo", Authors: []string{"Scott Snyder"}}))
	google := source("Google", found(domain.BookRecord{Title: "Zoo", Authors: []string{"S. Snyder"}, Summary: "G summary"}))

	book := mustFind(t, bookSources{bnf, google, source("Open Library", notFound), source("Amazon", notFound)})

	if book.Title != "Le zoo" || !reflect.DeepEqual(book.Authors, []string{"Scott Snyder"}) {
		t.Errorf("title, authors = %q, %v", book.Title, book.Authors)
	}
	if book.Summary != "G summary" {
		t.Errorf("summary = %q", book.Summary)
	}
	if book.Source != "BnF, Google" {
		t.Errorf("source = %q", book.Source)
	}
}

func TestLookupBook_TitleAndAuthorsAreSeparate(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "BnF title"}))
	google := source("Google", found(domain.BookRecord{Title: "G title", Authors: []string{"G"}}))

	book := mustFind(t, bookSources{bnf, google, source("Open Library", notFound), source("Amazon", notFound)})

	if book.Title != "BnF title" || !reflect.DeepEqual(book.Authors, []string{"G"}) {
		t.Errorf("title, authors = %q, %v", book.Title, book.Authors)
	}
}

func TestLookupBook_LongestSummary(t *testing.T) {
	tests := []struct{ name, bnf, google, want, source string }{
		{"BnF longer", "the longer BnF one", "short", "the longer BnF one", "BnF"},
		{"Google longer", "short", "the longer Google one", "the longer Google one", "BnF, Google"},
		{"equal", "from BnF", "from Goo", "from BnF", "BnF"},
		// Characters count, not bytes: the accented one is heavier but shorter.
		{"accents", "éééé", "abcde", "abcde", "BnF, Google"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bnf := source("BnF", found(domain.BookRecord{Title: "T", Authors: []string{"A"}, Summary: tt.bnf}))
			google := source("Google", found(domain.BookRecord{Summary: tt.google}))

			book := mustFind(t, bookSources{bnf, google, source("Open Library", notFound), source("Amazon", notFound)})

			if book.Summary != tt.want || book.Source != tt.source {
				t.Errorf("summary, source = %q, %q, want %q, %q", book.Summary, book.Source, tt.want, tt.source)
			}
		})
	}
}

func TestLookupBook_CoverOrder(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "T"}))
	openLibrary := source("Open Library", found(domain.BookRecord{PictureUrl: "https://ol"}))
	// Amazon answers first: the order of the answers must not decide.
	openLibrary.delay = 20 * time.Millisecond
	amazon := source("Amazon", found(domain.BookRecord{PictureUrl: "https://a"}))

	book := mustFind(t, bookSources{bnf, source("Google", notFound), openLibrary, amazon})

	if cover(book) != "https://ol" || book.Source != "BnF, Open Library" {
		t.Errorf("cover, source = %q, %q", cover(book), book.Source)
	}
}

func TestLookupBook_CoverFallsBackToAmazon(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "T"}))
	amazon := source("Amazon", found(domain.BookRecord{PictureUrl: "https://a"}))
	amazon.delay = 20 * time.Millisecond

	book := mustFind(t, bookSources{bnf, source("Google", notFound), source("Open Library", broken), amazon})

	if cover(book) != "https://a" || book.Source != "BnF, Amazon" {
		t.Errorf("cover, source = %q, %q", cover(book), book.Source)
	}
}

func TestLookupBook_DoesNotWaitForAmazon(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "T"}))
	openLibrary := source("Open Library", found(domain.BookRecord{PictureUrl: "https://ol"}))

	book := mustFind(t, bookSources{bnf, source("Google", notFound), openLibrary, blocked("Amazon")})

	if cover(book) != "https://ol" {
		t.Errorf("cover = %q", cover(book))
	}
}

func TestLookupBook_DoesNotWaitForCoversWithGoogleCover(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "T"}))
	google := source("Google", found(domain.BookRecord{Title: "G title", Authors: []string{"G"}, PictureUrl: "https://g"}))

	book := mustFind(t, bookSources{bnf, google, blocked("Open Library"), blocked("Amazon")})

	if cover(book) != "https://g" {
		t.Errorf("cover = %q", cover(book))
	}
}

func TestLookupBook_DoesNotWaitForCoversWithoutTitle(t *testing.T) {
	book, err := lookup(t, bookSources{
		source("BnF", notFound), source("Google", notFound), blocked("Open Library"), blocked("Amazon"),
	})

	if book != nil || err != nil {
		t.Errorf("lookupBook = %+v, %v, want nil, nil", book, err)
	}
}

func TestLookupBook_Unknown(t *testing.T) {
	book, err := lookup(t, bookSources{
		source("BnF", notFound),
		source("Google", notFound),
		source("Open Library", found(domain.BookRecord{PictureUrl: "https://ol"})),
		source("Amazon", notFound),
	})

	if book != nil || err != nil {
		t.Errorf("lookupBook = %+v, %v, want nil, nil", book, err)
	}
}

func TestLookupBook_FailedWithoutTitle(t *testing.T) {
	tests := []struct {
		name        string
		bnf, google ports.BookAnswer
	}{
		{"Google failed", notFound, broken},
		{"BnF failed", broken, notFound},
		{"both failed", broken, broken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			book, err := lookup(t, bookSources{
				source("BnF", tt.bnf), source("Google", tt.google),
				source("Open Library", notFound), source("Amazon", notFound),
			})

			if book != nil || !errors.Is(err, domain.ErrUnavailable) {
				t.Errorf("lookupBook = %+v, %v, want domain.ErrUnavailable", book, err)
			}
		})
	}
}

func TestLookupBook_TitleSurvivesAFailure(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "BnF title"}))

	book := mustFind(t, bookSources{
		bnf, source("Google", broken), source("Open Library", broken), source("Amazon", broken),
	})

	if book.Title != "BnF title" || book.Source != "BnF" {
		t.Errorf("title, source = %q, %q", book.Title, book.Source)
	}
}

func TestLookupBook_HangingSourceEndsAtItsLimit(t *testing.T) {
	bnf := blocked("BnF")
	bnf.deaf = true
	bnf.timeout = 20 * time.Millisecond
	defer close(bnf.release)

	book, err := lookup(t, bookSources{
		bnf, source("Google", notFound), source("Open Library", notFound), source("Amazon", notFound),
	})

	if book != nil || !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("lookupBook = %+v, %v, want domain.ErrUnavailable", book, err)
	}
}

func TestLookupBook_CutsToSaveLimits(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{
		Title:   strings.Repeat("abcd ", 30),
		Summary: strings.Repeat("abcd ", 1000),
	}))
	complete := domain.BookRecord{
		Title:      strings.Repeat("abcd ", 30),
		Authors:    []string{"G"},
		Summary:    strings.Repeat("abcd ", 1000),
		PictureUrl: "https://g",
	}

	// Both ways of building the book must respect the limits.
	for name, sources := range map[string]bookSources{
		"merged": {bnf, source("Google", notFound), source("Open Library", notFound), source("Amazon", notFound)},
		"Google alone": {
			source("BnF", notFound), source("Google", found(complete)),
			source("Open Library", notFound), source("Amazon", notFound),
		},
	} {
		t.Run(name, func(t *testing.T) {
			book := mustFind(t, sources)

			if len(book.Title) > domain.MaxTitleBytes || !strings.HasSuffix(book.Title, "...") {
				t.Errorf("title = %d bytes, %q", len(book.Title), book.Title)
			}
			if len(book.Summary) > domain.MaxSummaryBytes || !strings.HasSuffix(book.Summary, "...") {
				t.Errorf("summary = %d bytes", len(book.Summary))
			}
		})
	}
}

func TestLookupBook_FieldsOfTheBook(t *testing.T) {
	bnf := source("BnF", found(domain.BookRecord{Title: "T"}))

	book := mustFind(t, bookSources{
		bnf, source("Google", notFound), source("Open Library", notFound), source("Amazon", notFound),
	})

	if book.Id != "9782207304662" {
		t.Errorf("id = %q", book.Id)
	}
	if book.Authors == nil || len(book.Authors) != 0 {
		t.Errorf("authors = %#v, want []string{}", book.Authors)
	}
	if book.Summary != "" || book.PictureUrl != nil {
		t.Errorf("summary, cover = %q, %v", book.Summary, book.PictureUrl)
	}
}

func TestLookupBook_LogsEverySource(t *testing.T) {
	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	defer func() { log.Logger = previous }()

	google := source("Google", found(googleComplete))
	google.delay = 20 * time.Millisecond

	mustFind(t, bookSources{blocked("BnF"), google, source("Open Library", broken), source("Amazon", skipped)})

	lines := map[string]map[string]any{}
	var last map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line %q: %v", raw, err)
		}
		if name, ok := line["source"].(string); ok {
			if lines[name] != nil {
				t.Errorf("%s is logged twice", name)
			}
			lines[name] = line
		}
		last = line
	}

	want := []struct {
		name, result, level string
		status              any
		err                 any
	}{
		{"BnF", "cancelled", "info", nil, nil},
		{"Google", "found", "info", float64(200), nil},
		{"Open Library", "failed", "warn", float64(500), "boom"},
		{"Amazon", "skipped", "info", nil, nil},
	}
	for _, w := range want {
		line := lines[w.name]
		if line == nil {
			t.Errorf("no line for %s in %s", w.name, output.String())
			continue
		}
		if line["result"] != w.result || line["level"] != w.level || line["status"] != w.status || line["error"] != w.err {
			t.Errorf("%s: line = %v", w.name, line)
		}
		if _, ok := line["elapsed"]; !ok {
			t.Errorf("%s: no elapsed in %v", w.name, line)
		}
	}

	if last["isbn"] != "9782207304662" || last["kept"] != "Google" || last["elapsed"] == nil {
		t.Errorf("last line = %v", last)
	}
}

func TestCutToBytes(t *testing.T) {
	words := strings.TrimSpace(strings.Repeat("abcdefg ", 625)) // 4999 bytes

	tests := []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{"short", "un deux", 100, "un deux"},
		{"at the limit", "un deux", 7, "un deux"},
		{"word boundary", "un deux trois", 10, "un..."},
		{"one long word", "abcdefghij", 8, "abcde..."},
		{"line break", "un\ndeux\ntrois", 12, "un\ndeux..."},
		{"multi-byte", strings.Repeat("é", 60), 100, strings.Repeat("é", 48) + "..."},
		{"summary", words, 4000, strings.TrimSpace(strings.Repeat("abcdefg ", 499)) + "..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cutToBytes(tt.text, tt.limit)
			if got != tt.want {
				t.Errorf("cutToBytes(%d) = %q, want %q", tt.limit, got, tt.want)
			}
			if len(got) > tt.limit || !utf8.ValidString(got) {
				t.Errorf("cutToBytes(%d) = %d bytes, valid UTF-8: %v", tt.limit, len(got), utf8.ValidString(got))
			}
		})
	}
}

// Each source has a fixed place in the merge, so a swap would change which value wins.
func TestRealBookSources(t *testing.T) {
	s := realBookSources
	got := []string{s.bnf.Name(), s.google.Name(), s.openLibrary.Name(), s.amazon.Name()}

	if want := []string{"BnF", "Google", "Open Library", "Amazon"}; !slices.Equal(got, want) {
		t.Errorf("sources = %v, want %v", got, want)
	}
}
