package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/api/services/resolvers"
	"alexandria.isnan.eu/functions/api/services/secrets"
	"alexandria.isnan.eu/functions/internal/domain"
	"github.com/rs/zerolog/log"
)

// bookSources names the sources by the part each one plays in the merge.
type bookSources struct{ bnf, google, openLibrary, amazon ports.BookSource }

// Shared by all lookups, so that a warm Lambda reads the key from SSM only once.
var secretReader = secrets.NewReader(os.Getenv("REGION"))

var realBookSources = bookSources{
	bnf: resolvers.NewBnfSource(),
	google: resolvers.NewGoogleBooksSource(func(ctx context.Context) (string, error) {
		return secretReader.Get(ctx, os.Getenv("GOOGLE_BOOKS_API_KEY"))
	}),
	openLibrary: resolvers.NewOpenLibrarySource(),
	amazon:      resolvers.NewAmazonSource(),
}

// ResolveBook looks a validated ISBN, in either form, up in the real sources.
// nil, nil means that the book is unknown.
func (s *services) ResolveBook(code string) (*domain.ResolvedBook, error) {
	return lookupBook(domain.NewBookCode(code), realBookSources)
}

// Positions of the sources, in the order their names are listed in a book.
const (
	fromBnf = iota
	fromGoogle
	fromOpenLibrary
	fromAmazon
	sourceCount
)

// sourceReport is how one source ended, and after how long.
type sourceReport struct {
	index   int
	answer  ports.BookAnswer
	elapsed time.Duration
}

// lookupBook asks every source at once and stops as soon as the book cannot
// change any more. The same answers give the same book, whatever their order.
// nil, nil means that the book is unknown.
func lookupBook(code domain.BookCode, sources bookSources) (*domain.ResolvedBook, error) {
	start := time.Now()
	all := [sourceCount]ports.BookSource{sources.bnf, sources.google, sources.openLibrary, sources.amazon}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reports := make(chan sourceReport, sourceCount)
	for i, source := range all {
		go func() {
			began := time.Now()
			answer := askSource(ctx, source, code)
			reports <- sourceReport{index: i, answer: answer, elapsed: time.Since(began)}
		}()
	}

	var answers [sourceCount]*ports.BookAnswer
	received := 0
	// Every source reports by its own deadline, so this cannot wait forever.
	for received < sourceCount {
		report := <-reports
		received++
		logSource(all[report.index].Name(), report)
		answers[report.index] = &report.answer
		if lookupSettled(answers) {
			break
		}
	}

	// Built before the remaining sources are waited for: a late answer must not
	// change the book.
	book, kept, err := mergeBook(code, all, answers)

	// The sources still running report as soon as they are cancelled, which lets
	// each of them have its log line.
	cancel()
	for ; received < sourceCount; received++ {
		report := <-reports
		logSource(all[report.index].Name(), report)
	}

	log.Info().Str("isbn", code.Isbn13).Dur("elapsed", time.Since(start)).Str("kept", kept).Msg("lookupBook: done")
	return book, err
}

// askSource gives a source its own time limit and enforces it, so that a source
// that ignores its context cannot hold the lookup back.
func askSource(ctx context.Context, source ports.BookSource, code domain.BookCode) ports.BookAnswer {
	ctx, cancel := context.WithTimeout(ctx, source.Timeout())
	defer cancel()

	answered := make(chan ports.BookAnswer, 1)
	go func() { answered <- source.Lookup(ctx, code) }()

	var answer ports.BookAnswer
	select {
	case answer = <-answered:
	case <-ctx.Done():
		select {
		case answer = <-answered:
		default:
			answer = ports.BookAnswer{Outcome: ports.BookFailed, Err: ctx.Err()}
		}
	}

	// A source interrupted because the lookup stopped did not fail.
	if answer.Outcome == ports.BookFailed && errors.Is(answer.Err, context.Canceled) {
		return ports.BookAnswer{Outcome: ports.BookCancelled}
	}
	return answer
}

func logSource(name string, report sourceReport) {
	event := log.Info()
	if report.answer.Outcome == ports.BookFailed {
		event = log.Warn().Err(report.answer.Err)
	}
	if report.answer.Status != 0 {
		event = event.Int("status", report.answer.Status)
	}
	event.Str("source", name).
		Str("result", string(report.answer.Outcome)).
		Dur("elapsed", report.elapsed).
		Msg("lookupBook: source done")
}

// recordOf is what a source knows: nothing unless it has answered "found".
func recordOf(answer *ports.BookAnswer) domain.BookRecord {
	if answer == nil || answer.Outcome != ports.BookFound {
		return domain.BookRecord{}
	}
	return answer.Book
}

func isComplete(book domain.BookRecord) bool {
	return book.Title != "" && len(book.Authors) > 0 && book.Summary != "" && book.PictureUrl != ""
}

// lookupSettled says whether the answers still missing could change the book. A
// nil answer is one that has not arrived.
func lookupSettled(answers [sourceCount]*ports.BookAnswer) bool {
	google := recordOf(answers[fromGoogle])
	// A complete Google book is taken alone, without waiting for the slower BnF.
	if isComplete(google) {
		return true
	}
	if answers[fromBnf] == nil || answers[fromGoogle] == nil {
		return false
	}
	// A cover alone is not a book, so there is no cover to wait for.
	if recordOf(answers[fromBnf]).Title == "" && google.Title == "" {
		return true
	}
	// Google's cover comes first, then Open Library's: with either, Amazon cannot matter.
	if google.PictureUrl != "" || recordOf(answers[fromOpenLibrary]).PictureUrl != "" {
		return true
	}
	return answers[fromOpenLibrary] != nil && answers[fromAmazon] != nil
}

// mergeBook builds the book from the answers received, and lists the sources
// whose values it kept.
func mergeBook(
	code domain.BookCode,
	sources [sourceCount]ports.BookSource,
	answers [sourceCount]*ports.BookAnswer,
) (*domain.ResolvedBook, string, error) {
	var records [sourceCount]domain.BookRecord
	for i, answer := range answers {
		records[i] = recordOf(answer)
	}
	bnf, google := records[fromBnf], records[fromGoogle]

	var merged domain.BookRecord
	var used [sourceCount]bool

	if isComplete(google) {
		// Nothing from the others, even when they answered first: the book must not
		// depend on timing.
		merged, used[fromGoogle] = google, true
	} else {
		if bnf.Title == "" && google.Title == "" {
			for _, i := range []int{fromBnf, fromGoogle} {
				if answers[i] != nil && answers[i].Outcome == ports.BookFailed {
					return nil, "", fmt.Errorf("book sources %w", domain.ErrUnavailable)
				}
			}
			return nil, "", nil
		}

		// Title and authors are chosen separately: a record may have only one of them.
		if bnf.Title != "" {
			merged.Title, used[fromBnf] = bnf.Title, true
		} else {
			merged.Title, used[fromGoogle] = google.Title, true
		}

		switch {
		case len(bnf.Authors) > 0:
			merged.Authors, used[fromBnf] = bnf.Authors, true
		case len(google.Authors) > 0:
			merged.Authors, used[fromGoogle] = google.Authors, true
		}

		// The longest summary wins, in characters, and the BnF one when equal.
		switch bnfLength, googleLength := utf8.RuneCountInString(bnf.Summary), utf8.RuneCountInString(google.Summary); {
		case googleLength > bnfLength:
			merged.Summary, used[fromGoogle] = google.Summary, true
		case bnfLength > 0:
			merged.Summary, used[fromBnf] = bnf.Summary, true
		}

		for _, i := range []int{fromGoogle, fromOpenLibrary, fromAmazon} {
			if records[i].PictureUrl != "" {
				merged.PictureUrl, used[i] = records[i].PictureUrl, true
				break
			}
		}
	}

	var names []string
	for i, source := range sources {
		if used[i] {
			names = append(names, source.Name())
		}
	}
	kept := strings.Join(names, ", ")

	book := &domain.ResolvedBook{
		Id:      code.Isbn13,
		Title:   cutToBytes(merged.Title, domain.MaxTitleBytes),
		Authors: slices.Clone(merged.Authors),
		Summary: cutToBytes(merged.Summary, domain.MaxSummaryBytes),
		Source:  kept,
	}
	if book.Authors == nil {
		book.Authors = []string{}
	}
	if merged.PictureUrl != "" {
		book.PictureUrl = &merged.PictureUrl
	}
	return book, kept, nil
}

// cutToBytes shortens a text to at most limit bytes, "..." included, at a word
// boundary when there is one and never inside a character.
func cutToBytes(text string, limit int) string {
	const ellipsis = "..."
	if len(text) <= limit {
		return text
	}

	end := limit - len(ellipsis)
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	cut := text[:end]
	// The last word is dropped even when it may be whole: a cut word reads worse.
	if space := strings.LastIndexFunc(cut, unicode.IsSpace); space > 0 {
		cut = cut[:space]
	}
	return strings.TrimRightFunc(cut, unicode.IsSpace) + ellipsis
}
