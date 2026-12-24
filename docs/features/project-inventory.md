# Project inventory

The Projects page turns the local worker's Git checkout heartbeat into a searchable repository inventory. It follows the
repository list and detail pattern in the supplied Product Workspace mockup, is reached from Product Workspace, and uses
the installed AG Grid Community package.

## Feature diagram

```mermaid
flowchart LR
    Workspace[Product Workspace] -->|Open repository inventory| Inventory[Projects page]
    Worker[Local Go worker] -->|Checkout name, branch, opaque ID + sanitized origin locator| Registry[(Control-plane registry)]
    Registry -->|GET /api/v1/projects| API[Projects API]
    API -->|5 second refresh| Query[TanStack Query]
    Query --> Validate[Zod project schema]
    Validate --> Grid[AG Grid repository inventory]
    Search[Repository or worker search] -->|Filter visible rows| Grid
    PageSize[Page size: 8, 20, 50, or 100] --> Grid
    Grid -->|Select row or press Enter / Space| Detail[Worker and checkout details]
    Grid -->|Selected row filtered out| Detail
    Inventory -->|GET /api/v1/agent-runs, 3 second refresh| Runs[Zod agent run schema]
    Runs -->|runs of the selected checkout| Branches[Agent run branches list]
```

## Behavior

- The page lists checkouts and current branch names discovered by connected local workers and refreshes through the existing five-second projects query.
- The grid starts at eight rows per page and allows 20, 50, or 100 rows per page when inventory size requires it.
- Search matches repository and worker names; the detail panel follows the first visible match when its current
  selection is filtered out. A search with no matches explains that state in both the grid and detail panel.
- Selecting a visible row shows its worker heartbeat and opaque identities.
- A focused inventory row opens its checkout details with Enter or Space, as well as a pointer click.
- Each heartbeat rescans the checkouts without a cache. The branch comes from bounded `.git/HEAD` metadata. Git runs once per checkout to read `origin`, once more per served checkout to read its head and origin's fetched commit, and a further time or two only when those differ or origin has no such branch. At most eight checkouts are queried at once.
- The worker sends checkout names, branch names, opaque IDs, and the `origin` host/repository path with URL credentials and query strings removed. Local filesystem paths remain on the worker machine and are not returned by the API.
- The detail panel lists the selected checkout's agent runs as "Agent run branches": the newest four, each with its
  `zenchron/agent-run/<run id>` branch, agent name, base branch, error if any, and status. Each of these is the
  isolated worktree branch of one run; the page has no control that creates a worktree. Without runs it says "No
  agent runs for this project yet."; a failed load says "Could not load agent runs."
- Loading, successful empty inventory, no-search-match, and API-error states are distinct and explicit in the grid and
  detail panel. The inventory stays local-checkout focused; live GitHub issues and pull requests appear in Reviews
  for supported `github.com` remotes.

## Verification

`go test ./cmd/zenchron -run 'TestWorkerHeartbeat|TestValidGitRemote'` verifies API validation and listing. `go test ./cmd/zenchron-worker -run 'TestRepositoryLocator|TestGitRemoteScrubsCredentials'` verifies URL forms and credential/path scrubbing. `cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects page shows'` verifies the locator reaches the live dashboard without credentials; `--grep 'agent run branches'` verifies the run branch list at 1672×941 and 390×844.
`cd dashboard && npm run test:e2e -- e2e/keyboard-selection.spec.ts` verifies Enter and Space selection in the Projects grid.
`cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects search keeps checkout details aligned'` verifies filtered selection and empty search feedback.
`cd dashboard && npm run test:e2e -- e2e/home.spec.ts --grep 'Projects loading and failure states'` verifies pending and failed inventory requests with controlled responses.
`cd dashboard && npm run test:e2e -- e2e/keyboard-selection.spec.ts e2e/home.spec.ts --grep 'Projects pagination keeps selection aligned across pages|Projects Mock remains empty without Live inventory requests'` verifies the visible page-size value in Mock and Live, changing page size while retaining row selection, and Mock's lack of inventory requests.
