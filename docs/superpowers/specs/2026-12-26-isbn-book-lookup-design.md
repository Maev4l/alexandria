# ISBN book lookup on sources that work from AWS — design

## Intent

When a user scans or types an ISBN, `POST /api/v1/detections` returns one book with its title,
authors, summary and cover, mainly for French books. It gets them from the BnF catalogue, Google
Books, Open Library and Amazon covers. Babelio, Goodreads and the ScraperAPI proxy are removed
completely.

### Why

- **Babelio cannot be used from the backend.** It answers 403 to the Lambda and shows a captcha to
  visitors from AWS addresses. The captcha is not to be worked around.
- **The ScraperAPI proxy does not solve it.** Most requests took 35 to 56 s and many ended in a 500,
  while API Gateway gives up at 30 s.
- **Google Books is silently broken.** It is called without a key, so it shares a public daily quota
  that is used up. Its 429 is reported as "No item found".
- **Goodreads answers with an empty 202.** Three ISBN searches sent from a local machine all got one,
  which looks like a bot check. The code reports it as "No item found".

## Goals

- One lookup gives one merged book, or a clear "unknown", or a clear failure.
- A slow or failing source never blocks the others.
- The same ISBN gives the same book whenever the same sources answer, whichever answers first.
- Whatever the lookup returns can be saved as it is.

## Out of scope

- Film detection: its endpoint behaviour, its results screen and its capture screen stay as they are.
- Editing the book on the results screen: a saved book can be edited from its own page.
- Remembering lookup results between requests.
- The architecture diagram (`documentation/`), which is accepted as outdated and will be redone.
- `docs/superpowers/`: dated plans and specs, kept as history.

## Approaches

- **Ask every source, wait for all, then merge.** Simple and predictable, but every lookup waits for
  the BnF, which took 3.3 to 5.7 s per request from a local machine.
- **Text first, covers second.** Fewer requests to the cover sites, but a longer wait for every book
  without a Google cover.
- **Return as soon as the book is complete (chosen).** All sources start at once, and the lookup
  answers without waiting for the BnF when Google Books alone gives a complete book. It trades the
  "BnF first" priority for speed on those books.

## The lookup

### Sources

All sources start at the same time. Each has its own time limit, which covers all its requests.

| Source | Gives | Limit |
|---|---|---|
| BnF catalogue | title, authors, summary | 10 s |
| Google Books | title, authors, summary, cover | 5 s |
| Open Library | cover | 5 s |
| Amazon | cover | 5 s |

The BnF gets more time because it is slower than 5 s on some requests.

### Which forms of the ISBN are used

- A 978 ISBN-13 has an ISBN-10. A 979 ISBN-13 has none.
- An ISBN-10 is converted to its ISBN-13.
- The BnF is asked for both forms at the same time, because some older books are only found by their
  ISBN-10. The ISBN-13 record wins when both exist.
- Google and Open Library get the ISBN-13. Amazon gets the ISBN-10, and is skipped when there is none.
- The response's `isbn` stays the code the user sent.

### Result of a source

Each source ends in one of three ways, and the difference is kept:

- **found**: it knows the book, or has the cover;
- **not found**: it answered properly and does not know it;
- **failed**: timeout, network error, unexpected status or unreadable answer.

For the BnF, with two searches: a record from either one is "found". With no record, it is "failed"
if either search failed, and "not found" otherwise.

### Merging

1. **Google Books is complete** when it gives a title, at least one author, a summary and a cover.
   The lookup then returns Google's book at once and cancels the other requests. This holds even
   when the BnF answered first, so that the result does not depend on timing.
2. **Otherwise** the lookup waits for the BnF and Google. It waits for the cover sources only when
   there is a title and Google gave no cover. It then merges:
   - title: BnF, then Google;
   - authors: BnF, then Google;
   - summary: the longest one, compared after cleaning;
   - cover: Google, then Open Library, then Amazon.
3. Title and authors are chosen separately: a BnF record without authors keeps its title and takes
   Google's authors.
4. A book needs a title. A cover alone is not a book.

### Outcomes

| Situation | Answer |
|---|---|
| A title was found | 200, `detectedBooks` with one book |
| No title, and both BnF and Google answered "not found" | 200, `detectedBooks` empty |
| No title, and BnF or Google failed | 502 with a readable message |

- A failing cover source never causes an error: only the cover is lost.
- When a title was found but a source failed, the book is returned as it is, and nothing tells the user
  that a source was missing. The failure is in the logs, and the user can complete the book from its own
  page.
- No lookup lasts longer than the longest limit, 10 s.
- The web client never shows server messages. A 502 shows its existing "Something went wrong on our
  side. Try again in a moment."; the server's message serves the logs and other API callers.

### Fields of a merged book

| Field | Value |
|---|---|
| `id` | the ISBN-13 of the book looked up |
| `source` | the sources that supplied a value that was kept, for example `BnF, Google` |
| `title`, `authors`, `summary`, `pictureUrl` | as merged; `authors` is an empty list and `summary` an empty string when unknown, `pictureUrl` is absent when there is no cover |
| `error` | removed from the book response: a merged book never carries one |

`source` is for diagnosis only, and the web client does not show it. `openapi.yaml` describes these
fields, the zero-or-one list and the 502. Films keep their own `source` and `error` fields.

### Values that can always be saved

Saving a book rejects a title over 100 bytes and a summary over 4000 bytes, and the results screen
has no way to shorten them. The lookup therefore cuts both to those limits, at a word boundary, never
inside a character, and ends the cut text with "...".

Summaries are cleaned with the rules the Babelio resolver uses today: tags removed, entities decoded,
invisible characters removed, spaces normalised. Paragraph and line-break tags become line breaks.

## Google Books

- The key is in SSM: `alexandria.google.books.api.key` (SecureString, `eu-central-1`). The API function
  gets the parameter's name in the environment variable `GOOGLE_BOOKS_API_KEY`.
- The key is sent in the `X-Goog-Api-Key` header, never in the URL, so that it cannot end up in logs.
- When the key cannot be read, Google counts as failed. No request is sent without a key, and the next
  lookup tries to read the key again.
- After the ISBN search, `/volumes/{id}` is also read. Neither answer is always the fuller one: the
  longer summary and the longer author list are kept. If only this second request fails, the search
  result is used alone.
- Only a volume that lists the ISBN (its ISBN-13 or its ISBN-10) is used, the first one when there are
  several. When none lists it, the result is "not found": a volume about another book must not put its
  summary or cover under the right title.
- The title is Google's main title, without its subtitle.
- Any status other than 200 is a failure, never "not found".
- The cover is `imageLinks.thumbnail`, then `smallThumbnail`, always as an `https` address.

## BnF catalogue

- No key is needed. The request is
  `https://catalogue.bnf.fr/api/SRU?version=1.2&operation=searchRetrieve&recordSchema=unimarcXchange&maximumRecords=1&query=bib.isbn adj "<isbn>"`,
  with the query URL-encoded.
- **Title:** the first `$a` of field 200, for example "Le zoo". Responsibility statements, the
  subtitle (`$e`), the series and the volume number in the series are not included: collections are the
  way to group a series. When field 200 has a part number (`$h`) or a part title (`$i`), they are added:
  "Farlander. II, Entre chien et loup".
- **Authors:** from fields 700, 701 and 702, in that order, written "Scott Snyder".
  The contributors with the role code 070 (author) come first, then those with 440 (illustrator),
  because the BnF codes comic artists sometimes one way and sometimes the other. When there are neither,
  the contributors without any role code are used, because records made before publication have no codes.
  Translators and every other role are left out. Nobody is listed twice.
- **Summary:** field 330.
- The invisible sorting marks that the BnF puts around leading articles ("Une", "Le") are removed.

## Covers

- **Open Library:** `https://covers.openlibrary.org/b/isbn/<isbn13>-L.jpg?default=false`. A 404 means
  no cover.
- **Amazon:** `https://images-na.ssl-images-amazon.com/images/P/<isbn10>.08.LZZZZZZZ.jpg`. This address
  is not documented by Amazon. A missing cover comes back as a 200 with a 43-byte image, so the size
  is checked. If it stops working, only the cover may be lost.
- The lookup returns the address of the cover. The picture is fetched when the book is saved, as today,
  and always directly. That download may take up to 10 s, more than the 5 s a cover source has to answer
  the lookup, so that a slow cover shown on the results screen is not lost when the book is saved.

## Logs

Each lookup logs, for every source: its result (found, not found, failed, cancelled, or skipped for Amazon without an ISBN-10), the HTTP status
when there is one, and how long it took. A last line gives the total time and the sources that were kept.
No log line contains the Google key.

## Removal of Babelio, Goodreads and ScraperAPI

- The Babelio and Goodreads resolvers, their tests and the proxy package are deleted. The parts others
  need (the cached SSM key reader, the timeout check, the summary cleaning) move to a neutral place
  first; none is copied. Libraries that nothing uses any more leave `go.mod`.
- Pictures are always fetched directly.
- Infrastructure: the API function's policy gives access to `alexandria.google.books.api.key` instead
  of `alexandria.scraper.proxy.api.key`, `GOOGLE_BOOKS_API_KEY` is added to its environment, and the
  `SCRAPER_PROXY_API_KEY` comment is removed.
- `.env.local.example` gets `GOOGLE_BOOKS_API_KEY`.
- `.claude/backend.md` and every other mention of Babelio or Goodreads that is no longer true are
  corrected.
- `git grep -niE "scraper" -- ':!docs/superpowers'` returns nothing.
- Once the deployment is confirmed working, the SSM parameter `alexandria.scraper.proxy.api.key` is
  deleted, after asking the owner. Terraform does not manage it.

## Screens

The results screen shows one book instead of a list. Someone scanning a pile of books checks the cover,
presses "Use this" and scans the next one, so the button stays in the same place for almost every book.
The list of candidates, the source label and the "no answer" notes are gone. The scan screen gets a small
waiting animation, because that is where people normally wait: the results screen only searches after a
reload. The look is the existing one, described in `packages/web-client-v3/DESIGN.md`.

**Mocks:** `docs/superpowers/specs/2026-12-26-isbn-book-lookup-design-screens.html`

- **UI-1**: The look follows the existing design system, "The Noir Imprint", and the approved mockup
- **UI-2**: A found book shows its cover, title, authors, the start of its summary and one "Use this" button, with no source name and no Edit button
- **UI-3**: The cover is 132×198 with the app's ink frame, and a missing or broken cover shows the app's usual empty frame
- **UI-4**: "Use this" is level with the bottom of the cover and above the summary, and moves down only when the title and authors are taller than the cover
- **UI-5**: The title is set at 22 px, and neither the title nor the list of authors is ever cut on this screen
- **UI-6**: The summary shows at most six lines, ends with an ellipsis when it is longer, and has no "read more" control
- **UI-7**: A book without a summary shows no summary part and no message about it
- **UI-8**: "Use this" saves the book as today, then returns to the scan screen with the confirmation and the session count
- **UI-9**: While saving, the button is a disabled outline that reads "Saving"
- **UI-10**: When saving fails, the app's usual error block appears right under the cover and button, above the summary, and "Use this" can be pressed again
- **UI-11**: When no book is found, the screen shows "No match found" and "Enter by hand", which opens the manual form with the ISBN filled in
- **UI-12**: When the lookup fails on the results screen, the app's usual error block shows the message and a "Try again" button that searches again
- **UI-13**: When the lookup fails on the scan screen, the app's usual error block shows there and "Enter by hand" stays available
- **UI-14**: While searching on the results screen, "Looking it up" is followed by three 8 px squares that are inked one after the other and then all cleared, about every 1.6 seconds
- **UI-15**: Each square is either empty or inked, with no fade and no rounded corner
- **UI-16**: On the scan screen, the same squares follow the "Code read · looking it up" caption after a scan, and sit in the "Looking it up" button after typing an ISBN
- **UI-17**: With reduced motion, the three squares stay inked and still
- **UI-18**: The squares are hidden from screen readers, which still get the words
- **UI-19**: On a computer, the layout is the same and the summary is at most about 65 characters wide
- **UI-20**: The film capture and film results screens look and behave as before

`DESIGN.md` rules out a progress animation in the camera caption. That rule changes to allow these squares
for book lookups only. `DESIGN.md` and `.claude/ui-v3.md` describe the new screen, the new cover size and
the squares. The browser mock data (`tools/mock-detections.js`) follows the new answers.

## Constraints

- Tests run against local stand-in servers, never against the real sites.
- Commits follow Conventional Commits. Pushing and deploying need the owner's agreement.
- Browsers that still run the previous version of the web client keep working: they read a list with one
  book, or none.

## Acceptance

These 19 ISBNs are run through the finished lookup:

9791026855859, 9791026823384, 9791026824084, 9782809404890, 9782809405132, 9782365770323,
9782265090651, 9782809498639, 9782070358724, 9782203293328, 9782373058604, 9782072824227,
9782811217754, 9782207304662, 9782352945512, 9782266035668, 9782070374809, 9782207304631,
9782012101333

Expected: 19 titles, 19 with authors, 16 summaries, 17 covers. Known gaps: 9791026855859 ("L'atelier du
diable") and 9791026823384 ("Le zoo") have no summary or cover, and 9782207304631 has no summary.

Then, in production, the Lambda logs confirm that every source answers and how fast. Only the BnF has
been tried from an AWS address so far, through a VPN in a browser. A cancelled BnF request does not count
as an answer: the ISBNs above that Google does not complete show it.

## Owner's follow-up

Revoke the key in the ScraperAPI dashboard, or close the account. Deleting the SSM parameter only removes
this project's copy.
