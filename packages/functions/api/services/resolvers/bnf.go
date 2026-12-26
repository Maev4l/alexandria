package resolvers

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
)

const (
	// The catalogue is slower than the other sources on some requests.
	bnfTimeout = 10 * time.Second
	// The searches give up this long before the limit of the lookup, so that a
	// hanging one still leaves time to answer with the record of the other.
	bnfAnswerMargin = 100 * time.Millisecond

	bnfRoleAuthor      = "070"
	bnfRoleIllustrator = "440"
)

// encoding/xml matches on local names, so no namespace is needed. The root name
// is required: an HTML error page sent with status 200 must not pass for an
// empty result.
type bnfResponse struct {
	XMLName xml.Name        `xml:"searchRetrieveResponse"`
	Count   string          `xml:"numberOfRecords"`
	Records []bnfMarcRecord `xml:"records>record>recordData>record"`
	// The catalogue reports its own errors here, with status 200 and no record.
	Diagnostics *struct {
		Messages []string `xml:"diagnostic>message"`
	} `xml:"diagnostics"`
}

type bnfMarcRecord struct {
	Fields []bnfField `xml:"datafield"`
}

type bnfField struct {
	Tag       string `xml:"tag,attr"`
	Subfields []struct {
		Code  string `xml:"code,attr"`
		Value string `xml:",chardata"`
	} `xml:"subfield"`
}

// values returns every value of the subfields with that code, in record order.
func (f bnfField) values(code string) []string {
	var values []string
	for _, subfield := range f.Subfields {
		if subfield.Code == code {
			values = append(values, subfield.Value)
		}
	}
	return values
}

// first returns the first value of a one-line subfield, tidied.
func (f bnfField) first(code string) string {
	if values := f.values(code); len(values) > 0 {
		return cleanText(values[0])
	}
	return ""
}

type bnfSource struct {
	client *http.Client
	url    string
}

// NewBnfSource looks books up in the catalogue of the French national library,
// which needs no key.
func NewBnfSource() ports.BookSource {
	return &bnfSource{
		client: &http.Client{},
		url:    "https://catalogue.bnf.fr/api/SRU",
	}
}

func (s *bnfSource) Name() string { return "BnF" }

func (s *bnfSource) Timeout() time.Duration { return bnfTimeout }

// Lookup searches both forms of the ISBN at once, because some older books are
// only catalogued under their ISBN-10. The ISBN-13 record wins when both exist.
func (s *bnfSource) Lookup(ctx context.Context, code domain.BookCode) ports.BookAnswer {
	if deadline, ok := ctx.Deadline(); ok {
		var cancelEarly context.CancelFunc
		ctx, cancelEarly = context.WithDeadline(ctx, deadline.Add(-bnfAnswerMargin))
		defer cancelEarly()
	}
	// Stops the ISBN-10 search when the ISBN-13 one already has the record.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	isbns := []string{code.Isbn13}
	if code.Isbn10 != "" {
		isbns = append(isbns, code.Isbn10)
	}
	searches := make([]chan ports.BookAnswer, len(isbns))
	for i, isbn := range isbns {
		searches[i] = make(chan ports.BookAnswer, 1)
		go func() { searches[i] <- s.search(ctx, isbn) }()
	}

	// Read in the order of preference, not of arrival.
	var result ports.BookAnswer
	for i, search := range searches {
		answer := <-search
		if answer.Outcome == ports.BookFound {
			return answer
		}
		// A failed search hides whether the book is known, so it outweighs a "not found".
		if i == 0 || (answer.Outcome == ports.BookFailed && result.Outcome != ports.BookFailed) {
			result = answer
		}
	}
	return result
}

// search asks the catalogue for one form of the ISBN.
func (s *bnfSource) search(ctx context.Context, isbn string) ports.BookAnswer {
	parameters := url.Values{
		"version":        {"1.2"},
		"operation":      {"searchRetrieve"},
		"recordSchema":   {"unimarcXchange"},
		"maximumRecords": {"1"},
		"query":          {`bib.isbn adj "` + isbn + `"`},
	}
	response, err := get(ctx, s.client, s.url+"?"+parameters.Encode(), nil)
	if err != nil {
		return failed(0, err)
	}
	defer func() { _ = response.Body.Close() }()

	status := response.StatusCode
	if status != http.StatusOK {
		return failed(status, fmt.Errorf("unexpected status %d", status))
	}

	var result bnfResponse
	if err := xml.NewDecoder(response.Body).Decode(&result); err != nil {
		return failed(status, fmt.Errorf("unreadable answer: %w", err))
	}
	count, err := strconv.Atoi(strings.TrimSpace(result.Count))
	if err != nil {
		return failed(status, fmt.Errorf("unreadable record count: %w", err))
	}

	if len(result.Records) > 0 {
		book := bnfBook(result.Records[0])
		if book.Title == "" {
			return ports.BookAnswer{Outcome: ports.BookNotFound, Status: status}
		}
		return ports.BookAnswer{Outcome: ports.BookFound, Status: status, Book: book}
	}
	if result.Diagnostics != nil {
		return failed(status, errors.New("catalogue error: "+strings.Join(result.Diagnostics.Messages, "; ")))
	}
	if count > 0 {
		return failed(status, errors.New("the record is missing from the answer"))
	}
	return ports.BookAnswer{Outcome: ports.BookNotFound, Status: status}
}

// bnfBook reads a UNIMARC record: 200 is the title, 700 to 702 are the people
// and 330 is the summary.
func bnfBook(record bnfMarcRecord) domain.BookRecord {
	book := domain.BookRecord{Authors: bnfAuthors(record)}
	for _, field := range record.Fields {
		switch field.Tag {
		case "200":
			if book.Title == "" {
				book.Title = bnfTitle(field)
			}
		case "330":
			for _, value := range field.values("a") {
				if summary := cleanSummary(value); utf8.RuneCountInString(summary) > utf8.RuneCountInString(book.Summary) {
					book.Summary = summary
				}
			}
		}
	}
	return book
}

// bnfTitle keeps the main title and, for a book in several parts, what tells the
// part apart. Subtitle, series and responsibility statements are left out:
// collections are the way to group a series.
func bnfTitle(field bnfField) string {
	title := field.first("a")
	if title == "" {
		return ""
	}
	var part []string
	for _, code := range []string{"h", "i"} {
		if value := field.first(code); value != "" {
			part = append(part, value)
		}
	}
	if len(part) == 0 {
		return title
	}
	return title + ". " + strings.Join(part, ", ")
}

// bnfAuthors lists the authors then the illustrators, because comic artists are
// coded sometimes one way and sometimes the other. Records made before
// publication have no role codes: their people are used only when nobody has
// either role. Every other role, translators included, is left out.
func bnfAuthors(record bnfMarcRecord) []string {
	var authors, illustrators, unroled []string
	// The tags rank the contributors, whatever their order in the record.
	for _, tag := range []string{"700", "701", "702"} {
		for _, field := range record.Fields {
			if field.Tag != tag || field.first("a") == "" {
				continue
			}
			// $a is the last name and $b the first one, which some people do not have.
			name := strings.TrimSpace(field.first("b") + " " + field.first("a"))
			switch roles := field.values("4"); {
			case slices.Contains(roles, bnfRoleAuthor):
				authors = append(authors, name)
			case slices.Contains(roles, bnfRoleIllustrator):
				illustrators = append(illustrators, name)
			case len(roles) == 0:
				unroled = append(unroled, name)
			}
		}
	}

	people := append(authors, illustrators...)
	if len(people) == 0 {
		people = unroled
	}

	var unique []string
	for _, name := range people {
		if !slices.Contains(unique, name) {
			unique = append(unique, name)
		}
	}
	return unique
}
