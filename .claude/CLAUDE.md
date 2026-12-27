# Project Alexandria

This application allows users to manage their libraries and their books.
Users can (not exhaustive list):

- Manage their libraries:
  - CRUD operations
  - Share their libraries and the according content with other users (in read only mode)
- Managed books in these libraries
  - CRUD operations
  - Group books together in the same collections
  - Manage book lending and their retuns

## Where the documentation lives

These paths are deliberately NOT `@`-imported: an import loads the whole file into every session,
and together they weigh ~260 KB. Read the one the task touches, and only the section you need.

| Topic | File |
|---|---|
| Product truth (users, purpose, constraints, API limits) | `PRODUCT.md` |
| Web client v3 (in production) — UX, IA, routes, screens | `.claude/ui-v3.md` |
| Web client v3 — visual system ("The Noir Imprint") | `packages/web-client-v3/DESIGN.md` |
| Backend (Go Lambdas, DynamoDB model) | `.claude/backend.md` |
| API contract — grep it for the endpoint you need, never read it whole | `packages/functions/api/openapi.yaml` |
| Authentication (Cognito, Google OAuth, linking, approval) | `.claude/authn-scheme.md` |
| Search | `.claude/search.md` |
| Admin CLI | `.claude/cli.md` |
| Architecture diagram | `docs/architecture/architecture.reladraw` (`architecture.png` beside it is its export for the README: export again after a change) |

Front-end work on v3 also picks up `packages/web-client-v3/CLAUDE.md`, which maps those two
documents section by section.

## Design

- The UI is a React based application.
  - **v3 — in production** (source: `packages/web-client-v3`).
    Every `frontend-*` Make target builds, serves and deploys v3.
- The backend is AWS Lambda written in Golang.
- Everything is deployed on AWS.
- The project is a monorepo. Each JS package installs independently via `yarn --cwd <package>` (no yarn workspaces; one `yarn.lock` per package).
- In addition, there is an administrative CLI tool (source: `packages/cli`).

## Instructions

- Update `.claude/backend.md` or `.claude/ui-v3.md` according to the tasks
- Front-end work on v3 must also keep `packages/web-client-v3/DESIGN.md` true to what shipped
- Never turn a path in these documents back into an `@` import unless the file is small and
  every task needs it

## Plan

- Track v3 progress in `.claude/ui-v3.md`, in a dedicated section
