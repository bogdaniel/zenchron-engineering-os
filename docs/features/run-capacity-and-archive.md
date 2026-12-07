# Run capacity and archive

Every admitted agent run is guaranteed room to save its results, evidence, failure or cancellation (#743). Live state
holds at most `maxLiveRuns` runs, each bounded by `maxStoredRunBytes`, so all of them at their largest still fit the
64 MiB run state file. Runs whose work has settled move to an archive beside it (#744). Nothing is deleted, and every
reference to an archived run keeps resolving.

## Feature diagram

```mermaid
flowchart LR
  Claim["Worker claim / plan approval"] -->|reconcileAll| Graphs["workGraphStore (graphs lock)"]
  Graphs -->|finished graph ids| Archive["agentRunStore.archiveSettled (runs lock)"]
  Archive -->|"write <id>.json, then index.json"| Dir["agent-runs.json.archive/"]
  Archive -->|"drop from live, persist"| Live["agent-runs.json (≤ maxLiveRuns)"]
  Enqueue["agentRunStore.enqueue"] -->|"len(live) < maxLiveRuns else 507"| Live
  Readers["get · unitRuns · GET /api/v1/agent-runs/{id}"] --> Live
  Readers -->|fallback| Dir
  Costs["objective costs · system usage"] -->|"graphUsage / index"| Dir
```

## Behavior

- `maxStoredRunBytes` (512 KiB) bounds one run with every field at its validated maximum. That includes 20 evidence
  records citing 200 obligations each, 50 checks, 20 reviews, the review comments, the attempt log and a merge audit,
  measured at about 451 KB. `maxLiveRuns` = 64 MiB / 512 KiB − 1 = 127.
- Admission refuses a new run with 507 when `maxLiveRuns` runs are live, explaining that room returns as finished work
  is archived. A run already admitted is never refused room.
- Every reconcile archives settled runs, oldest first. A run is settled when all of these hold:
  - it is neither running nor publishing;
  - it has no unmerged pull request it opened, so webhooks for that pull request always find a live run;
  - for a merged graph run, the delivery is recorded on its work item;
  - its work graph is completed or cancelled; a failed graph can still be retried, so its runs stay;
  - it has been idle for an hour, so every scan of recent live runs has seen it.
  Runs outside any graph (planner, source check, discovery, issue batch) follow the same rules without the graph
  condition.
- Archiving writes each run to `agent-runs.json.archive/<id>.json` and the index (graph, creation time, usage) before
  removing the run from live state. If it is interrupted, a run is live, archived, or both; the live copy wins and
  the next pass archives it again.
- Archived runs remain readable through every reference:
  - `get`, for merge audits, delivery reconciliation and regression obligation sources;
  - a graph's `unitRuns`, for delivery reports and graph history;
  - `GET /api/v1/agent-runs/{id}`, which marks them `archived`.
  Costs, usage and a delegation's monthly run budget are counted from the index, so totals do not change and listings read no archived records.
- An archived run refuses changes with 409: it is settled. An archived record that cannot be read is logged and
  reported as an error (500 from the endpoint), never as a missing run.
- Cancelled graphs whose runs are all archived are no longer re-projected on each reconcile.
- The index is rewritten whole on each pass (about 150 bytes per run); a `ponytail:` marks its ceiling of roughly
  100,000 archived runs.
- Work graphs and plans: every message field is bounded once, in `graph.add` (title 200, body 4,000, 8 notes of 500,
  16 recipients, file 500). So a graph that can still change grows by at most `maxGraphGrowthBytes` (4 MiB; 400
  maximal messages measured at about 3.9 MB), and a plan revision fits `maxStoredPlanBytes` (128 KiB). The snapshot
  limit is 64 MiB. Approval and plan proposal are refused, naming the reason, unless the stored bytes plus room for
  every unfinished graph (all but completed and cancelled) and one more still fit. That allows about 15 unfinished
  graphs at once, since finished graphs only take their actual size (about 8 KB each).
- Outstanding: finished work graphs and plans are not archived. About 26 direct lookups across 11 files read graphs
  from live state and would each need an archive fallback first. At about 8 KB per finished graph, live state reaches
  its limit only after several thousand graphs.

## Verification

- `go test ./cmd/zenchron -run 'TestMaximalRunFitsItsStorageBound|TestSettledRunsAreArchivedAndStayResolvable|TestSettledPredicateAndUnreadableArchive|TestArchivedRunsStillCountAgainstTheMonthlyBudget' -count=1`:
  - an undelivered merge, an open pull request, a running run and a run of an unfinished graph stay live;
  - a missing archive file is an error, not a missing run;
  - archived runs still count against a delegation's monthly budget;
  - the maximal run is valid and within its bound;
  - 128 maximal runs persist and reload under the file limit, and the next admission is refused;
  - archiving keeps references, usage and graph history across a restart;
  - changing an archived run is refused;
  - an interrupted pass is recovered without loss or duplication.
