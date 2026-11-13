# AWS Emulator integration tests and domain errors — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Run the backend's real DynamoDB, S3, SSM, Cognito and SNS adapters against the local AWS Emulator in Go integration tests, give the repository and services real domain errors that the API maps to 404/409, and adapt web client v3 where those statuses would otherwise mislead.

**Architecture:** A `make test-integration` target in `packages/functions` starts a fresh `aws-emulator` container, exports the emulator's client environment plus fixed resource names, runs `go test -tags integration`, then always stops it. A build-tagged helper package `internal/emulatortest` refuses to run against anything but the emulator and provisions the table, bucket, SSM parameter, user pool and topic. Each test package's `TestMain` assigns the package-level configuration variables directly (same package), so production code needs no test hooks.

**Tech Stack:** Go 1.25, aws-sdk-go-v2 (config v1.28.6, dynamodb v1.30.4, s3 v1.53.1), gin, Docker image `aws-emulator` (1.0.343 at time of writing, unpinned), React 18 + Vitest 4 for web client v3.

**Spec:** `docs/superpowers/specs/2026-11-13-aws-emulator-integration-tests-design.md`

## Global Constraints

- Integration test files: build tag `//go:build integration`, file name `*_integration_test.go`. Plain `go test ./...` must compile none of them and must not need the emulator.
- Region `eu-central-1`. Emulator account `000000000000`. Tests refuse to run otherwise.
- Real credentials stripped before tests: `AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_PROFILE AWS_DEFAULT_PROFILE AWS_ACCOUNT_ID AWS_WEB_IDENTITY_TOKEN_FILE AWS_ROLE_ARN AWS_ROLE_SESSION_NAME AWS_CONTAINER_CREDENTIALS_RELATIVE_URI AWS_CONTAINER_CREDENTIALS_FULL_URI AWS_CONTAINER_AUTHORIZATION_TOKEN`.
- Container: name `alexandria-aws-emulator-$(EMULATOR_PORT)`, default port **9298** (meal-planner uses 9297), overridable; published on `127.0.0.1` only; `--cap-drop ALL --security-opt no-new-privileges --read-only`; `EMULATOR_TELEMETRY=off`; `--idle-timeout 1800`; mount `packages/functions/.aws-emulator` on `/home/emulator/.aws/emulator` (the parent, never the port folder).
- An emulator gap is a **skip with a printed reason** naming the operation and the emulator version — never a silent pass, never a failure. Production code is never rewritten to suit the emulator; no `if testing` branches.
- Tests never depend on each other's data or order: every test uses fresh random ids (`identifier.NewId()` or equivalent) for owners, libraries, items, collections and users.
- Terraform is the schema source: table = `packages/infrastructure/dynamodb.tf` (PK/SK, GSI1 GSI1PK/GSI1SK, GSI2 GSI2PK/GSI2SK, projection ALL, on demand); user pool custom attributes `Id`, `Approved` = `packages/infrastructure/cognito.tf`. The helper names the `.tf` file it mirrors in a comment.
- Comments explain WHY, in English. Conventional Commits, one commit per task, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Commit on the checked-out branch (`main`); never branch, never push.
- Go lint: `make -C packages/functions lint`. Web lint/test: `yarn --cwd packages/web-client-v3 lint` and `yarn --cwd packages/web-client-v3 test`.
- Web copy is app-authored; the server's `message` is never shown to the reader (`src/api/client.js`).
- A real bug an integration test uncovers is fixed in the task that found it, in the same commit as the test that caught it, and named in the commit body.

## Review Focus

1. **A run that silently reaches real AWS** when a developer's shell has `AWS_PROFILE` or SSO env set — expected: refusal before any request. Pinned by Task 1's `TestConfigRefusesANonLoopbackEndpoint`.
2. **A green run while the emulator is missing or the image absent** — expected: non-zero exit with a message naming `make -C ../platform/aws-emulator update`. Pinned by Task 1, Step 6 (manual check with a bogus image name).
3. **A failed test run that still exits 0, or leaves the container behind** — expected: run status preserved, container gone. Pinned by Task 1, Step 7.
4. **Two packages racing on the same S3 index object** (`go test` runs packages in parallel) — expected: no flake. Each package's `TestMain` sets its own `GLOBAL_INDEX_FILE_NAME`/`SHARE_LIBRARIES_FILE_NAME` (Tasks 6 and 9).
5. **ShareLibrary on a library deleted meanwhile** creates a phantom library record (its `Update` has no condition today) — expected: `domain.ErrLibraryNotFound` and no record written. Pinned by Task 3's `TestShareLibrary_UnknownLibrary_ReturnsNotFoundAndWritesNothing`.

---

## File Structure

```
packages/functions/
├── Makefile                                   # + emulator-up, emulator-down, test-integration; lint with the tag
├── .gitignore                                 # new: .aws-emulator/
├── internal/emulatortest/emulatortest.go      # new, tag integration: guard + provisioning + skip helper
├── internal/emulatortest/emulatortest_integration_test.go  # smoke: production clients reach the emulator
├── internal/domain/errors.go                  # sentinels
├── api/handlers/errors.go                     # respondError: sentinel -> status
├── api/handlers/errors_test.go
├── api/repositories/dynamodb/errors.go        # conditionFailed(err)
├── api/repositories/dynamodb/main_integration_test.go
├── api/repositories/dynamodb/{libraries,items,collections}_integration_test.go
├── api/repositories/s3/{main,storage}_integration_test.go
├── api/repositories/cognito/cognito_integration_test.go
├── user-approval/cmd/adapters_integration_test.go
├── consistency-manager/cmd/main_integration_test.go
└── index-items/cmd/main_integration_test.go
packages/web-client-v3/src/components/LibraryActionsSheet.jsx (+ .errors.test.jsx)
packages/web-client-v3/src/components/{ItemActionsSheet,LendSheet}.jsx, pages/{ItemDetail,ItemHistory}.jsx
Makefile (root)                                 # + backend-test-integration
```

---

### Task 1: Emulator harness

**Files:**
- Modify: `packages/functions/Makefile` (add targets; change `lint`/`format` to pass `--build-tags integration`)
- Create: `packages/functions/.gitignore` with `.aws-emulator/`
- Create: `packages/functions/internal/emulatortest/emulatortest.go`
- Create: `packages/functions/internal/emulatortest/emulatortest_integration_test.go`
- Modify: `Makefile` (root): `backend-test-integration: ## Run backend integration tests against the AWS Emulator` → `make -C packages/functions test-integration`
- Modify: `README.md` (how to run, prerequisite image), `.claude/backend.md` (new `### Integration tests` under `## Design`)

**Interfaces:**
- Produces (package `emulatortest`, all `//go:build integration`):
  - `const Region = "eu-central-1"`
  - `func Config(ctx context.Context) (aws.Config, error)` — loopback `AWS_ENDPOINT_URL` check, then STS account must be `000000000000`
  - `func Run(m *testing.M, setup func(ctx context.Context, cfg aws.Config) error) int`
  - `func CreateTable(ctx, cfg, name string) error` — PK/SK + GSI1 + GSI2 (ALL), idempotent on `ResourceInUseException`, waits ACTIVE
  - `func CreateBucket(ctx, cfg, name string) error` — `LocationConstraint=eu-central-1`, idempotent on `BucketAlreadyOwnedByYou`
  - `func PutSecureParameter(ctx, cfg, name, value string) error` — SecureString, `Overwrite: true`
  - `func CreateUserPool(ctx, cfg, name string) (string, error)` — custom `Id` (1..50), `Approved` (1..5)
  - `func CreateUser(ctx, cfg, poolId, username string, attributes map[string]string) error` — `MessageAction: SUPPRESS`
  - `func UserAttribute(ctx, cfg, poolId, username, name string) (value string, found bool, err error)`
  - `func CreateTopic(ctx, cfg, name string) (string, error)`
  - `func SkipIfUnsupported(t testing.TB, err error, operation string)` — `t.Skipf("emulator %s: %s not supported: %v", Version(), operation, err)` when the smithy `APIError.ErrorCode()` is `NotImplemented`; otherwise returns
  - `func SkipKnownGap(t testing.TB, operation, reason string)` — unconditional `t.Skipf` with the same prefix, for gaps recognised by message
  - `func Version() string` — `EMULATOR_VERSION` env (exported by the Makefile from `docker run --rm aws-emulator -v`), `"unknown"` if unset
- Fixed environment exported by `EMULATOR_ENV` (Makefile), consumed by every later task: `REGION=eu-central-1`, `DYNAMODB_TABLE_NAME=alexandria`, `S3_PICTURES_BUCKET=alexandria-test`, `S3_INDEX_BUCKET=alexandria-test`, `GLOBAL_INDEX_FILE_NAME=global-index.tar.gz`, `SHARE_LIBRARIES_FILE_NAME=shared-libraries.json`, `LEK_SECRET_KEY=alexandria.lastevaluatedkey.secret`, `EMULATOR_VERSION=<from image>`, plus the AWS client variables below.

Copy the shape of meal-planner's targets (`../meal-planner/packages/functions/Makefile`, `emulator-up`/`emulator-down`/`test-integration`) and helper (`../meal-planner/packages/functions/internal/emulatortest/emulatortest.go`), adapted to the values above. Differences from meal-planner: no `--network`, no TTL, two GSIs, plus the bucket/parameter helpers and skip helpers.

- [ ] **Step 1: Write the smoke tests** in `emulatortest_integration_test.go`

```go
// Proves the production construction path (LoadDefaultConfig + region, as every adapter does)
// is redirected by the Makefile environment alone, and that S3 resolves path-style on an IP endpoint.
func TestProductionClientsReachTheEmulator(t *testing.T) {
    cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(os.Getenv("REGION")))
    // CreateTable(alexandria) then PutItem/GetItem round-trip a {PK,SK} row via dynamodb.NewFromConfig(cfg)
    // CreateBucket(alexandria-test) then PutObject/GetObject round-trip "smoke/<random>" via s3.NewFromConfig(cfg)
    // assert bodies equal
}
func TestConfigRefusesANonLoopbackEndpoint(t *testing.T) {
    t.Setenv("AWS_ENDPOINT_URL", "https://dynamodb.eu-central-1.amazonaws.com")
    _, err := emulatortest.Config(ctx)
    // assert err != nil and contains "not a local emulator endpoint"
}
func TestSkipIfUnsupportedSkipsOnNotImplemented(t *testing.T) {
    // call an operation the emulator scaffolds but does not implement (gamelift ListFleets
    // answered NotImplemented on 1.0.343) inside t.Run; assert the subtest reports Skipped()
}
```

- [ ] **Step 2: Run it to see it fail** — `make -C packages/functions test-integration` → FAIL: target or package does not exist.
- [ ] **Step 3: Implement the Makefile targets, `.gitignore`, and `emulatortest.go`** per the Interfaces block. `emulator-up` builds the image from `$(PLATFORM_DIR)/aws-emulator` (default `$(abspath $(CURDIR)/../../../platform)`) when absent, waits on `/__admin/health`, prints the last 20 log lines and removes the container if it never gets healthy. `test-integration` runs `go test -tags integration -count=1 ./...` under `EMULATOR_ENV` and always calls `emulator-down`, exiting with the test status. If `TestProductionClientsReachTheEmulator` fails on endpoint resolution, upgrade only the SDK modules that do not honour `AWS_ENDPOINT_URL` (`go get` + `go mod tidy`) and say so in the commit body; if S3 does not go path-style, force it through configuration the SDK reads (a project-local shared config file with `s3 = addressing_style = path`, pointed to by the test environment), not through code.
- [ ] **Step 4: Run** `make -C packages/functions test-integration` → PASS, then `docker ps -a --filter name=alexandria-aws-emulator` → empty.
- [ ] **Step 5: Run** `go test ./...` in `packages/functions` (no emulator) → PASS with the same packages as before; `make -C packages/functions lint` → clean.
- [ ] **Step 6: Missing image check** — `make -C packages/functions test-integration EMULATOR_IMAGE=aws-emulator-missing PLATFORM_DIR=/nonexistent` → non-zero exit, message names the platform repo.
- [ ] **Step 7: Failing-run check** — temporarily add `t.Fatal("x")` to a smoke test, run the target → exit status non-zero and no container left; remove the line.
- [ ] **Step 8: Docs** — README: `make backend-test-integration`, prerequisite `make -C ../platform/aws-emulator update`, port override. `.claude/backend.md`: harness, tag, skip policy, fixed env names.
- [ ] **Step 9: Commit** — `test(functions): run integration tests against a local aws emulator`

---

### Task 2: Domain errors and their HTTP statuses

**Files:**
- Modify: `packages/functions/internal/domain/errors.go`
- Create: `packages/functions/api/handlers/errors.go`, `api/handlers/errors_test.go`
- Modify: `api/handlers/{libraries,items,collections,search}.go` (every branch answering 500 after a service call), `api/openapi.yaml`, `.claude/backend.md`

**Interfaces:**
- Produces (`internal/domain`):
  ```go
  var ErrNotFound = errors.New("not found")
  var ErrConflict = errors.New("conflict")
  var ErrLibraryNotFound    = fmt.Errorf("library %w", ErrNotFound)
  var ErrItemNotFound       = fmt.Errorf("item %w", ErrNotFound)      // existing name kept
  var ErrCollectionNotFound = fmt.Errorf("collection %w", ErrNotFound)
  var ErrUserNotFound       = fmt.Errorf("user %w", ErrNotFound)
  var ErrShareNotFound      = fmt.Errorf("share %w", ErrNotFound)
  ```
  Conflicts are wrapped where raised: `fmt.Errorf("%w: <reason>", domain.ErrConflict)`.
- Produces (`handlers`): `func respondError(c *gin.Context, err error, fallback string)` — `errors.Is(err, domain.ErrNotFound)` → 404, `errors.Is(err, domain.ErrConflict)` → 409, else 500; body `{"message": fallback}` for 500 and a fixed `"Not found."` / `"Conflict."` otherwise (the client never shows it).

- [ ] **Step 1: Write the failing test** `TestRespondError_MapsSentinelsToStatus` (table: `ErrLibraryNotFound`→404, `fmt.Errorf("wrap: %w", domain.ErrItemNotFound)`→404, `fmt.Errorf("%w: already shared", domain.ErrConflict)`→409, `errors.New("boom")`→500) using `httptest.NewRecorder` + `gin.CreateTestContext`. Keep `items_test.go`'s existing 404/500 tests green.
- [ ] **Step 2: Run** `go test ./api/handlers/ -run TestRespondError` → FAIL (undefined).
- [ ] **Step 3: Implement** the sentinels and `respondError`; replace every post-service 500 branch with `respondError`, and the `strings.Contains(err.Error(), "already exists"/"not found")` checks in `handlers/collections.go` with it. Validation 400s and the 403 middleware stay as they are.
- [ ] **Step 4: Run** `go test ./...` → PASS; lint clean.
- [ ] **Step 5: openapi.yaml** — add `404` and `409` responses (description only, `{"message"}` body) to every operation whose service can now return them; list per operation from the mapping in Task 3–5 Interfaces. `.claude/backend.md`: a short "Errors" subsection (sentinel → status).
- [ ] **Step 6: Commit** — `feat(api): answer 404 and 409 from domain errors instead of 500`

---

### Task 3: Libraries and sharing — repository errors + integration tests

**Files:**
- Create: `api/repositories/dynamodb/errors.go`, `api/repositories/dynamodb/main_integration_test.go`, `api/repositories/dynamodb/libraries_integration_test.go`
- Modify: `api/repositories/dynamodb/libraries.go`, `api/services/libraries.go`

**Interfaces:**
- Consumes: Task 1 helpers, Task 2 sentinels.
- Produces: `func conditionFailed(err error) bool` — true for `*types.ConditionalCheckFailedException`, and for `*types.TransactionCanceledException` whose `CancellationReasons` contain `Code == "ConditionalCheckFailed"` (the emulator returns these reasons, checked on 1.0.343).
- `TestMain` (package `dynamodb`): `emulatortest.Run`; `CreateTable(cfg, tableName)`; `PutSecureParameter(cfg, secretKeyParam, <32 random ASCII chars>)` (AES-256 key length); keeps `emuCfg` for raw assertions; builds `repo := NewDynamoDB(emulatortest.Region)`.
- Mapping (repository): `GetLibrary` missing → `ErrLibraryNotFound`; `UpdateLibrary` condition failed → `ErrLibraryNotFound`; `ShareLibrary` — add `ConditionExpression: attribute_exists(PK)` to the library `Update`, condition failed → `ErrLibraryNotFound`; `UnshareLibrary` condition failed → `ErrShareNotFound`.
- Mapping (service `libraries.go`): "cannot delete shared library" → `ErrConflict`; "already shared with" → `ErrConflict`; "not shared with" → `ErrShareNotFound`; Cognito lookup errors pass through (Task 7 makes them `ErrUserNotFound`).

- [ ] **Step 1: Write the failing tests** (each with fresh ids):
  - `TestPutAndGetLibrary_RoundTrips` — fields equal after Put/Get.
  - `TestGetLibrary_Unknown_ReturnsLibraryNotFound` — `errors.Is(err, domain.ErrLibraryNotFound)`.
  - `TestUpdateLibrary_Unknown_ReturnsLibraryNotFound`.
  - `TestQueryLibraries_ReturnsOnlyTheOwnersLibrariesInGSI1Order` — two owners, three libraries; assert ids and order.
  - `TestDeleteLibrary_RemovesTheLibraryAndItsItems` — library + 2 items; after delete, raw `Query` on PK prefix via `emuCfg` returns nothing.
  - `TestShareLibrary_MaterialisesShareAndAppendsSharedTo` — `GetSharedLibrary(sharedTo, libId)` returns owner id; `GetLibrary` shows `SharedTo` with the user name.
  - `TestShareLibrary_UnknownLibrary_ReturnsNotFoundAndWritesNothing` — `ErrLibraryNotFound`; raw `GetItem` on both keys returns no item.
  - `TestUnshareLibrary_RemovesShare` / `TestUnshareLibrary_NotShared_ReturnsShareNotFound`.
  - `TestGetSharedLibrary_NotShared_ReturnsEmpty` — `("", nil)` (unchanged contract: callers fall back to owned lookup).
- [ ] **Step 2: Run** `make -C packages/functions test-integration` → new tests FAIL on the error assertions and the phantom record.
- [ ] **Step 3: Implement** `conditionFailed` and the mappings above; update service unit tests if a stub returned the old strings.
- [ ] **Step 4: Run** integration target and `go test ./...` → PASS; lint clean.
- [ ] **Step 5: Commit** — `fix(api): libraries report not-found and conflicts, and sharing cannot create a phantom library`

---

### Task 4: Items, item events and batch reads — repository errors + integration tests

**Files:**
- Create: `api/repositories/dynamodb/items_integration_test.go`
- Modify: `api/repositories/dynamodb/items.go`, `api/services/items.go`

**Interfaces:**
- Consumes: Task 3 `TestMain`, `conditionFailed`.
- Mapping (repository): `UpdateLibraryItem` and `DeleteLibraryItem` condition failed → `ErrItemNotFound` (`GetLibraryItem` already returns it).
- Mapping (service `items.go`): "item already lent" (lend, delete history) and "item not lent" (return) → `ErrConflict`; "collection not found" → `ErrCollectionNotFound` (after Task 5 this comes from `GetCollection`; until then wrap the existing nil check).

- [ ] **Step 1: Write the failing tests:**
  - `TestPutAndGetLibraryItem_RoundTripsBookAndVideo`.
  - `TestUpdateLibraryItem_Unknown_ReturnsItemNotFound`, `TestDeleteLibraryItem_Unknown_ReturnsItemNotFound`.
  - `TestQueryItemsByLibrary_PaginatesWithAnOpaqueToken` — 5 items, page size 2: three pages, union = all 5 ids, no duplicates, token is not plain JSON (it is AES-GCM encrypted with the SSM key).
  - `TestQueryItemsByLibrary_RejectsATamperedToken` — flip one byte of the token → error.
  - `TestQueryLibraryContentGrouped_GroupsByCollection` — items in 2 collections + 1 loose; assert grouping and order.
  - `TestGetMatchedItems_ReturnsMoreThanHundredInRequestedOrder` — 130 items; reversed key list in, same order out.
  - `TestItemEvents_PutQueryDelete` — two events, query returns newest first, delete leaves none.
- [ ] **Step 2: Run** the integration target → FAIL on the not-found assertions.
- [ ] **Step 3: Implement** the mappings.
- [ ] **Step 4: Run** integration target and `go test ./...` → PASS; lint clean.
- [ ] **Step 5: Commit** — `fix(api): items report not-found and lending conflicts as domain errors`

---

### Task 5: Collections — repository errors + integration tests

**Files:**
- Create: `api/repositories/dynamodb/collections_integration_test.go`
- Modify: `api/repositories/dynamodb/collections.go`, `api/services/collections.go`, `api/services/items.go:176,269`, `api/handlers/collections.go:151`

**Interfaces:**
- Changes contract: `GetCollection` returns `(nil, domain.ErrCollectionNotFound)` instead of `(nil, nil)`; every caller switches from `== nil` to `errors.Is`. `GetCollectionByName` keeps `(nil, nil)` — absence is the normal answer of a duplicate check.
- Mapping: `UpdateCollection`/`DeleteCollection` condition failed → `ErrCollectionNotFound`; service "collection with this name already exists" → `ErrConflict`.

- [ ] **Step 1: Write the failing tests:** `TestGetCollection_Unknown_ReturnsCollectionNotFound`; `TestUpdateCollection_Unknown_ReturnsCollectionNotFound`; `TestDeleteCollection_Unknown_ReturnsCollectionNotFound`; `TestGetCollectionByName_FindsExactNameViaGSI1`; `TestQueryCollectionsByLibrary_ReturnsOnlyThatLibrary`; `TestIncrementCollectionItemCount_AddsDelta` (+2 then −1 → 1); `TestGetMaxOrderInCollection_ReturnsHighestOrder`.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** contract change and mappings; fix callers and their unit tests.
- [ ] **Step 4: Run** integration target and `go test ./...` → PASS; lint clean.
- [ ] **Step 5: Commit** — `fix(api): a missing collection is an error, not a nil result`

---

### Task 6: S3 object storage integration tests

**Files:**
- Create: `api/repositories/s3/main_integration_test.go`, `api/repositories/s3/storage_integration_test.go`

**Interfaces:**
- `TestMain` (package `storage`): `CreateBucket(cfg, bucketName)`; `os.Setenv("GLOBAL_INDEX_FILE_NAME", "api-storage-global-index.tar.gz")` and `os.Setenv("SHARE_LIBRARIES_FILE_NAME", "api-storage-shared-libraries.json")` so it never races index-items' package (Review Focus 4).

- [ ] **Step 1: Write the tests:** `TestPutGetPicture_RoundTrips`; `TestDeletePicture_RemovesOnlyThatPicture`; `TestDeletePictures_RemovesEveryPictureOfTheLibraryOnly` — 3 pictures in lib A, 1 in lib B; lib B's picture survives; `TestGetPicture_Missing_ReturnsError`; `TestGetSharedLibraries_ParsesManifest` — upload a JSON manifest via raw `PutObject`, assert map; `TestGetBlugeIndex_DownloadsAndUnpacksArchive` — build a one-document Bluge index with `searchindex.NewDocument`, tar.gz it, upload, call `GetBlugeIndex`, open a reader on the returned dir, `searchindex.TextQuery` finds the document; cleanup func removes the dir.
- [ ] **Step 2: Run** integration target → PASS expected (no production change); any failure is a real bug or an emulator gap — fix the bug, or `SkipIfUnsupported`.
- [ ] **Step 3: Lint; Commit** — `test(api): cover s3 object storage against the emulator`

---

### Task 7: Cognito and SNS adapters

**Files:**
- Create: `api/repositories/cognito/cognito_integration_test.go`, `user-approval/cmd/adapters_integration_test.go`
- Modify: `api/repositories/cognito/cognito.go`

**Interfaces:**
- `TestMain` (package `cognito`): `CreateUserPool`, assign package var `userPoolId`.
- Mapping: `GetUserIdFromUserName` with no matching user → `fmt.Errorf("%w: no user with email %s", domain.ErrUserNotFound, userName)`. Missing `custom:Id` stays a plain error (500: a broken account, not a client mistake).
- user-approval (package `main`): build adapters with `newCognito(emulatortest.Region, poolId)` and `newNotifier(emulatortest.Region, topicArn)`.

- [ ] **Step 1: Write the tests:**
  - `TestGetUserIdFromUserName_ReturnsCustomId`, `TestGetUserIdFromUserName_Unknown_ReturnsUserNotFound`, `TestGetUserIdFromUserName_NoCustomId_ReturnsError`. Known gap on 1.0.343: `ListUsers` with `email = '<value>'` answers `InvalidParameterException: Error while parsing filter`. When the error matches that message, call `emulatortest.SkipKnownGap(t, "cognito-idp ListUsers filter with single quotes", "<message>")` — production uses this filter and must not change.
  - `TestApproveUser_SetsApprovedTrue` (assert via `emulatortest.UserAttribute`), `TestDeleteUser_RemovesUser`, `TestIsApproved_ReflectsAttribute`, `TestNotify_PublishesToTopic` (no error).
- [ ] **Step 2: Run** → the not-found test FAILS (plain error today).
- [ ] **Step 3: Implement** the mapping; `ShareLibrary` with an unknown email now answers 404 through Task 2's `respondError`.
- [ ] **Step 4: Run** integration target and `go test ./...` → PASS or documented skip; lint clean.
- [ ] **Step 5: Commit** — `feat(api): sharing with an unknown email is a not-found, and cover cognito and sns`

---

### Task 8: consistency-manager through hand-built stream events

**Files:**
- Create: `consistency-manager/cmd/main_integration_test.go`

**Interfaces:**
- Consumes: `handler(events.DynamoDBEvent) error` (package `main`), `processing.*Handler`, `persistence` key builders. Rows are seeded with raw `PutItem` in the persisted shape (`persistence.LibraryItem`, `persistence.Collection`, `persistence.Library` + `attributevalue.MarshalMap`), and events carry `NewImage`/`OldImage` built from the same records (convert with `ddbconversions` as index-items does, or construct `events.DynamoDBAttributeValue` directly).

- [ ] **Step 1: Write the tests:** `TestLibraryRename_PropagatesToEveryItem` (MODIFY Library with new name → every item's `LibraryName` updated); `TestCollectionRename_PropagatesToItsItems`; `TestCollectionDelete_DetachesItsItems` (assert the exact attributes `DeleteCollectionHandler` clears); `TestUnknownEntityType_ChangesNothing`. Because the handlers log and swallow errors, assert the resulting rows — and before asserting, run one `BatchExecuteStatement` probe through `emulatortest.SkipIfUnsupported` so a missing operation is a skip, never a green run (PartiQL batch worked on 1.0.343).
- [ ] **Step 2: Run** → PASS expected; a failure is a real bug to fix (Global Constraints) or a gap to skip.
- [ ] **Step 3: Lint; Commit** — `test(consistency-manager): cover renames and deletes against the emulator`

---

### Task 9: index-items through hand-built stream events and full resync

**Files:**
- Create: `index-items/cmd/main_integration_test.go`

**Interfaces:**
- Consumes: `streamHandler(events.DynamoDBEvent) error`, `fullResync() error`, `storage.NewObjectStorage(region).GetBlugeIndex()` and `.GetSharedLibraries()` from `api/repositories/s3`, `searchindex.TextQuery`.
- `TestMain`: `CreateTable`, `CreateBucket`, own index file names (`index-items-global-index.tar.gz`, `index-items-shared-libraries.json`) via `os.Setenv`.

- [ ] **Step 1: Write the tests:** `TestStreamInsert_MakesTheItemSearchable` (INSERT of an item titled "L'Étranger" → search "etranger" finds its `DocumentId`); `TestStreamRemove_DropsTheItemFromTheIndex`; `TestStreamShare_WritesTheSharedLibrariesManifest` (INSERT of a SharedLibrary row → `GetSharedLibraries` lists it); `TestFullResync_RebuildsFromTheTable` (seed rows with raw `PutItem`, run `fullResync`, search finds them). Tests in this package run sequentially (no `t.Parallel`): they share one index object.
- [ ] **Step 2: Run** → PASS expected; fix real bugs, skip gaps.
- [ ] **Step 3: Lint; Commit** — `test(index-items): cover stream indexing and full resync against the emulator`

---

### Task 10: Web client v3 — messages for the new statuses

**Files:**
- Modify: `src/components/LibraryActionsSheet.jsx`, `src/components/LendSheet.jsx`, `src/components/ItemActionsSheet.jsx`, `src/pages/ItemDetail.jsx`, `src/pages/ItemHistory.jsx` (all under `packages/web-client-v3`)
- Create: `src/components/LibraryActionsSheet.errors.test.jsx`, `src/components/LendSheet.errors.test.jsx`
- Modify: `.claude/ui-v3.md` (LibraryActionsSheet and item-action sections)

**Interfaces:**
- Consumes: `ApiError` (`src/api/client.js`) with `.status`. The new statuses come from Tasks 2–7: share → 404 unknown reader / 409 already shared; delete library → 409 while shared; lend → 409 already lent; return → 409 not lent; clear history → 409 while lent.

Exact copy (app-authored):
- Share, 404 → on the email **Field** `error`: `No reader has that email address.`
- Share, 409 → on the email Field `error`: `This library is already shared with that reader.`
- Delete library, 409 → the sheet's alert: `Unshare this library from every reader before deleting it.`
- Lend / return / clear history, 409 → the screen's existing action error: `This item changed since you opened it.` and re-read the item (the screens already have a `load()`/`onChanged` re-read path).

- [ ] **Step 1: Write the failing tests** (Vitest + Testing Library, mocking `@/api` like `pages/UnshareLibrary.test.jsx`): share rejecting `new ApiError('x', 404)` shows the 404 copy inside the email field's note (`aria-invalid="true"` on the input); 409 likewise; delete rejecting 409 shows the delete copy in `role="alert"`; `LendSheet` rejecting 409 shows the item copy and calls the re-read callback. Also assert a 500 still shows `err.message` unchanged.
- [ ] **Step 2: Run** `yarn --cwd packages/web-client-v3 test` → new tests FAIL.
- [ ] **Step 3: Implement** — intercept `err.status` before falling back to `err.message`; share errors move from the sheet alert to the Field's `error` prop. Apply the 409 handling to the other lend/return/clear-history call sites listed in Files.
- [ ] **Step 4: Run** test + lint → PASS. (No preview check: mock mode never produces these statuses.)
- [ ] **Step 5: Docs** — `.claude/ui-v3.md`: the four messages and where they appear. `DESIGN.md` untouched (existing Field error).
- [ ] **Step 6: Commit** — `fix(web-client-v3): say what to fix when sharing, deleting or lending conflicts`

---

### Task 11: Whole-suite verification

- [ ] **Step 1:** `make backend-test-integration` from the root → PASS; every skip prints the operation and emulator version (`go test -v` output shows `--- SKIP` lines with reasons). Capture the run with `tee` to a log before filtering.
- [ ] **Step 2:** `go test ./...` and `make -C packages/functions lint` in `packages/functions` → PASS / clean; `yarn --cwd packages/web-client-v3 test` and `lint` → PASS / clean.
- [ ] **Step 3:** `docker ps -a --filter name=alexandria-aws-emulator` → empty; `git status` → no `.aws-emulator` files tracked.
- [ ] **Step 4:** Check `.claude/backend.md`, `README.md`, `api/openapi.yaml`, `.claude/ui-v3.md` describe what shipped (skips listed by name in `.claude/backend.md`). Commit any doc fix as `docs: …`.
