# Alexandria Backend

## Design

Source code: `packages/functions` (and subfolders)

The backend consists a set of AWS Lambda functions, that are detailed below.
Authentication relies on AWS Cognito.
Regarding the data persistence:

- DynamoDB for the main entities
- S3 buckets for thumbnails and search index

### API

Source code: `packages/functions/api`
OpenAPI spec: `packages/functions/api/openapi.yaml` (grep it for the endpoint you need; never read it whole)

This function exposes the core HTTP APIS behind and AWS API Gateway.

Features:

- **Book detection**: ISBN lookup giving one merged book, from the BnF catalogue, Google Books, Open Library and Amazon covers
- **Video detection**: OCR-based title extraction (AWS Bedrock/Claude vision) + TMDB metadata lookup
- **Search**: Fuzzy search powered by Bluge library (see `.claude/search.md`)
- **CRUD**: Libraries, Books, Videos, Collections, lending history

#### Book Lookup

`POST /detections` with `type: 0` answers with zero or one book. `api/services/lookup_book.go` asks every
source at once (`ports.BookSource`, implemented in `api/services/resolvers`) and merges the answers. Each
source has its own time limit covering all its requests, and ends **found**, **not found** or **failed**;
the last two are never confused.

| Source | Gives | Limit |
|---|---|---|
| BnF catalogue (SRU, no key; asked for both ISBN forms) | title, authors, summary | 10 s |
| Google Books | title, authors, summary, cover | 5 s |
| Open Library | cover | 5 s |
| Amazon (by ISBN-10, so skipped for 979 codes; undocumented address) | cover | 5 s |

- A Google book with title, authors, summary and cover is returned alone and the other requests are
  cancelled. This trades the BnF's priority for speed, and holds even when the BnF answered first, so the
  result never depends on timing.
- Otherwise: title and authors come from the BnF then Google (chosen separately), the summary is the
  longest, the cover is Google's, then Open Library's, then Amazon's.
- A book needs a title. No title with both BnF and Google "not found" is an empty list; no title with
  either of them failed is `domain.ErrUnavailable` (502). A failed cover source only loses the cover.
- Title and summary are cut to the limits saving a book enforces (`domain.MaxTitleBytes`,
  `domain.MaxSummaryBytes`), so whatever the lookup returns can be saved as it is.
- Only a Google volume that lists the ISBN is used. Its key goes in the `X-Goog-Api-Key` header, never in
  the URL, and no request is sent without it.
- Each lookup logs every source's result and duration. Google counts as found even when its second request
  (the full volume) fails: only a separate warning says so. The response's `source` is for diagnosis only.
- Babelio, Goodreads and scraping proxies are deliberately not used: Babelio refuses AWS addresses with a
  captcha (not to be worked around), Goodreads answers with a bot check, and the proxy was slower than
  API Gateway's 30 s limit.
- Tests run against local stand-in servers, never the real sites.

**Configuration**:
- Google Books API key in the SSM SecureString `alexandria.google.books.api.key`; the function gets the
  parameter's name in `GOOGLE_BOOKS_API_KEY`. Terraform grants read access but does not create the parameter.
  Keys are read and cached by `api/services/secrets`.

Cover pictures are fetched when the book is saved, directly from the source, within 10 s. Keep that limit
above the cover sources' own: a cover shown to the reader would otherwise be lost on save, with only a log line.

#### Video Detection Flow

1. Client sends base64 image or manual title
2. If image provided: Bedrock Claude vision extracts title from DVD/Blu-ray cover
3. TMDB API search by title returns movie candidates
4. Each candidate includes: title, summary, director, cast (top 5), year, duration, poster

**Configuration**:
- TMDB access token via SSM parameter `alexandria.tmdb.access.token`
- OCR model via env var `OCR_MODEL` (default: `eu.anthropic.claude-haiku-4-5-20251001-v1:0`)

#### Errors

Services and repositories return the sentinels of `internal/domain/errors.go`; handlers never
inspect error text. Every post-service failure goes through `respondError`
(`api/handlers/errors.go`), which matches with `errors.Is`:

| Sentinel | Status |
|---|---|
| `domain.ErrNotFound` (and `ErrLibraryNotFound`, `ErrItemNotFound`, `ErrCollectionNotFound`, `ErrUserNotFound`, `ErrShareNotFound`, which wrap it) | 404 |
| `domain.ErrConflict`, wrapped where raised with the reason: `fmt.Errorf("%w: already shared", domain.ErrConflict)` | 409 |
| `domain.ErrUnavailable` (an outside source did not answer, trying again may work) | 502, body carries the handler's message |
| anything else | 500, body carries the handler's generic message |

The 404/409 bodies are fixed (`Not found.` / `Conflict.`): the web client never shows the server message.

It is written in Golang.

### User onboarding

Source code: `packages/functions/user-onboarding`

New users that want to signup must be approved by an application admin. The admins are aware of the pending approval via Slack notifications.
This function is wired with a new user signup event in Cognito, so it sends an SNS notification, that is relayed by an external system (not depicted in this project) to a Slack channel.

It is written in Golang.

### User approval

Source code: `packages/functions/user-approval`

SNS-triggered Golang Lambda. Consumes admin approve/reject decisions that the
`platform/alerter` responder republishes to the `alerting-responses` topic
(subscription filtered to `source = "alexandria-onboard-users"`). On **approve**
it sets `custom:Approved="true"`; on **reject** it deletes the pending Cognito
user (guarded: skips deletion + alerts if the user was already approved via
another path). Cognito failures are surfaced as `alerting-events` alerts.

It is written in Golang.

### Image processor

Source code: `packages/functions/images-processing`

This function resizes the book covers uploaded by the user in a S3 bucket, and convert the image in webp format.

It relies on the sharp library and is deployed as a Docker Container.

**Encoding: lossy WebP at quality 85, fitted inside 210x300.** It was `lossless: true` until
measurement: 302 stored thumbnails averaged 67KB each (median 69KB, p90 87KB, max 111KB) for a
210x300 cover, which at 30 rows per listing page is 2.0MB of covers per page — the visible
window on mobile data between a row scrolling into view and its cover appearing. q85 is 4.3x
smaller (~18KB) and gives up nothing measurable: encoding a stored lossless thumbnail at q85 is
byte-identical, max per-pixel difference 0, to encoding its original source image directly.

Every object it writes carries the user-metadata marker `encode: webp-q<quality>`. That marker
exists for the CLI's `data reencode-thumbnails`, which re-queues stored thumbnails through this
Lambda to convert the lossless back-catalogue: the marker's **presence** is what makes a second
run skip an object instead of putting an already-lossy file through a second lossy pass. The
resize is a no-op on the way through (verified on 10 real thumbnails: `fit: inside` with
`withoutEnlargement` leaves an already-fitted image pixel-identical), so a re-queued object
changes only its encoding.

### Consistency-manager

Source code: `packages/functions/consistency-manager`

This function ensures the data in the DynamoDB table are consistent by consuming the CRUD events posted in a DynamoDB stream.

Triggers on:

- MODIFY: `LIBRARY`, `COLLECTION` - propagates name changes to items
- REMOVE: `COLLECTION` - orphans items (sets CollectionId/Name/Order to NULL)

It is written in Golang.

### Indexer

Source code: `packages/functions/index-items`

This function consumes the CRUD events from a DynamoDB stream, then indexes the data (books, videos, and libraries) and puts the index into a S3 bucket.
The indexes are in a format easily consumable by a search engine (used by the search endpoint).

Triggers on EntityType: `LIBRARY`, `BOOK`, `VIDEO`, `SHARED_LIBRARY`

It is written in Golang.

Related to the search feature: `.claude/search.md`.

### Integration tests

Go integration tests (`*_integration_test.go`, build tag `integration`) run against a local AWS
Emulator container; plain `go test ./...` compiles none of them. Entry point:
`make backend-test-integration` (`packages/functions` Makefile: `emulator-up`, `emulator-down`,
`test-integration`). The container is `alexandria-aws-emulator-<port>` (default port 9298),
loopback only, with state in memory.

- Helper package: `packages/functions/internal/emulatortest` (`Config`, `Run`, `CreateTable`,
  `CreateBucket`, `PutSecureParameter`, `CreateUserPool`, `CreateUser`, `UserAttribute`,
  `CreateTopic`, `SkipIfUnsupported`, `SkipKnownGap`, `Version`). `Config` refuses any endpoint
  that is not loopback and any STS account other than `000000000000`, so a shell with real AWS
  credentials cannot reach AWS. The Makefile strips real credentials from the test environment.
- Schema mirrors Terraform: table = `dynamodb.tf` (PK/SK, GSI1, GSI2, ALL projection),
  user pool custom attributes = `cognito.tf`.
- Fixed environment exported by the Makefile: `REGION=eu-central-1`, `DYNAMODB_TABLE_NAME=alexandria`,
  `S3_PICTURES_BUCKET` and `S3_INDEX_BUCKET` = `alexandria-test`,
  `GLOBAL_INDEX_FILE_NAME=global-index.tar.gz`, `SHARE_LIBRARIES_FILE_NAME=shared-libraries.json`,
  `LEK_SECRET_KEY=alexandria.lastevaluatedkey.secret`, `EMULATOR_VERSION`.
- Skip policy: an emulator gap is a skip naming the operation and the emulator version
  (`SkipIfUnsupported` on `NotImplemented`, `SkipKnownGap` otherwise), never a silent pass or a
  failure. Production code is not bent to suit the emulator.
- Known skips on emulator 1.0.343: `TestGetUserIdFromUserName_ReturnsCustomId`,
  `TestGetUserIdFromUserName_Unknown_ReturnsUserNotFound` and
  `TestGetUserIdFromUserName_NoCustomId_ReturnsError` (`api/repositories/cognito`), because the
  emulator rejects the `ListUsers` filter `email = '...'` ("Error while parsing filter"). The
  unknown-email to 404 mapping is pinned by unit tests instead (`api/repositories/cognito/cognito_test.go`,
  `api/services/libraries_test.go`).
- `make lint` passes `--build-tags integration` so these files are linted too (`make format` does not: formatters read source text, so tags are irrelevant).

## Infrastructure

The infrastrucuture is hosted on AWS and everything is deployed via Terraform (`packages/infrastructure`)

## Access logging (CloudFront standard logging v2)

Every request to `alexandria.isnan.eu` is logged at the CloudFront edge and delivered as
**Parquet** to the dedicated bucket `alexandria-cloudfront-logs-<account-id>` (eu-central-1), retained
**90 days**. Defined in `packages/infrastructure/s3.tf` (bucket + policy + lifecycle) and
`packages/infrastructure/logs.tf` (delivery wiring).

- **Why:** observe/historize client IPs for security investigation + light analytics
  (geo via `c-country`, network via `asn`). Observe-only — no WAF/blocking.
- **Delivery (v2):** 3 CloudWatch-Logs "vended log" resources — delivery *source*
  (the distribution), *destination* (the bucket, Parquet), and *delivery* (the pipe +
  field selection). All three live in **us-east-1** (CloudFront API requirement) via the
  `aws.us_east_1` provider alias. CloudWatch stores nothing — logs land as Parquet in S3.
- **Fields (14):** `date, time, c-ip, c-country, asn, cs-method, cs-protocol, cs(Host),
  cs-uri-stem, cs-uri-query, sc-status, x-edge-result-type, x-edge-location,
  cs(User-Agent)`.
- **Path:** Hive-partitioned under
  `s3://alexandria-cloudfront-logs-<account-id>/raw/app/year=YYYY/month=MM/day=DD/`
  (AWS generates the per-file names). The `app` segment namespaces this distribution so
  future sources can use sibling prefixes; the `year=/month=/day=` partitions are
  Athena/Glue-readable. Set via `s3_delivery_configuration` on the delivery with
  `suffix_path = "{yyyy}/{MM}/{dd}"` and `enable_hive_compatible_path = true` (the hive flag
  is required — it both permits the `key=value` layout and auto-expands the bare
  placeholders into `year=`/`month=`/`day=`; literal `year={yyyy}` is rejected). The 90-day
  S3 lifecycle prunes them.
- **Querying / dashboards:** intentionally not set up. The Parquet data can be queried
  later (e.g. Athena) or fed to a dashboard if ever wanted, but nothing is provisioned or
  documented here.

## Code Improvements Backlog

### Critical Issues

| Issue                           | Location                                               | Impact                                                            |
| ------------------------------- | ------------------------------------------------------ | ----------------------------------------------------------------- |
| **Global mutable state**        | `api/services/lookup_video.go`                         | Thread safety, untestable resolvers                               |
| **Silent errors in unmarshal**  | `api/repositories/dynamodb/items.go:135,619`           | Data corruption risk - logs warning but uses uninitialized record |
| **`context.TODO()` everywhere** | All DynamoDB/S3 calls                                  | No timeout propagation, requests can hang indefinitely            |
| **Generic error messages**      | All handlers                                           | Same message for all failures makes debugging hard                |

### Code Duplication (~200 lines recoverable)

| Pattern                          | Locations                                                              | Fix                                              |
| -------------------------------- | ---------------------------------------------------------------------- | ------------------------------------------------ |
| Request binding (6 lines each)   | 10 handlers in `items.go`, `libraries.go`, `detection.go`, `search.go` | Extract `bindJSON[T]()` middleware               |
| Item response building           | `items.go:520-553`, `search.go:42-75`                                  | Extract `buildItemResponse()` helper             |
| Collection/Order normalization   | `items.go:197-205`, `288-296`, `359-367`, `432-440`                    | Extract `normalizeCollectionOrder()`             |
| DynamoDB record → domain mapping | `items.go:253-282`, `313-340`, `616-645`                               | Extract `mapPersistenceItemToDomain()`           |

### Go Best Practices

| Issue                         | Locations                                                                                             | Recommendation                                                                                |
| ----------------------------- | ----------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| Magic numbers                 | `items.go:45-46` (order 1-1000), `items.go:150` (page size 20), `index-items/main.go:222` (batch 100) | Define constants: `MinCollectionOrder`, `MaxCollectionOrder`, `MaxPageSize`, `IndexBatchSize` |
| Deferred close ignores errors | Multiple `defer func() { _ = reader.Close() }()`                                                      | Log close errors: `if err := reader.Close(); err != nil { log.Error()... }`                   |
| Missing nil checks            | Inconsistent across handlers                                                                          | Apply consistently before pointer dereference                                                 |
| Error wrapping loses context  | `services/libraries.go:14-17`                                                                         | Use `fmt.Errorf("getting library: %w", err)`                                                  |
| Missing tests                 | No unit tests found                                                                                   | Add test infrastructure with mocks for ports                                                  |

### API Consistency Issues

| Issue                         | Details                                                                |
| ----------------------------- | ---------------------------------------------------------------------- |
| Mixed null/optional handling  | `Picture` (CloudFront thumbnail URL, served from S3) vs `PictureUrl` (external source URL from detection APIs) represent the cover image differently |
| Collection/Order invariant    | Both required if either set, but validation only at handler level      |
| Inconsistent pagination token | Internal `continuationToken` vs API `nextToken`                        |
| Video field optionality       | `ReleaseYear`/`Duration` non-optional in models but optional in domain |

### Prioritized Action Items

**Week 1 (Critical):**

- [ ] Fix `LibrayName` → `LibraryName` typo (coordinate with frontend)
- [ ] Refactor the video resolvers to inject via DI instead of global `init()`
- [ ] Extract request binding middleware
- [ ] Propagate `context.Context` through repository layer

**Week 2 (Quality):**

- [ ] Create custom error types (`NotFoundError`, `ValidationError`)
- [ ] Extract duplicate item response building
- [ ] Define constants for magic numbers
- [ ] Fix silent error handling in unmarshal

**Week 3 (Testing):**

- [ ] Add mock implementations for ports
- [ ] Unit tests for handlers (validation, error paths)
- [ ] Unit tests for services (business logic)
- [ ] Integration tests for sharing flow

### DynamoDB Data Model

#### Schema Overview

Single table `alexandria` with composite primary key + 2 GSIs:

```
Table: alexandria
├── PK (Hash)     - Partition key
├── SK (Range)    - Sort key
├── GSI1 (GSI1PK, GSI1SK) - Query-focused
└── GSI2 (GSI2PK, GSI2SK) - Owner-wide searches
```

#### Entity Key Patterns

| Entity         | PK                    | SK                                              | GSI1PK                                          | GSI1SK                              |
| -------------- | --------------------- | ----------------------------------------------- | ----------------------------------------------- | ----------------------------------- |
| LIBRARY        | `owner#<ownerId>`     | `library#<libraryId>`                           | `owner#<ownerId>`                               | `library#<name>`                    |
| COLLECTION     | `owner#<ownerId>`     | `library#<libId>#collection#<collectionId>`     | `owner#<ownerId>#library#<libId>`               | `item#<name>`                       |
| LIBRARY_ITEM   | `owner#<ownerId>`     | `library#<libId>#item#<itemId>`                 | `owner#<ownerId>#library#<libId>`               | `item#<collection>#<order>#<title>` |
| SHARED_LIBRARY | `owner#<recipientId>` | `shared-library#<libraryId>`                    | -                                               | -                                   |
| ITEM_EVENT     | `owner#<ownerId>`     | `library#<libId>#item#<itemId>#event#<ISO8601>` | `owner#<ownerId>#library#<libId>#item#<itemId>` | `event#<ISO8601>`                   |

#### GSI1SK Complexity

`persistence/models.go:93-100`: Sort key format varies based on collection/order presence:

- Collection: `item#<name>` (same prefix as items so they're queried together)
- Item with collection: `item#<collection>#<order_padded_5digits>#<title>`
- Item without collection: `item#<title>`

**Note**: The grouping algorithm uses two-pass collection-by-ID lookup instead of relying on sort order,
because standalone items whose titles start with a collection name can sort between the collection and
its items (space ASCII 32 < hash ASCII 35).

#### Denormalization (Intentional)

| Field                 | Duplicated In                         | Updated By                 |
| --------------------- | ------------------------------------- | -------------------------- |
| `LibraryName`         | Every LIBRARY_ITEM                    | consistency-manager stream |
| `CollectionName`      | Every LIBRARY_ITEM in collection      | consistency-manager stream |
| `OwnerName`/`OwnerId` | LIBRARY, LIBRARY_ITEM, SHARED_LIBRARY | consistency-manager stream |
| GSI1SK/GSI2SK         | Computed on write                     | Repository layer           |

#### Eventual Consistency Windows

| Operation         | Lag                                   | Reason                                       |
| ----------------- | ------------------------------------- | -------------------------------------------- |
| Library rename    | ~100ms                                | consistency-manager updates items via stream |
| Collection rename | ~100ms                                | consistency-manager updates items via stream |
| Collection delete | ~100ms                                | consistency-manager orphans items via stream |
| New item          | ~100ms                                | indexer updates Bluge index via stream       |
| Share/unshare     | Immediate (DynamoDB), ~100ms (search) | Async S3 manifest update                     |

#### DynamoDB Issues

| Issue                             | Location                                   | Impact                                           | Fix                                                                                            |
| --------------------------------- | ------------------------------------------ | ------------------------------------------------ | ---------------------------------------------------------------------------------------------- |
| **Typo: `TypSharedLibrary`**      | `persistence/models.go:12`                 | Inconsistent naming                              | Rename to `TypeSharedLibrary`                                                                  |
| ~~**Delete queries main table**~~ | `libraries.go:63`                          | ~~Full PK scan instead of GSI1~~                 | ✅ Correct: main table is optimal (single PK, SK prefix matches all). See optimizations below. |
| **Read-modify-write race**        | `UnshareLibrary` in `libraries.go:302-350` | Concurrent unshare can lose updates              | Use SET expressions directly                                                                   |
| ~~**Negative order allowed**~~    | `persistence.go:72`                        | ~~`*int` allows -1, breaks `%05d` padding sort~~ | ✅ Fixed: validation now enforces 1-1000                                                       |
| **Encrypted pagination tokens**   | `items.go:33-100`                          | AES-GCM overhead per page                        | Consider plain base64 if internal-only                                                         |
| **Manual batch chunking**         | `libraries.go:114`                         | Unnecessary - SDK handles batching               | Remove `slices.ChunkBy`                                                                        |

#### Recommendations

**Schema:**

- Document all key patterns in a single reference file
- Add validation at domain level for collection/order invariant
- Consider splitting `LIBRARY_ITEM` if video attributes diverge significantly

**Performance:**

- Measure encrypted token overhead vs security benefit
- Consider caching owner metadata (static after creation)

**DeleteLibrary optimizations** (`libraries.go:58-129`):

- Add `ProjectionExpression: "PK, SK"` to reduce data transfer (currently fetches all attributes)
- Handle `UnprocessedItems` in BatchWriteItem response with retry logic
- Remove `slices.ChunkBy(records, 25)` - redundant since query already uses `Limit: 25`
