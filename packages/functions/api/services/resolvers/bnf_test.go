package resolvers

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"alexandria.isnan.eu/functions/api/ports"
	"alexandria.isnan.eu/functions/internal/domain"
)

const (
	bnfIsbn13 = "9782207304662"
	bnfIsbn10 = "2207304663"
)

var bnfCode = domain.BookCode{Isbn13: bnfIsbn13, Isbn10: bnfIsbn10}

// bnfReply is what the stand-in catalogue answers for one ISBN. The zero value is
// "no record".
type bnfReply struct {
	status int
	body   string
	hang   bool // never answers
}

// bnfEnvelope wraps records the way the catalogue does.
func bnfEnvelope(count int, inner string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<srw:searchRetrieveResponse xmlns:srw="http://www.loc.gov/zing/srw/">
  <srw:version>1.2</srw:version>
  <srw:numberOfRecords>%d</srw:numberOfRecords>
  %s
</srw:searchRetrieveResponse>`, count, inner)
}

func bnfRecord(fields ...string) bnfReply {
	return bnfReply{body: bnfEnvelope(1, `<srw:records><srw:record>
    <srw:recordSchema>unimarcXchange</srw:recordSchema>
    <srw:recordData><mxc:record xmlns:mxc="info:lc/xmlns/marcxchange-v2">`+
		strings.Join(fields, "")+
		`</mxc:record></srw:recordData>
  </srw:record></srw:records>`)}
}

// field builds one datafield from pairs of subfield code and value.
func field(tag string, subfields ...string) string {
	var out strings.Builder
	fmt.Fprintf(&out, `<mxc:datafield tag="%s" ind1=" " ind2=" ">`, tag)
	for i := 0; i < len(subfields); i += 2 {
		fmt.Fprintf(&out, `<mxc:subfield code="%s">`, subfields[i])
		_ = xml.EscapeText(&out, []byte(subfields[i+1]))
		out.WriteString(`</mxc:subfield>`)
	}
	out.WriteString(`</mxc:datafield>`)
	return out.String()
}

func titled(title string, fields ...string) bnfReply {
	return bnfRecord(append([]string{field("200", "a", title)}, fields...)...)
}

// bnfStandIn serves the reply of the ISBN found in the query, and returns a
// source pointed at it together with the requests it received.
func bnfStandIn(t *testing.T, replies map[string]bnfReply) (*bnfSource, func() []*http.Request) {
	t.Helper()
	var mu sync.Mutex
	var requests []*http.Request
	release := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Clone(context.Background()))
		mu.Unlock()

		reply := bnfReply{}
		for isbn, candidate := range replies {
			if strings.Contains(r.URL.Query().Get("query"), `"`+isbn+`"`) {
				reply = candidate
			}
		}
		if reply.hang {
			<-release
			return
		}
		if reply.body == "" && reply.status == 0 {
			reply.body = bnfEnvelope(0, "")
		}
		if reply.status != 0 {
			w.WriteHeader(reply.status)
		}
		_, _ = w.Write([]byte(reply.body))
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	source := NewBnfSource().(*bnfSource)
	source.client = server.Client()
	source.url = server.URL + "/api/SRU"

	return source, func() []*http.Request {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(requests)
	}
}

func lookupBnf(t *testing.T, replies map[string]bnfReply) ports.BookAnswer {
	t.Helper()
	source, _ := bnfStandIn(t, replies)
	return source.Lookup(context.Background(), bnfCode)
}

func foundBnf(t *testing.T, reply bnfReply) domain.BookRecord {
	t.Helper()
	answer := lookupBnf(t, map[string]bnfReply{bnfIsbn13: reply})
	if answer.Outcome != ports.BookFound {
		t.Fatalf("outcome = %q (%v), want found", answer.Outcome, answer.Err)
	}
	return answer.Book
}

func TestBnf_Identity(t *testing.T) {
	source := NewBnfSource()

	if source.Name() != "BnF" || source.Timeout() != 10*time.Second {
		t.Errorf("name, timeout = %q, %v", source.Name(), source.Timeout())
	}
	if url := source.(*bnfSource).url; url != "https://catalogue.bnf.fr/api/SRU" {
		t.Errorf("url = %q", url)
	}
}

func TestBnf_Request(t *testing.T) {
	source, requests := bnfStandIn(t, nil)
	source.Lookup(context.Background(), bnfCode)

	var queries []string
	for _, r := range requests() {
		if r.URL.Path != "/api/SRU" {
			t.Errorf("path = %q", r.URL.Path)
		}
		values := r.URL.Query()
		for name, want := range map[string]string{
			"version":        "1.2",
			"operation":      "searchRetrieve",
			"recordSchema":   "unimarcXchange",
			"maximumRecords": "1",
		} {
			if got := values.Get(name); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
		queries = append(queries, values.Get("query"))
	}
	slices.Sort(queries)
	want := []string{`bib.isbn adj "2207304663"`, `bib.isbn adj "9782207304662"`}
	if !slices.Equal(queries, want) {
		t.Errorf("queries = %q, want %q", queries, want)
	}

	source, requests = bnfStandIn(t, nil)
	source.Lookup(context.Background(), domain.BookCode{Isbn13: "9791026823384"})
	if got := len(requests()); got != 1 {
		t.Errorf("requests for a 979 code = %d, want 1", got)
	}
}

func TestBnf_Title(t *testing.T) {
	tests := []struct {
		name      string
		subfields []string
		want      string
	}{
		{"main title only", []string{"a", "Le zoo", "b", "Texte imprimé", "f", "scénario, Scott Snyder, Nick Dragotta"}, "Le zoo"},
		{"part number and title", []string{"a", "Farlander", "h", "II", "i", "Entre chien et loup"}, "Farlander. II, Entre chien et loup"},
		{"part number", []string{"a", "Farlander", "h", "II"}, "Farlander. II"},
		{"part title", []string{"a", "Farlander", "i", "Entre chien et loup"}, "Farlander. Entre chien et loup"},
		{"first title", []string{"a", "Capitale du Nord", "e", "intégrale de la trilogie", "a", "suivie de Ces choses-là vont par trois"}, "Capitale du Nord"},
		{"sorting marks", []string{"a", "\u0088La \u0089Terre bleue"}, "La Terre bleue"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := foundBnf(t, bnfRecord(field("200", tt.subfields...))).Title; got != tt.want {
				t.Errorf("title = %q, want %q", got, tt.want)
			}
		})
	}
}

// person builds a contributor field; an empty first name or role is left out.
func person(tag, last, first string, roles ...string) string {
	subfields := []string{"a", last}
	if first != "" {
		subfields = append(subfields, "b", first)
	}
	for _, role := range roles {
		subfields = append(subfields, "4", role)
	}
	return field(tag, subfields...)
}

func TestBnf_Authors(t *testing.T) {
	tests := []struct {
		name   string
		fields []string
		want   []string
	}{
		{
			"authors then illustrators",
			[]string{person("700", "Snyder", "Scott", "070"), person("701", "Dragotta", "Nick", "070"), person("702", "Hernández Walta", "Gabriel", "440")},
			[]string{"Scott Snyder", "Nick Dragotta", "Gabriel Hernández Walta"},
		},
		{
			"several illustrators",
			[]string{person("700", "Hickman", "Jonathan", "070"), person("702", "Larraz", "Pepe", "440"), person("702", "Silva", "R. B.", "440")},
			[]string{"Jonathan Hickman", "Pepe Larraz", "R. B. Silva"},
		},
		{
			"translator left out",
			[]string{person("700", "Miéville", "China", "070"), person("702", "Mège", "Nathalie", "730")},
			[]string{"China Miéville"},
		},
		{
			"no role codes",
			[]string{person("702", "Snyder", "Scott"), person("702", "Dragotta", "Nick"), person("702", "Canete", "Eric")},
			[]string{"Scott Snyder", "Nick Dragotta", "Eric Canete"},
		},
		{
			"listed once",
			[]string{person("700", "Wood", "Brian", "070"), person("702", "Wood", "Brian", "440")},
			[]string{"Brian Wood"},
		},
		{
			"role before field",
			[]string{person("702", "Artist", "First", "440"), person("700", "Writer", "Second", "070")},
			[]string{"Second Writer", "First Artist"},
		},
		{
			"field order within a role",
			[]string{person("702", "Two", "B", "070"), person("700", "One", "A", "070")},
			[]string{"A One", "B Two"},
		},
		{
			"author among several roles",
			[]string{person("700", "Both", "Al", "730", "070"), person("702", "Drawer", "Di", "440")},
			[]string{"Al Both", "Di Drawer"},
		},
		{"single name", []string{person("700", "Hergé", "", "070")}, []string{"Hergé"}},
		{"translator only", []string{person("702", "Mège", "Nathalie", "730")}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := foundBnf(t, titled("T", tt.fields...)).Authors; !slices.Equal(got, tt.want) {
				t.Errorf("authors = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBnf_Summary(t *testing.T) {
	got := foundBnf(t, titled("T", field("330", "a", "<p>L'ami  du zoo.</p>"))).Summary
	if got != "L'ami du zoo." {
		t.Errorf("summary = %q", got)
	}

	got = foundBnf(t, titled("T", field("330", "a", "Court."), field("330", "a", "Un résumé bien plus long."))).Summary
	if got != "Un résumé bien plus long." {
		t.Errorf("summary = %q, want the longer one", got)
	}
}

func TestBnf_TwoSearches(t *testing.T) {
	down := bnfReply{status: http.StatusInternalServerError}
	none := bnfReply{}

	tests := []struct {
		name      string
		long      bnfReply
		short     bnfReply
		want      ports.BookOutcome
		wantTitle string
	}{
		{"only ISBN-10", none, titled("Ten"), ports.BookFound, "Ten"},
		{"both", titled("Thirteen"), titled("Ten"), ports.BookFound, "Thirteen"},
		{"ISBN-13 fails, ISBN-10 finds", down, titled("Ten"), ports.BookFound, "Ten"},
		{"ISBN-13 fails, ISBN-10 has none", down, none, ports.BookFailed, ""},
		{"ISBN-13 has none, ISBN-10 fails", none, down, ports.BookFailed, ""},
		{"neither", none, none, ports.BookNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer := lookupBnf(t, map[string]bnfReply{bnfIsbn13: tt.long, bnfIsbn10: tt.short})
			if answer.Outcome != tt.want || answer.Book.Title != tt.wantTitle {
				t.Errorf("answer = %q %q (%v), want %q %q", answer.Outcome, answer.Book.Title, answer.Err, tt.want, tt.wantTitle)
			}
		})
	}
}

// A search that hangs must not cost the record the other one already has: the
// answer has to be ready before the lookup's own limit runs out.
func TestBnf_HangingSearchKeepsTheOtherRecord(t *testing.T) {
	source, _ := bnfStandIn(t, map[string]bnfReply{bnfIsbn13: {hang: true}, bnfIsbn10: titled("Ten")})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	answer := source.Lookup(ctx, bnfCode)

	if ctx.Err() != nil {
		t.Error("the answer came after the limit")
	}
	if answer.Outcome != ports.BookFound || answer.Book.Title != "Ten" {
		t.Errorf("answer = %q %q (%v), want found Ten", answer.Outcome, answer.Book.Title, answer.Err)
	}
}

// The lookup tells an interrupted source from a failed one by this error.
func TestBnf_Cancelled(t *testing.T) {
	source, _ := bnfStandIn(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	answer := source.Lookup(ctx, bnfCode)

	if answer.Outcome != ports.BookFailed || !errors.Is(answer.Err, context.Canceled) {
		t.Errorf("answer = %q (%v), want failed with context.Canceled", answer.Outcome, answer.Err)
	}
}

func TestBnf_Failures(t *testing.T) {
	diagnostics := `<srw:diagnostics><diag:diagnostic xmlns:diag="http://www.loc.gov/zing/srw/diagnostic/">
    <diag:message>System temporarily unavailable</diag:message></diag:diagnostic></srw:diagnostics>`

	tests := []struct {
		name       string
		reply      bnfReply
		want       ports.BookOutcome
		wantStatus int
	}{
		{"server error", bnfReply{status: http.StatusServiceUnavailable}, ports.BookFailed, 503},
		{"HTML page", bnfReply{body: "<!DOCTYPE html><html><body>Maintenance</body></html>"}, ports.BookFailed, 200},
		{"diagnostics", bnfReply{body: bnfEnvelope(0, diagnostics)}, ports.BookFailed, 200},
		{"a count without its record", bnfReply{body: bnfEnvelope(1, diagnostics)}, ports.BookFailed, 200},
		{"no count", bnfReply{body: `<searchRetrieveResponse/>`}, ports.BookFailed, 200},
		{"no title", bnfRecord(person("700", "Snyder", "Scott", "070")), ports.BookNotFound, 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A 979 code sends a single search, so its status is the one reported.
			source, _ := bnfStandIn(t, map[string]bnfReply{"9791026823384": tt.reply})

			answer := source.Lookup(context.Background(), domain.BookCode{Isbn13: "9791026823384"})

			if answer.Outcome != tt.want || answer.Status != tt.wantStatus {
				t.Errorf("answer = %q %d (%v), want %q %d", answer.Outcome, answer.Status, answer.Err, tt.want, tt.wantStatus)
			}
			if tt.want == ports.BookFailed && answer.Err == nil {
				t.Error("a failure needs its error")
			}
		})
	}
}
