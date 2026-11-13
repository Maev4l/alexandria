# Integration tests against the AWS Emulator, and domain errors — design

## Intent

The backend's Go tests never touch AWS. They are unit tests built on hand-written fakes
(`stubDatabase`, fake batch fetchers, fake approvers and notifiers), so everything that
depends on how AWS actually behaves goes untested until a deploy: DynamoDB key and index
design, queries and pagination, conditional writes, batch limits, S3 object layout, and the
Cognito and SNS calls.

The goal is **more integration tests overall, DynamoDB and S3 above all**: tests that run
the real adapter code against the AWS Emulator (AWS's local emulator of its service APIs),
with no AWS account needed and no way of reaching the production table, bucket or user pool.

Writing those tests showed that most repository methods have no defined error for "not
found" or "conflict", so a missing library or a failed conditional write reaches the reader
as a 500. This work therefore also adds domain errors, maps them to 404 and 409, and adjusts
web client v3 where the new status would otherwise show a misleading message.

## The emulator

- It is a shared, project-agnostic Docker image tagged `aws-emulator`, built from the
  platform repository (`../platform/aws-emulator`, `make update` or `make build`). This
  project only chooses its own container name, port and state folder.
- The image's `README.md` documents how to run it and the client environment it needs
  (`AWS_ENDPOINT_URL`, the per-run credentials, config and CA files, stripping real
  credentials). **meal-planner** (`../meal-planner/packages/functions/Makefile`, the
  `emulator-up`, `emulator-down` and `test-integration` targets, and the
  `internal/emulatortest` package) is a working example. Copy its approach.
- What was checked against the installed image (version 1.0.343): DynamoDB (create table
  with indexes and a stream), S3, SSM (SecureString), Cognito (create user pool), SNS
  (create topic) and STS (account `000000000000`) all work. It validates input as strictly
  as real AWS does (table names under 3 characters are rejected, for example), and a new
  table is not ready right away: wait until it is ACTIVE before writing to it.
- State is in memory only. Every run starts empty.
- It cannot test IAM policies: it accepts every request signed with its own keys.

## Goals

1. A `make test-integration` target in `packages/functions` that starts a fresh emulator
   container, runs the Go tests tagged `integration` against it, and **always** stops the
   container afterwards, keeping the test run's exit status. Add a root Makefile target
   that delegates to it (`backend-test-integration`, following the root's naming).
2. Integration tests (build tag `integration`, files named `*_integration_test.go`) for:
   - **DynamoDB repository** (`api/repositories/dynamodb`): every public method of
     libraries, items, collections, sharing, item events and batch reads, against a real
     `alexandria` table that matches `packages/infrastructure/dynamodb.tf`: PK/SK, GSI1
     (GSI1PK/GSI1SK), GSI2 (GSI2PK/GSI2SK), all with projection ALL. This is the priority.
     Cover what a fake cannot show: the right items come back from each index, in the
     right order; pagination tokens round-trip (they are AES-encrypted with a key read
     from SSM); conditional writes and not-found cases return the domain errors of
     goal 4; batch reads above 100 keys work.
   - **S3 object storage** (`api/repositories/s3`): put, get and delete a picture,
     delete all of a library's pictures (more than one listing page if practical), read
     the shared-libraries manifest, and download and unpack the Bluge index archive.
   - **SSM**: the encryption-key parameter (`LEK_SECRET_KEY`), seeded as a SecureString
     with a valid AES key length, and read back by the pagination code above.
   - **Cognito**: `api/repositories/cognito` (`GetUserIdFromUserName`, including the
     not-found and missing-`custom:Id` cases) and the `user-approval` Cognito adapter
     (`ApproveUser`, `DeleteUser`, `IsApproved`), against a user pool with the custom
     attributes `Id` and `Approved` that `packages/infrastructure` defines.
   - **SNS**: the `user-approval` notifier publishes to a real topic without error.
   - **consistency-manager and index-items**, by calling their handlers directly with
     hand-built `events.DynamoDBEvent` records, against real DynamoDB and S3:
     consistency-manager propagates a library rename, a collection rename and a
     collection delete to the affected items; index-items writes an index archive and the
     shared-libraries manifest to S3 that the API's S3 adapter and `internal/searchindex`
     can read back (for example, an indexed item is found by a search query).
3. The plain `go test ./...` keeps running exactly what it runs today: no emulator needed,
   no build-tag files compiled.
4. **Domain errors in the DynamoDB repository, mapped to HTTP statuses.** Today only
   `GetLibraryItem` returns a domain error (`domain.ErrItemNotFound`, the one entry in
   `internal/domain/errors.go`). The rest leak whatever comes out: `GetLibrary` returns
   `errors.New("unknown library")`, `GetCollection` returns `nil, nil`, and `UpdateLibrary`,
   `UpdateCollection`, `DeleteCollection`, `UpdateLibraryItem`, `ShareLibrary`,
   `UnshareLibrary` and `DeleteLibraryItem` pass raw `ConditionalCheckFailedException` or
   `TransactionCanceledException` through. Add domain errors in `internal/domain/errors.go`
   (at least "not found" per entity and a "conflict" for a failed condition that is not a
   missing row), map the SDK errors to them in the repository, and match them with
   `errors.Is` in the handlers. A missing resource then answers **404** and a conflict
   **409**, instead of 500. The Cognito lookup gets the same treatment: sharing with an
   email that matches no user is a client error (404), not a 500. The existing
   string-matching on `"already exists"` / `"not found"` in `handlers/collections.go`
   moves to `errors.Is`. The integration tests assert these domain errors, and the
   handler unit tests assert the statuses. `api/openapi.yaml` documents every new 404 and
   409 (it documents none today).
5. **Web client v3 adjustments for the new statuses**, limited to where the new status
   would show a misleading message. What already works without change:
   `src/api/client.js` gives every 404 and 409 a generic message
   ("That could not be found…", "That conflicts with something…"); `EditItem.jsx` and
   `EditCollection.jsx` already treat a 404 as "missing"; `NewCollection.jsx` and
   `EditCollection.jsx` already intercept 409 for a duplicate collection name. What needs
   changing: the inline Share form in `src/components/LibraryActionsSheet.jsx` shows the
   generic message, which today reads "Something went wrong on our side" for an unknown
   email and would read "That could not be found. It may have been moved or deleted."
   after this change. Neither tells the reader what to fix. It gets its own message, shown
   on the field, saying no reader has that email. Apply the same check to every other
   screen whose endpoint gains a 404 or 409, and fix any that would mislead.
   Presentation reuses the existing components defined in `packages/web-client-v3/DESIGN.md`
   (the Field and its error). Copy follows `.claude/ui-v3.md`.
6. **Real bugs the tests uncover are fixed in this work** (my call), each with the test that
   caught it.

## Non-goals

- **DynamoDB Streams or Lambda wiring in the emulator**: no deploying the functions into
  the emulator, and no relying on the table's stream to trigger anything. The stream
  functions are tested only through hand-built events.
- **Rekognition and Bedrock**: the emulator returns placeholder results for both.
- **The admin CLI** (`packages/cli`): no integration tests for now.
- **CI**: the project has none, and this design does not add one.
- **user-onboarding** (my call): its Cognito and SNS calls live in the shared
  `github.com/Maev4l/platform/users-management` module, not in this repository, so they
  belong to that module's tests.
- **IAM policy checks**: the emulator cannot enforce IAM.
- **Third-party HTTP calls** (TMDB, the book-lookup proxies): these are not AWS
  interactions, even where an SSM parameter is read to configure them.

## Anti-goals: failures even if the tests pass

- A test run that can reach real AWS. Real credentials and profiles must be stripped from
  the environment before tests start (environment credentials take precedence over the
  emulator's credentials file), and the tests must refuse to run unless STS reports
  account `000000000000`.
- A leftover emulator container, or a failed run that exits 0.
- Production code that behaves differently under test: no `if testing` branches, no
  emulator-specific code paths. **Production code is never rewritten to suit the
  emulator**, for example by replacing the PartiQL `BatchExecuteStatement` in
  consistency-manager with `UpdateItem` calls because the emulator lacks it.
- A test that passes without testing anything. When the emulator lacks an operation or
  behaves differently from AWS, the test **skips with a printed reason** that names the
  operation and the emulator version (`t.Skipf`). It must not pass silently and must not
  fail. Code that swallows errors (consistency-manager logs the errors from its PartiQL
  batch and carries on) needs a test that checks the resulting data, so a gap shows up as
  a skip and never as a green run where nothing changed. Detecting the gap (a probe
  call, or recognising the emulator's error) is left to the builder.
- A test schema that drifts from Terraform without anyone noticing. The table and user
  pool are defined in one place in the test helper, with a comment naming the `.tf` file
  they mirror.
- Tests that depend on each other's data or on the order they run in.

## Constraints found in the code

- **Clients use the SDK's default config** (`config.LoadDefaultConfig` with a Region), so
  `AWS_ENDPOINT_URL`, `AWS_CA_BUNDLE`, `AWS_SHARED_CREDENTIALS_FILE` and `AWS_CONFIG_FILE`
  set by the Makefile redirect them with no code change. Check that the pinned SDK
  modules honour `AWS_ENDPOINT_URL` (config v1.28.6, dynamodb v1.30.4, s3 v1.53.1).
  Upgrade them only if they do not.
- **S3 against `https://127.0.0.1:<port>`** must use path-style addressing; the emulator
  answered `CreateBucket` with a path-style location. Check that the SDK picks path style
  for an IP endpoint. If it does not, prefer environment or config-file configuration
  over a code change.
- **Configuration is read from package-level variables**, evaluated when the package
  loads, before `TestMain`: `DYNAMODB_TABLE_NAME`, `LEK_SECRET_KEY`, `S3_PICTURES_BUCKET`,
  `USER_POOL_ID` (api cognito repository), and `S3_INDEX_BUCKET`,
  `GLOBAL_INDEX_FILE_NAME` and `SHARE_LIBRARIES_FILE_NAME` (read per call). Names that
  tests choose (table, bucket, file names, parameter name) can be fixed by the Makefile
  and created under those names. The **Cognito user pool id is generated by the
  emulator**, so it cannot be known before the test process starts. The builder picks the
  least intrusive fix (for example, creating the pool in `emulator-up` and exporting its
  id, or reading the variable when it is used rather than at package load), and says
  which one in the code comment.
- consistency-manager and index-items build their clients in `init()` and live in
  `package main`. Tests sit in the same package and call `handler`, `streamHandler` and
  `fullResync` directly.
- The emulator's port folder must be created by the emulator itself: mount the parent
  folder `.aws-emulator/`, not `.aws-emulator/<port>/`. Use a project-local folder under
  `packages/functions` and add it to `.gitignore`.
- Use the production Region `eu-central-1`, so ARNs look real.

## Left to the builder

- The helper package (for example `internal/emulatortest`, as in meal-planner): what it
  provisions, and how tests get a client.
- Test isolation: unique owner and library ids per test, or a fresh table per package.
  The tests must not depend on order either way.
- Which edge cases to cover for each repository method, beyond the goals above.
- The port (meal-planner uses 9297. Pick a different default so both projects can run at
  once, and allow overriding it) and the container name (`alexandria-aws-emulator-<port>`).
- A clear message when the `aws-emulator` image is missing, naming the platform `make`
  target that builds it.

## Documentation to update

- `.claude/backend.md`: how integration tests run and what they cover; the domain errors
  and their HTTP statuses.
- `api/openapi.yaml`: the new 404 and 409 responses.
- `.claude/ui-v3.md`: the Share form's new message, and any other screen changed under
  goal 5. `packages/web-client-v3/DESIGN.md` describes the visual system, not screen copy,
  so it changes only if goal 5 needs a visual pattern it does not already define. The
  Share form's message reuses the existing Field error.
- `README.md`: the `make test-integration` target and its prerequisite, the
  `aws-emulator` image.
