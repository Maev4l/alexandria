# ISBN book lookup Implementation Plan

**Goal:** Scanning or typing an ISBN returns one merged book from the BnF, Google Books, Open Library and Amazon, and the results screen shows that one book.

**Architecture:** Each source is a small Go type behind one interface that says "found", "not found" or "failed". `lookupBook` starts them all, answers as soon as Google alone is complete, and otherwise merges. The web client reads a list of zero or one book and renders a single-book screen, with a small stepped waiting mark shared with the scan screen.

**Tech Stack:** Go (Gin, zerolog, `encoding/xml`, `httptest`), React + Tailwind, Vitest, Puppeteer (`check:browser`), Terraform.

**Spec:** docs/superpowers/specs/2026-12-26-isbn-book-lookup-design.md
**Built:** yes

## Checks

- `go -C packages/functions test ./...`
- `make -C packages/functions lint`
- `yarn --cwd packages/web-client-v3 test`
- `yarn --cwd packages/web-client-v3 lint`
- `CHECK_PORT=$((20000 + $$ % 20000)) yarn --cwd packages/web-client-v3 check:browser`
- `terraform -chdir=packages/infrastructure fmt -check -recursive`

## Global Constraints

- Limits: BnF 10 s, Google 5 s, Open Library 5 s, Amazon 5 s. Each covers all the requests of its source, reading the answers included.
- Source names, exactly: `BnF`, `Google`, `Open Library`, `Amazon`. In `source` they are joined with `, ` in that order.
- The Google key travels only in the `X-Goog-Api-Key` header. It never appears in a URL or a log line.
- A title is at most 100 bytes and a summary at most 4000 bytes, the limits that saving enforces.
- Tests use `httptest` servers or fakes, never the real sites. The acceptance run on the real sites is a throwaway one after the build: no task adds a test, a script or a Make target for it.
- Films are untouched: `lookup_video.go`, `tmdb.go`, `AddVideo.jsx`, `CoverCapture.jsx`, and the behaviour of `VideoDetectionResults.jsx`.
- No path of the local machine in code or comments. Comments say why, in English.
- Never copy a function: move it to one place and call it from both.
- No task edits `README.md`, `PRODUCT.md`, any `CLAUDE.md`, `.claude/*.md` or `DESIGN.md`. See "Documents" at the end.

## Review Focus

- An error that the BnF sends with status 200 (a `diagnostics` element with `numberOfRecords` 0, or an HTML page): it must count as failed, not as "unknown book". Task 3.
- A source that sends its headers and then stalls: its limit must still end the lookup. Task 4.
- A phone that reopens the results screen with history written by the previous web client (`state.candidates`, no `state.book`): it must search again, not show "No match found". Task 8.
- An ISBN-10 typed with a lowercase `x`: it must find the same book as with `X`. Task 2.
- Two lookups at the same moment on a cold start: both must get the Google key, with one read of SSM. Task 1.

## File Structure

```
packages/functions/
  internal/domain/bookcode.go             BookCode and NewBookCode (both forms of an ISBN)
  internal/domain/entities.go             ResolvedBook without Error, BookRecord, save limits
  internal/domain/errors.go               ErrUnavailable
  api/ports/services.go                   BookSource, BookAnswer, BookOutcome
  api/services/secrets/reader.go          cached SSM reader, moved from the proxy package
  api/services/lookup_book.go             lookupBook: ask, decide, merge, log
  api/services/resolvers/text.go          cleanSummary, cleanText
  api/services/resolvers/request.go       isTimeout, get, answer helpers
  api/services/resolvers/bnf.go           BnF source
  api/services/resolvers/google_books.go  Google source (google.go goes away in Task 6)
  api/services/resolvers/covers.go        Open Library and Amazon sources
packages/web-client-v3/
  src/components/imprint/InkSquares.jsx   the waiting mark
  src/pages/BookDetectionResults.jsx      single-book screen
```

---

### Task 1: Remove Babelio, Goodreads and the proxy

**UI items:** none
**Depends on:** none

**Files:**
- Delete: `packages/functions/api/services/resolvers/babelio.go`, `babelio_test.go`, `goodreads.go`, `packages/functions/api/services/proxy/registry.go`
- Create: `packages/functions/api/services/secrets/reader.go`, `reader_test.go`
- Create: `packages/functions/api/services/resolvers/text.go`, `text_test.go`, `request.go`, `request_test.go`
- Create: `packages/functions/api/services/picture_fetcher_test.go`
- Modify: `packages/functions/api/services/picture_fetcher.go`, `lookup_book.go` (the registry keeps only `NewGoogleResolver()`), `packages/functions/go.mod`, `go.sum`
- Modify: `packages/functions/api/.env.local.example`, `packages/infrastructure/functions.tf`, `packages/infrastructure/iam.tf`
- Modify: `packages/web-client-v3/src/components/ItemForm.jsx` (comment only: "from Babelio" becomes "from Google")

**Interfaces:**
- Produces, package `secrets`: `func NewReader(region string) *Reader`; `func (r *Reader) Get(ctx context.Context, name string) (string, error)`; unexported field `fetch func(ctx context.Context, name string) (string, error)` for tests.
- Produces, package `resolvers`: `func cleanSummary(text string) string`; `func cleanText(text string) string`; `func isTimeout(err error) bool`.

- [ ] **Step 1: Write the failing tests**

`secrets/reader_test.go`, with a `Reader` whose `fetch` is a counter:

- `TestReader_ReadsOnceAndCaches`: two `Get` of `"p"` return `"key"`, `fetch` ran once.
- `TestReader_FailureIsNotCached`: `fetch` fails, then succeeds. The first `Get` returns an error, the second returns `"key"`.
- `TestReader_EmptyNameIsAnError`: `Get(ctx, "")` returns an error and `fetch` never ran.
- `TestReader_ConcurrentFirstReads`: 20 goroutines all get `"key"`, `fetch` ran once.

`resolvers/text_test.go`:

```go
func TestCleanSummary(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"line breaks", "a<br>b<BR/>c<br />d", "a\nb\nc\nd"},
		{"paragraphs", "<p>One.</p><p>Two.</p>", "One.\n\nTwo."},
		{"tags and entities", "<b>L&#39;ami</b> &amp; moi", "L'ami & moi"},
		{"other tags starting with p", "<pre>x</pre>", "x"},
		{"invisible characters", "a\u200Bb\u0088c", "abc"},
		{"spaces", "a \t  b\n\n\n\nc", "a b\n\nc"},
		{"typography", "« L’été » – fin…", "\" L'été \" - fin..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanSummary(tt.in); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
```

`TestCleanText`: `"\u0088Une \u0089enquête  de Hole "` gives `"Une enquête de Hole"`, and `"L’été"` keeps its curly apostrophe.

`resolvers/request_test.go`, `TestIsTimeout`: true for `context.DeadlineExceeded`, for that error wrapped with `%w`, and for the error of an `http.Client{Timeout: 10ms}` against a server that waits; false for `errors.New("boom")`.

`services/picture_fetcher_test.go`: `TestFetchPicture_FetchesDirectly` (the server sees one request and its bytes come back), `TestFetchPicture_RejectsNon2xx` (404 gives an error), `TestFetchPicture_RejectsHTML` (`text/html` gives an error).

- [ ] **Step 2: Run them to see them fail**

Run: `go -C packages/functions test ./api/services/...`
Expected: FAIL, undefined `Reader`, `cleanText`

- [ ] **Step 3: Move the shared parts, then delete**

- `Reader` is `proxy.GetAPIKey` moved: the same double-checked cache, but it returns an error instead of `""`, and its log lines do not mention a proxy.
- `cleanSummary` is moved with its regular expressions. Two things change: `(?i)<br\s*/?>` and `(?i)</?p(\s[^>]*)?>` both become `"\n"` before the other tags are stripped.
- `cleanText` removes `problematicCharsRe`, turns every run of white space (no-break space included) into one space, and trims. It leaves typographic characters alone, because titles and names are content.
- `fetchPicture` loses its proxy branch and keeps its 3 s timeout, its random user agent and its checks.
- Delete the four files, then run `go -C packages/functions mod tidy`. `github.com/gocolly/colly` must be gone from `go.mod`.

- [ ] **Step 4: Change the settings**

- `functions.tf`: remove the `SCRAPER_PROXY_API_KEY` comment, add `GOOGLE_BOOKS_API_KEY = "alexandria.google.books.api.key"` next to `TMDB_ACCESS_TOKEN`, aligned as `terraform fmt` wants.
- `iam.tf`: `parameter/alexandria.scraper.proxy.api.key` becomes `parameter/alexandria.google.books.api.key`.
- `.env.local.example`: add `GOOGLE_BOOKS_API_KEY=alexandria.google.books.api.key` under `TMDB_ACCESS_TOKEN`.

- [ ] **Step 5: Verify**

Run: `go -C packages/functions test ./... && make -C packages/functions lint && terraform -chdir=packages/infrastructure fmt -check -recursive`
Expected: PASS, 0 issues, no output from Terraform

Run: `git grep -niE "scraper" -- ':!docs/superpowers'`
Expected: no output

Run: `git grep -niE "babelio|goodreads" -- packages/functions packages/infrastructure`
Expected: only `images-processing/handler.js`, whose comment records a past measurement and stays

- [ ] **Step 6: Commit**

`refactor(functions): remove Babelio, Goodreads and the scraping proxy`

---

### Task 2: The merged lookup

**UI items:** none
**Depends on:** Task 1

**Files:**
- Create: `packages/functions/internal/domain/bookcode.go`, `bookcode_test.go`
- Modify: `packages/functions/internal/domain/entities.go`, `errors.go`
- Modify: `packages/functions/api/ports/services.go` (add the types; the old `BookResolver` stays until Task 6)
- Modify: `packages/functions/api/services/lookup_book.go` (add; `ResolveBook` is rewired in Task 6)
- Modify: `packages/functions/api/services/resolvers/request.go`, `request_test.go`
- Modify: `packages/functions/api/handlers/items.go` (use the two constants)
- Test: `packages/functions/api/services/lookup_book_test.go`

**Interfaces:**
- Consumes: `isTimeout` (Task 1).
- Produces, package `domain`:

```go
const (
	MaxTitleBytes   = 100
	MaxSummaryBytes = 4000
)

// BookCode holds both forms of an ISBN. Isbn10 is empty when there is none (979).
type BookCode struct{ Isbn13, Isbn10 string }

func NewBookCode(code string) BookCode

// BookRecord is what one source knows about a book. Empty fields are unknown.
type BookRecord struct {
	Title      string
	Authors    []string
	Summary    string
	PictureUrl string
}

var ErrUnavailable = errors.New("unavailable")
```

- Produces, package `ports`:

```go
type BookOutcome string

const (
	BookFound     BookOutcome = "found"
	BookNotFound  BookOutcome = "not found"
	BookFailed    BookOutcome = "failed"
	BookCancelled BookOutcome = "cancelled"
	BookSkipped   BookOutcome = "skipped"
)

type BookAnswer struct {
	Outcome BookOutcome
	Book    domain.BookRecord // only when found
	Status  int               // 0 when no HTTP answer came
	Err     error             // only when failed
}

type BookSource interface {
	Name() string
	Timeout() time.Duration
	Lookup(ctx context.Context, code domain.BookCode) BookAnswer
}
```

- Produces, package `services`:

```go
type bookSources struct{ bnf, google, openLibrary, amazon ports.BookSource }

// nil, nil means that the book is unknown.
func lookupBook(code domain.BookCode, sources bookSources) (*domain.ResolvedBook, error)
func cutToBytes(text string, limit int) string
```

- Produces, package `resolvers`: `func get(ctx context.Context, client *http.Client, url string, header http.Header) (*http.Response, error)`, a GET with the random user agent the resolvers already use, plus `header`; `func failed(status int, err error) ports.BookAnswer`.

- [ ] **Step 1: Write the failing tests**

`TestNewBookCode`:

| Input | Isbn13 | Isbn10 |
|---|---|---|
| `9782207304662` | `9782207304662` | `2207304663` |
| `2207304663` | `9782207304662` | `2207304663` |
| `9791026823384` | `9791026823384` | empty |
| `080442957X` and `080442957x` | `9780804429573` | `080442957X` |

`TestCutToBytes`: a short text is unchanged; `"un deux trois"` at 10 gives `"un..."`; the result is never longer than the limit; 60 × `"é"` at 100 stays valid UTF-8 and ends with `...`; 5000 bytes of words at 4000 ends at a word.

`lookup_book_test.go` uses a fake source `{name, timeout, answer, release chan struct{}}` that waits for `release` or for its context. Shared data: `google` complete is `{T: "G title", A: ["G"], S: "G summary", P: "https://g"}`.

| Test | Given | Then |
|---|---|---|
| `GoogleCompleteWinsWithoutWaiting` | Google complete, the other three blocked | Google's book, `Source` is `Google`, the three contexts are cancelled |
| `GoogleCompleteWinsAfterBnf` | BnF answers first with everything it can, then Google complete | Google's book |
| `BnfFirstOtherwise` | BnF `{T: "Le zoo", A: ["Scott Snyder"]}`, Google without cover | BnF title and authors, Google summary, `Source` starts with `BnF, Google` |
| `TitleAndAuthorsAreSeparate` | BnF title without authors | BnF title, Google authors |
| `LongestSummary` | BnF summary longer, then Google longer, then equal | the longer one; BnF when equal |
| `CoverOrder` | Google none, Open Library and Amazon both found | Open Library |
| `CoverFallsBackToAmazon` | Open Library failed, Amazon found | Amazon |
| `DoesNotWaitForAmazon` | Open Library found, Amazon blocked | returns at once |
| `DoesNotWaitForCoversWithGoogleCover` | Google has a cover but no summary, cover sources blocked | returns at once, Google's cover |
| `DoesNotWaitForCoversWithoutTitle` | BnF and Google not found, cover sources blocked | `nil, nil` at once |
| `Unknown` | BnF and Google not found, a cover found | `nil, nil` |
| `FailedWithoutTitle` | BnF not found and Google failed, then the reverse, then both failed | error matching `domain.ErrUnavailable` |
| `TitleSurvivesAFailure` | BnF found, the other three failed | the BnF book, no error |
| `HangingSourceEndsAtItsLimit` | BnF ignores its context, timeout 20 ms; Google not found | `ErrUnavailable` in under 1 s |
| `CutsToSaveLimits` | title of 150 bytes, summary of 5000 bytes | at most 100 and 4000 bytes, both end with `...` |
| `FieldsOfTheBook` | BnF title only, everything else unknown | `Id` is the ISBN-13, `Authors` is `[]string{}` and not nil, `Summary` is `""`, `PictureUrl` is nil |
| `LogsEverySource` | Google complete, BnF blocked, Amazon skipped | the zerolog output has one line per source with `result` `found`, `cancelled` or `skipped`, and a last line with `kept` |

`request_test.go`, `TestGet`: the header given is sent, a user agent is set, and a cancelled context returns an error. `TestFailed`: the answer has the outcome `failed`, the status and the error.

- [ ] **Step 2: Run them to see them fail**

Run: `go -C packages/functions test ./internal/domain ./api/services/...`
Expected: FAIL, undefined `NewBookCode`, `lookupBook`

- [ ] **Step 3: Implement**

`lookupBook` gives every source a context with its own timeout, under one context it cancels on return. A source that does not come back by its deadline counts as failed even if it ignores its context. After each answer it asks whether it can stop:

```
google answered and is complete                       -> stop, Google's book alone
google or bnf still missing                           -> wait
neither gave a title                                  -> stop: ErrUnavailable if either failed, else nil
google gave a cover, or open library found one        -> stop
open library and amazon both answered                 -> stop
otherwise                                             -> wait
```

"Complete" means a title, at least one author, a summary and a cover, all non-empty. The summary is already cleaned by its source, so comparing lengths (in characters) happens here. `source` lists only the sources whose value was kept.

Log fields, one line per source: `source`, `result`, `status` when not 0, `elapsed`, and the error when failed (`Warn` for failed, `Info` otherwise). A source still running when the lookup stops is logged as `cancelled`. The last line has `isbn`, `elapsed` and `kept`.

`handlers/items.go` compares with `domain.MaxTitleBytes` and `domain.MaxSummaryBytes`; its messages stay the same.

- [ ] **Step 4: Verify**

Run: `go -C packages/functions test -race ./internal/domain ./api/... && make -C packages/functions lint`
Expected: PASS, 0 issues

- [ ] **Step 5: Commit**

`feat(functions): merge the book sources into one book`

---

### Task 3: BnF source

**UI items:** none
**Depends on:** Task 2

**Files:**
- Create: `packages/functions/api/services/resolvers/bnf.go`, `bnf_test.go`

**Interfaces:**
- Consumes: `ports.BookSource`, `ports.BookAnswer`, `domain.BookCode`, `get`, `failed`, `cleanSummary`, `cleanText`.
- Produces: `func NewBnfSource() ports.BookSource`, name `BnF`, timeout 10 s. The struct has `client *http.Client` and `url string` for tests.

- [ ] **Step 1: Write the failing tests**

The stand-in server answers by the ISBN it finds in `query`. A helper builds the real envelope: root `srw:searchRetrieveResponse`, then `srw:numberOfRecords`, then `srw:records/srw:record/srw:recordData/mxc:record` with `mxc:datafield tag="…"` and `mxc:subfield code="…"`, using the namespaces `http://www.loc.gov/zing/srw/` and `info:lc/xmlns/marcxchange-v2`.

- `TestBnf_Request`: path and parameters are `version=1.2`, `operation=searchRetrieve`, `recordSchema=unimarcXchange`, `maximumRecords=1`, `query=bib.isbn adj "9782207304662"`, and a second request asks for `2207304663`. A 979 code sends one request.
- `TestBnf_Title`, field 200:

| Subfields | Title |
|---|---|
| `a=Le zoo`, `b=Texte imprimé`, `f=scénario, Scott Snyder, Nick Dragotta` | `Le zoo` |
| `a=Farlander`, `h=II`, `i=Entre chien et loup` | `Farlander. II, Entre chien et loup` |
| `a=Farlander`, `h=II` | `Farlander. II` |
| `a=Farlander`, `i=Entre chien et loup` | `Farlander. Entre chien et loup` |
| `a=Capitale du Nord`, `e=intégrale de la trilogie`, `a=suivie de Ces choses-là vont par trois` | `Capitale du Nord` |
| `a=\u0088La \u0089Terre bleue` | `La Terre bleue` |

- `TestBnf_Authors`:

| Fields (tag, a, b, role) | Authors |
|---|---|
| 700 Snyder Scott 070; 701 Dragotta Nick 070; 702 Hernández Walta Gabriel 440 | Scott Snyder, Nick Dragotta, Gabriel Hernández Walta |
| 700 Hickman Jonathan 070; 702 Larraz Pepe 440; 702 Silva R. B. 440 | Jonathan Hickman, Pepe Larraz, R. B. Silva |
| 700 Miéville China 070; 702 Mège Nathalie 730 | China Miéville |
| 702 Snyder Scott, 702 Dragotta Nick, 702 Canete Eric, all without a role | Scott Snyder, Nick Dragotta, Eric Canete |
| 700 Wood Brian 070; 702 Wood Brian 440 | Brian Wood |
| 702 Artist First 440; 700 Writer Second 070 | Second Writer, First Artist |
| 700 Hergé, no first name, 070 | Hergé |
| 702 Mège Nathalie 730 only | none |

- `TestBnf_Summary`: field 330 `$a` is cleaned; two 330 fields give the longer one.
- `TestBnf_TwoSearches`: only the ISBN-10 has a record, it is used; both have one, the ISBN-13 record is used; ISBN-13 fails and ISBN-10 finds, found; ISBN-13 fails and ISBN-10 has none, failed; neither has one, not found.
- `TestBnf_Failures`: status 503 gives failed with `Status` 503; an HTML page with status 200 gives failed; `numberOfRecords` 0 with a `srw:diagnostics` element gives failed; a record without field 200 `$a` gives not found.

- [ ] **Step 2: Run them to see them fail**

Run: `go -C packages/functions test ./api/services/resolvers -run TestBnf`
Expected: FAIL, undefined `NewBnfSource`

- [ ] **Step 3: Implement `bnf.go`**

Both searches start together. The ISBN-10 answer is only used once the ISBN-13 one has none. `encoding/xml` matches on local names, so the structs need no namespace. A contributor may have several `$4`: 070 wins over 440, and any other code alone excludes the person. The URL is `https://catalogue.bnf.fr/api/SRU`, with the parameters built by `url.Values`.

- [ ] **Step 4: Verify**

Run: `go -C packages/functions test -race ./api/services/resolvers && make -C packages/functions lint`
Expected: PASS, 0 issues

- [ ] **Step 5: Commit**

`feat(functions): look books up in the BnF catalogue`

---

### Task 4: Google Books source

**UI items:** none
**Depends on:** Task 2

**Files:**
- Create: `packages/functions/api/services/resolvers/google_books.go`, `google_books_test.go`

**Interfaces:**
- Consumes: as Task 3.
- Produces: `func NewGoogleBooksSource(readKey func(ctx context.Context) (string, error)) ports.BookSource`, name `Google`, timeout 5 s. The struct `googleBooksSource` has `client`, `url` and `readKey`. The old `googleResolver` in `google.go` is not touched here, so the two must not share a name.

- [ ] **Step 1: Write the failing tests**

- `TestGoogleBooks_KeyInHeaderOnly`: both requests carry `X-Goog-Api-Key: secret`; no request URL contains `secret` or `key=`; the search is `?q=isbn:9782070358724`, the second request is `/{id}?country=FR`.
- `TestGoogleBooks_NoKeyNoRequest`: `readKey` fails, the answer is failed and the server saw nothing. The next lookup calls `readKey` again.
- `TestGoogleBooks_MergesBothAnswers`: the search has the longer summary and the volume more authors, then the reverse; each time the longer summary and the longer author list are kept.
- `TestGoogleBooks_SummaryIsComparedClean`: `"<p><b>Court</b></p>"` against `"Un peu plus long"` keeps the second.
- `TestGoogleBooks_VolumeRequestFails`: status 500 on the second request, the search result is used and the answer is found.
- `TestGoogleBooks_PicksTheVolumeThatListsTheIsbn`: three items, the second lists the ISBN-13 in `industryIdentifiers`, the third too: the second is used. An item that lists only the ISBN-10 is accepted. When no item lists it, not found, and there is no second request.
- `TestGoogleBooks_Statuses`: 429, 403 and 500 on the search each give failed with that `Status`; `totalItems` 0 gives not found; unreadable JSON gives failed.
- `TestGoogleBooks_Cover`: `thumbnail` before `smallThumbnail`; `http://` becomes `https://`; no `imageLinks` leaves `PictureUrl` empty.
- `TestGoogleBooks_TitleWithoutSubtitle`: `title` "Dune" with `subtitle` "roman" gives "Dune".
- `TestGoogleBooks_StalledBody`: the server sends its headers and then waits; with a context of 50 ms the answer is failed in under 1 s.

- [ ] **Step 2: Run them to see them fail**

Run: `go -C packages/functions test ./api/services/resolvers -run TestGoogleBooks`
Expected: FAIL, undefined `NewGoogleBooksSource`

- [ ] **Step 3: Implement `google_books.go`**

The URL is `https://www.googleapis.com/books/v1/volumes`. `country` is Google's documented way to replace the location it guesses from the caller's address, which for a Lambda is a data centre; it is only documented for the volume request. The cover comes from the search answer first, then from the volume.

- [ ] **Step 4: Verify**

Run: `go -C packages/functions test -race ./api/services/resolvers && make -C packages/functions lint`
Expected: PASS, 0 issues

- [ ] **Step 5: Commit**

`feat(functions): call Google Books with a key and read the full volume`

---

### Task 5: Open Library and Amazon covers

**UI items:** none
**Depends on:** Task 2

**Files:**
- Create: `packages/functions/api/services/resolvers/covers.go`, `covers_test.go`

**Interfaces:**
- Consumes: as Task 3.
- Produces: `func NewOpenLibrarySource() ports.BookSource` (name `Open Library`) and `func NewAmazonSource() ports.BookSource` (name `Amazon`), both with timeout 5 s and a `url` field for tests. A found answer holds only `PictureUrl`.

- [ ] **Step 1: Write the failing tests**

- `TestOpenLibrary`: asks for `/b/isbn/9782070358724-L.jpg?default=false`. 200 with `image/jpeg` is found, with that exact address; 404 is not found; 500 is failed; 200 with `text/html` is failed.
- `TestOpenLibrary_FollowsRedirects`: a 302 to an image is found, and `PictureUrl` is the first address, not the redirect.
- `TestAmazon`: asks for `/images/P/2070358720.08.LZZZZZZZ.jpg`. A 20 kB image is found; a 43-byte image with status 200 is not found; 404 is not found; 503 is failed.
- `TestAmazon_SkippedWithoutIsbn10`: a 979 code gives `BookSkipped` and no request.

- [ ] **Step 2: Run them to see them fail**

Run: `go -C packages/functions test ./api/services/resolvers -run 'TestOpenLibrary|TestAmazon'`
Expected: FAIL, undefined constructors

- [ ] **Step 3: Implement `covers.go`**

Hosts: `https://covers.openlibrary.org` and `https://images-na.ssl-images-amazon.com`. For Amazon, read at most 1024 bytes of the body: fewer than 1000 means the "no cover" image. `Content-Length` is not relied on, because it may be missing.

- [ ] **Step 4: Verify**

Run: `go -C packages/functions test -race ./api/services/resolvers && make -C packages/functions lint`
Expected: PASS, 0 issues

- [ ] **Step 5: Commit**

`feat(functions): find covers at Open Library and Amazon`

---

### Task 6: Wire the lookup into the API

**UI items:** none
**Depends on:** Task 2, Task 3, Task 4, Task 5

**Files:**
- Delete: `packages/functions/api/services/resolvers/google.go`
- Modify: `packages/functions/api/services/lookup_book.go`, `packages/functions/api/ports/services.go` (remove `BookResolver`), `packages/functions/internal/domain/entities.go` (remove `ResolvedBook.Error`)
- Modify: `packages/functions/api/handlers/detection.go`, `models.go`, `errors.go`, `errors_test.go`
- Modify: `packages/functions/api/openapi.yaml`
- Create: `packages/functions/api/handlers/detection_test.go`

**Interfaces:**
- Consumes: `lookupBook`, `bookSources` (Task 2); `NewBnfSource`, `NewGoogleBooksSource`, `NewOpenLibrarySource`, `NewAmazonSource`; `secrets.NewReader`.
- Produces: `ports.Services.ResolveBook(code string) (*domain.ResolvedBook, error)`; `handlers.DetectBooksResponse{DetectedBooks []DetectedBookResponse}` with the JSON key `detectedBooks` and no `omitempty`.

- [ ] **Step 1: Write the failing tests**

`detection_test.go`, extending the package's `stubServices` with a `ResolveBook` that returns a set book and error:

- `TestDetectBook_OneBook`: 200; the body has exactly one book with `id`, `title`, `authors`, `summary`, `pictureUrl`, `isbn` and `source`, and no `error` key; `isbn` is the code sent, also for an ISBN-10.
- `TestDetectBook_NoCover`: `pictureUrl` is absent and `authors` is `[]`, not `null`.
- `TestDetectBook_Unknown`: 200 and the body is exactly `{"detectedBooks":[]}`.
- `TestDetectBook_SourcesFailed`: 502 and the message is `The book sources did not answer. Try again in a moment.`
- `TestDetectVideo_ResponseIsUnchanged`: a film keeps its `source` and `error` fields, and the body has no `detectedBooks` key.

`errors_test.go` gets one more row: an error wrapping `domain.ErrUnavailable` gives 502 with the fallback message, and does not leak the wrapped text.

- [ ] **Step 2: Run them to see them fail**

Run: `go -C packages/functions test ./api/handlers`
Expected: FAIL, `ResolveBook` returns one value

- [ ] **Step 3: Implement**

- `ResolveBook` calls `lookupBook(domain.NewBookCode(code), …)` with the four real sources, built once in `lookup_book.go`. The Google key reader is one shared `secrets.Reader` for `os.Getenv("REGION")`, asked for the name in `os.Getenv("GOOGLE_BOOKS_API_KEY")`. `bookResolverTimeout` and the old registry go away.
- `respondError` maps `domain.ErrUnavailable` to 502 with the fallback message, logged at `Error`.
- `DetectResponse` loses `DetectedBooks`: film answers never had it.
- `openapi.yaml`: `DetectedBookResponse` loses `error`, and `id`, `source` and `pictureUrl` get a description in line with the spec's table; `detectedBooks` says "zero or one book" with `maxItems: 1`; `/detections` gets a `502` with the `Error` schema.

- [ ] **Step 4: Verify**

Run: `go -C packages/functions test -race ./... && make -C packages/functions lint`
Expected: PASS, 0 issues

- [ ] **Step 5: Commit**

`feat(functions)!: return one merged book per ISBN lookup`

---

### Task 7: Waiting squares on the scan screen

**UI items:** UI-1, UI-13, UI-15, UI-16, UI-17, UI-18, UI-20
**Depends on:** none

**Files:**
- Create: `packages/web-client-v3/src/components/imprint/InkSquares.jsx`, `InkSquares.test.jsx`
- Modify: `packages/web-client-v3/src/index.css` (keyframes beside `sheet-rise`)
- Modify: `packages/web-client-v3/src/components/BarcodeScanner.jsx`, `BarcodeScanner.test.jsx`
- Modify: `packages/web-client-v3/src/pages/AddBook.jsx`, `AddBook.test.jsx`
- Modify: `packages/web-client-v3/scripts/check-browser.mjs`

**Interfaces:**
- Produces: `<InkSquares />`, default export, no props. Root: `<span data-mark="ink-squares" aria-hidden="true">` with three `<i>`.

- [ ] **Step 1: Write the failing unit tests**

- `InkSquares.test.jsx`: renders three squares; the root has `aria-hidden="true"`; it has no text.
- `BarcodeScanner.test.jsx`: scanning and busy shows `Code read · looking it up` with the squares inside the caption; scanning and not busy, or requesting the camera, shows none.
- `AddBook.test.jsx`: after typing a code and submitting, the button's accessible name is still `Looking it up` and it holds the squares; during a lookup started by a scan the button holds none, because the caption has them; when the lookup fails, the squares are gone, the alert shows and `Enter by hand` is still there.
- `CoverCapture.test.jsx` is not changed and must still pass.

- [ ] **Step 2: Run them to see them fail**

Run: `yarn --cwd packages/web-client-v3 test`
Expected: FAIL, cannot resolve `InkSquares.jsx`

- [ ] **Step 3: Implement**

Each square is 8 × 8 px with a 1 px `currentColor` border and a `currentColor` ground, 4 px apart, 8 px after the words. The base style is **inked**, so that the app's reduced-motion rule (one iteration, 0 ms) leaves three still, inked squares. The rhythm is one of the few things a test cannot derive:

```css
/* Print does not ease: step-end keeps each square either empty or inked, never in between. */
@keyframes ink-first { 0% { background-color: currentColor; } 75% { background-color: transparent; } }
@keyframes ink-second { 0% { background-color: transparent; } 25% { background-color: currentColor; } 75% { background-color: transparent; } }
@keyframes ink-third { 0% { background-color: transparent; } 50% { background-color: currentColor; } 75% { background-color: transparent; } }
/* animation: <name> 1600ms step-end infinite */
```

In `AddBook.jsx`, the squares are in the button only when `busySource === 'manual'`. The comment that names Babelio and GoodReads is corrected.

- [ ] **Step 4: Add the browser checks**

In `check-browser.mjs`, a new block holds the `POST /detections` request open with request interception, so that the wait can be measured, then releases it and turns interception off:

- after typing a code on `/add/book`, the button holds three squares of 8 × 8 px with `border-radius` 0;
- sampled every 50 ms for 2 s, each square's background is only ever `rgba(0, 0, 0, 0)` or the button's text colour, both are seen, and at one moment all three are empty;
- with `prefers-reduced-motion: reduce` emulated, two samples 500 ms apart both show three inked squares;
- `/add/video` shows no `[data-mark="ink-squares"]`, idle or while a title search is held open.

The caption while scanning cannot be reached with the fake camera, so its squares are proven by `BarcodeScanner.test.jsx`.

- [ ] **Step 5: Verify**

Run: `yarn --cwd packages/web-client-v3 test && yarn --cwd packages/web-client-v3 lint`, then `check:browser` as in Checks
Expected: PASS, `All browser checks passed.`

Proof per item: UI-13 `AddBook.test.jsx`; UI-15 and UI-17 `check:browser`; UI-16 both; UI-18 the unit tests; UI-20 the unchanged film tests and the `/add/video` check; UI-1 is judged by Impeccable's reviewer against the mockup and the existing system.

- [ ] **Step 6: Commit**

`feat(web-client-v3): show that a book lookup is running`

---

### Task 8: Single-book results screen

**UI items:** UI-1, UI-2, UI-3, UI-4, UI-5, UI-6, UI-7, UI-8, UI-9, UI-10, UI-11, UI-12, UI-14, UI-19, UI-20
**Depends on:** Task 1, Task 7

**Files:**
- Modify: `packages/web-client-v3/src/pages/BookDetectionResults.jsx`, `BookDetectionResults.test.jsx`
- Modify: `packages/web-client-v3/src/pages/AddBook.jsx`, `AddBook.test.jsx` (what it hands over)
- Modify: `packages/web-client-v3/src/components/imprint/VolumeFrame.jsx`, `VolumeFrame.test.jsx`
- Modify: `packages/web-client-v3/src/pages/VideoDetectionResults.jsx` (the one comment that names Babelio)
- Modify: `packages/web-client-v3/tools/mock-detections.js`, `packages/web-client-v3/src/test/mock-detections.test.js`
- Modify: `packages/web-client-v3/scripts/check-browser.mjs`

**Interfaces:**
- Consumes: `<InkSquares />` (Task 7); the API answers `{detectedBooks: [book]}`, `{detectedBooks: []}` or 502.
- Produces: `VolumeFrame` size `result`: `h-[198px] w-[132px] border-ink`. History state from `AddBook`: `{ book: object | null, forIsbn: string }`.

- [ ] **Step 1: Rewrite the book fixtures and their tests**

The film half of `mock-detections.js` stays as it is. The book half becomes:

| Constant | ISBN | Answer |
|---|---|---|
| `ISBN_FOUND` | `9782070408504` | "Le Petit Prince", one author, cover, a summary of at least 700 characters, `source: 'BnF, Google'` |
| `ISBN_LONG` | `9782070368228` | a title of 90 to 100 bytes holding one unbroken word of 30 letters, five authors, cover, a summary of one sentence |
| `ISBN_BARE` | `9791026823384` | "Le zoo", two authors, `summary: ''`, no `pictureUrl` key |
| `ISBN_NOT_FOUND` | `9781000000000` | `{ detectedBooks: [] }` |
| `ISBN_SOURCES_DOWN` | `9999999999999` | 502 with the API's message |
| any other | | one clean book, as today |

No book carries an `error` key. The header comment describes these shapes and drops what it says about book resolvers. `mock-detections.test.js` asserts one row of this table per test.

- [ ] **Step 2: Write the failing screen tests**

In `BookDetectionResults.test.jsx`, the tests about several candidates, failed resolvers and "no answer" notes go away. The tests about the cold load, the head code, `FILING INTO`, the save loop, the toast and the no-input redirect stay, adapted to one book. New or changed:

- `shows one book with its cover, title, authors and summary, and one Use this` and no list, no text of `source`, no `Edit`;
- `takes the first book only` when an older API answers with several;
- `leaves the summary part out when there is none` (`''` and a missing key): no `[data-mark="result-summary"]`;
- `shows the empty frame without a cover` (`''` and a missing key);
- `reads Saving, disabled, while the save runs`, and a second press sends nothing;
- `prints a failed save between the button and the summary, and lets the reader press again`: the alert comes after the button and before `[data-mark="result-summary"]` in the document, and a second press calls `createBook` again;
- `offers manual entry with the ISBN filled in when the book is unknown`, for `[]` and for a missing key;
- `prints the failure with Try again, which searches again`;
- `shows the squares while looking it up`;
- `uses the book handed over without a second request` when `forIsbn` matches, also when that book is `null`;
- `searches again when the history entry has no book key`: state `{ candidates: [...], forIsbn }` calls `detectionApi.book`.

`VolumeFrame.test.jsx`: size `result` is 132 × 198 with `border-ink`. `AddBook.test.jsx`: the state handed over is `{ book, forIsbn }`, with `book: null` for an empty list.

- [ ] **Step 3: Run them to see them fail**

Run: `yarn --cwd packages/web-client-v3 test`
Expected: FAIL in the four test files above

- [ ] **Step 4: Implement the screen**

- The fast path is used only when `forIsbn` matches **and** `'book' in location.state`.
- Order in the document: Flow Marks, error block, waiting line, head code, the book (frame beside title, authors and button), save error, summary, "No match found".
- The button sits at the bottom of the column beside the cover, at least 16 px under the authors.
- Title: 22 px, weight 700, line height 1.15, `overflow-wrap: anywhere`. Authors: 14 px, `--ink-soft`, all of them, joined with `, `.
- Summary: `data-mark="result-summary"`, 14 px, `line-clamp-6`, 16 px under the book with a 2 px ink rule above it.
- The save error is the existing alert block, moved.
- Comments about candidates, resolvers and per-source failures go with the code they explain. Comments about the query, the history and `replace: true` stay.
- The app's column is 448 px wide at most, so UI-19 needs no width rule of its own: the check below proves it.

- [ ] **Step 5: Adapt the browser checks**

- `book` leaves the two loops over candidate rows and commit plates; `film` stays, with its assertions as they are.
- A new block for the book, at 390 × 844:
  - `ISBN_FOUND`: the frame is 132 × 198 with a 2 px ink border; the bottom of "Use this" is within 1 px of the bottom of the frame; the button's ground is `rgb(242, 194, 0)`; the title is 22 px; the summary is six lines high and its `scrollHeight` is larger than its `clientHeight`;
  - `ISBN_LONG`: title and authors have no overflow in either direction, the page has no horizontal scroll, and the button starts below the authors;
  - `ISBN_BARE`: the frame is still 132 × 198, holds no `img`, and there is no `[data-mark="result-summary"]`; the button is in the same place as with `ISBN_FOUND`, within 1 px;
  - `ISBN_NOT_FOUND` and `ISBN_SOURCES_DOWN`: "Enter by hand" and "Try again" are there;
- at 1440 × 900, `ISBN_FOUND`: the frame and the button line up as on the phone, and the summary is at most 65 times the width of a `0` in its own font.
- On a cold load of the results screen with the request held open, the waiting line holds three squares and passes the sampling of Task 7. The sampling code is shared, not copied.
- `useFirstCandidate` becomes `useTheBook`. The import of `ISBN_MULTI_VOLUME` goes away.

- [ ] **Step 6: Verify**

Run: `yarn --cwd packages/web-client-v3 test && yarn --cwd packages/web-client-v3 lint`, then `check:browser` as in Checks
Expected: PASS, `All browser checks passed.`

Run: `git grep -niE "babelio|goodreads" -- packages/web-client-v3 ':!packages/web-client-v3/DESIGN.md'`
Expected: no output

Proof per item: UI-2, UI-7 to UI-12 the unit tests; UI-3 to UI-6, UI-14 and UI-19 `check:browser`; UI-20 the unchanged film tests and film browser checks; UI-1 is judged by Impeccable's reviewer against the mockup and the existing system.

- [ ] **Step 7: Commit**

`feat(web-client-v3): show one book per ISBN lookup`

---

## Documents

No task edits these. They become false with this feature, and are corrected once, when it is complete:

- `.claude/backend.md`: the "Book detection" line, the sources, their limits and the merge rule, `GOOGLE_BOOKS_API_KEY`, and the error table (`domain.ErrUnavailable`, 502).
- `.claude/ui-v3.md`: AddBook, BookDetectionResults (single book, what "no result" means for a book, history state), and the API constraint about an empty `pictureUrl`.
- `packages/web-client-v3/DESIGN.md`: the `result` frame size, the squares and their motion, the Capture Caption rule that now allows them for book lookups only, and the 22 px title role.
- `packages/web-client-v3/CLAUDE.md`: the digest line about detection misses.

The architecture diagram stays as it is.

## After the build

These steps need the owner's agreement and are not part of any task:

1. Run the spec's 19 ISBNs through `ResolveBook` on the real sites, four at a time, with AWS credentials, `REGION=eu-central-1` and `GOOGLE_BOOKS_API_KEY=alexandria.google.books.api.key`. The code that does it is temporary: it is deleted after the run and never committed. Expected: 19 titles, 19 with authors, 16 summaries, 17 covers.
2. Deploy the backend first, then the web client: the old client reads the new answers, but the new client expects them.
3. Look up the 19 ISBNs in production and read the Lambda logs: every source must have answered at least once, with its time. A 403 from Google there means that it could not place the Lambda's address.
4. Once that works, delete `alexandria.scraper.proxy.api.key` from SSM, after asking.
5. The owner revokes the key in the ScraperAPI dashboard.
