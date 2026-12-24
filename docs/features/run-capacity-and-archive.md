# Run capacity and archive

Every admitted agent run is guaranteed room to save its results, evidence, failure or cancellation (#743). Live state
holds at most `maxLiveRuns` runs, each bounded by `maxStoredRunBytes`, so all of them at their largest still fit the
64 MiB run state file. Runs whose work has settled move to an archive beside it, finished WorkGraphs follow their runs,
and finished plans follow their graphs, leaving live state entirely (#744). Archive indexes are append-only logs, so their growth never blocks
startup or admission. Nothing is deleted, every reference to an archived run, graph or plan keeps resolving, and
history that cannot be read is reported, never silently dropped.

## Feature diagram

```mermaid
flowchart LR
  Claim["Worker claim / plan approval"] -->|reconcileAll| Graphs["workGraphStore (graphs lock)"]
  Graphs -->|finished graph ids| Archive["agentRunStore.archiveSettled (runs lock)"]
  Archive -->|"write <id>.json, then append index.jsonl"| Dir["agent-runs.json.archive/"]
  Archive -->|"drop from live, persist"| Live["agent-runs.json (≤ maxLiveRuns)"]
  Enqueue["agentRunStore.enqueue"] -->|"len(live) < maxLiveRuns else 507"| Live
  Readers["get · unitRuns · GET /api/v1/agent-runs/{id}"] --> Live
  Readers -->|fallback| Dir
  Costs["objective costs · system usage"] -->|"graphUsage / index"| Dir
  Graphs -->|"finished, idle 1h, no live runs: archiveFinishedLocked"| GDir["work-graphs.json.archive/ (<id>.json, index.jsonl with findings)"]
  Graphs -->|"finished plan of an archived graph: plans/<objective>-<revision>.json"| GDir
  Graphs -->|"archived plan stubs: append plans/index.jsonl (objective-revision)"| GDir
  Graphs -->|"drop graphs and indexed plan stubs, persist"| GLive["work-graphs.json (unfinished plans + live graphs)"]
  Open["startup: openPlanArchiveLocked"] -->|"merge plans/index.jsonl with live plans by revision"| Plans["store.plans in memory"]
  Start["startup, after live state loads"] -->|"index.json names a missing index.jsonl and a record is neither indexed nor live"| Refuse["fail to open: restore index.jsonl"]
  PlanReaders["GET /api/v1/objectives/{id}/plans · delivery report · delegated-merge planOf"] -->|"planLocked: stub + record"| GDir
  Claims["claim: engineeringContext"] -->|"archivedByRepository: index findings only"| GDir
  Claims -->|"pre-findings entry read once: append findings_indexed entry"| GDir
  Environment["GET /api/v1/products/{id}/environment"] -->|"unreadable graph: history_warning (200)"| Page["Product Workspace history card alert"]
  GraphReaders["GET /api/v1/work-graphs/{id} · /report · delivery · environment · plan binding · obligations"] -->|graphLocked| GLive
  GraphReaders -->|fallback| GDir
  Listings["objective delivery · coverage"] -->|"summaryLocked (index only)"| GDir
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
- Both archive indexes (runs and graphs) are append-only JSON-lines logs (`index.jsonl`): each pass appends its new
  entries in one synced write, and no file size limit applies to them, so a growing archive can never fail startup or
  admission. A later line for the same id wins, which is how a repeated interrupted pass records the same entry again.
  A last line cut off mid-append is truncated at startup (its record was still live, so it is archived again); any
  other line that does not decode fails startup loudly, never skipped. An `index.json` written before the log is still
  read once and never rewritten except to add its `log` marker (see Compatibility). A `ponytail:` marks that the
  whole index is held in memory. A failed write or sync cuts the log back to its size before the append (a failed cut
  is reported with the original error). If that cut failed, the next append removes the partial last line before
  writing, and is refused if it cannot, so a partial line never precedes a later append; a last line that is complete
  JSON and only lacks its newline is kept and given one (#975). Creating `index.jsonl` or an
  archive directory (`plans/` included) syncs its parent directory.
- At startup, after live state loads, each archive (runs, graphs, plans) whose `index.json` names `index.jsonl` while
  that file is absent is refused if any record file in it is neither in `index.json` nor live, for example after a
  restore that left out `*.jsonl`: opening it would drop those records from lookups and cost totals (#977). The index
  is not rebuilt, because the records do not hold everything it did; restore `index.jsonl` from the same backup. An
  archive whose unindexed records are all still live, as after a stop between marking `index.json` and creating the
  log, opens. A restore that leaves out both `index.json` and `index.jsonl` is not detected.
- Work graphs and plans: every message field is bounded once, in `graph.add` (title 200, body 4,000, 8 notes of 500,
  16 recipients, file 500). So a graph that can still change grows by at most `maxGraphGrowthBytes` (4 MiB; 400
  maximal messages measured at about 3.9 MB), and a plan revision fits `maxStoredPlanBytes` (128 KiB). The snapshot
  limit is 64 MiB. Approval and plan proposal are refused, naming the reason, unless the stored bytes plus room for
  every unfinished graph (all but completed and cancelled) and one more still fit. That allows about 15 unfinished
  graphs at once, since finished graphs only take their actual size (about 8 KB each).
- Finished WorkGraphs are archived on every reconcile, after their runs. A graph is archived when it completed or was
  cancelled (a failed graph can still be retried), has been idle for an hour, and has no live run. A run is archived
  only once settled, which includes its merge being recorded as the item's delivery, so a graph's delivery is recorded
  (or it had none) before it leaves live state. Each graph is written to `work-graphs.json.archive/<id>.json` and the
  index (objective, repository, status, plan revision, creation time, pull requests) before it is removed from live
  state; if interrupted, the live copy wins and the next pass archives it again. Costs and usage are not repeated in
  the graph index: rollups already read them from the run archive index, so they do not change.
- Archived graphs remain readable through every reference: the delivery report, `GET /api/v1/work-graphs/{id}` (which
  marks them `archived`), an approved plan's graph, delegated-merge plan binding, regression obligations, product
  knowledge sources and the product environment (which reads only that objective's archived graphs). Objective
  delivery and coverage listings use the index alone. Earlier findings in a producer's context read no archived
  record: each graph's index entry records its 50 newest findings (file, title, whether a handoff followed) at archive
  time, and a claim looks up only its repository's entries through an in-memory per-repository list; the context
  still shows at most 10. An entry indexed before findings were recorded is read from its record (at most 50 per
  claim) and then appended to the index again with its findings (`findings_indexed`), so it is read only once. The
  readable findings always stay; the context says separately when some archived work could not be read and when some
  was not read because it is over the per-claim bound. The product environment answers 200 with the readable history and a
  `history_warning` when an archived graph cannot be read; the Product Workspace shows it as an alert on the WorkGraph
  History card. `GET /api/v1/work-graphs` lists live graphs only. A
  change to an archived graph is refused with 409; an unreadable archived record is a 500, never a missing graph.
- Paths that only touch graphs with live runs or unfinished graphs keep reading live state: reconcile, dependency
  holds, admission room, system status, open decisions, executing-plan checks, run context, pull request bodies,
  publication binding and result acceptance (which also runs under the run lock, where taking the graph lock would
  invert the lock order).
- Finished plans follow their graphs. A plan is archived when it is no longer planning or proposed, its graph (if it
  has one) is archived, and it is not the latest plan of an objective that is still open (not completed or cancelled).
  Its full record is written to `work-graphs.json.archive/plans/<objective>-<revision>.json`, then its stub (every
  field except the proposal, frozen product and requirement context, workflow guidance, profile snapshots and
  problems, marked `archived`) is appended to `plans/index.jsonl` under `<objective>-<revision>`, and only then is
  live state saved without it. Live `work-graphs.json` therefore keeps only the plans unfinished work needs: the
  latest plan of each open objective, plans being planned or awaiting approval, and plans of live graphs. A plan that
  never had a graph (for example an invalid revision before the latest) is archived the same way.
- At startup the plan index and live state are merged back by revision, so lookups by revision, graph, approval, hash
  and delegation count, the approvals history on the product environment and objective delivery work unchanged; the
  plan list, the delivery report and delegated-merge `planOf` restore the content from the record. A missing or
  unreadable plan record is a 500 from the plan list and refuses the merge binding, never a missing plan. A gap in an
  objective's revisions (a lost index entry) fails startup loudly instead of renumbering plans. If
  `plans/index.jsonl` is lost, startup is refused and recovery is manual: the full records remain in `plans/<objective>-<revision>.json`,
  and an operator can rebuild the index from them (or put those plans back into live state) before restarting.
- A plan in both live state and the index wins from live state: it was being archived when the process stopped, or
  its stub changed after it was indexed (for example superseded by a later approval). It stays live until the next
  archive pass indexes it again, so a failed or interrupted write never loses a change. A failed index write leaves
  every plan live and unchanged. Stubs an earlier version kept in live state are indexed by the first archive pass.
- Live plan count is bounded by unfinished work, so the earlier 20,000-stub `storage_warning` on system status is
  removed. A `ponytail:` names the remaining ceiling: every stub (about 600 bytes) is held in memory, like the other
  archive indexes.

## Compatibility

- Forward migration needs no step: an existing run `index.json` is read, and the first archive pass writes new
  entries to `index.jsonl` (a later line, and the log over `index.json`, wins for the same id). Plans and graphs
  are archived by the first reconcile after the hour of idleness, and plan stubs already in live state move into
  `plans/index.jsonl` on the first archive pass.
- Mixed versions are not supported: one control plane owns the data directory (it is locked), so old and new binaries
  never run against it at once.
- Rollback is loud, never silently wrong. Before the log is first created, `index.json` gains `"log": "index.jsonl"`;
  once any graph is archived, `work-graphs.json` carries `archived_graphs`; once any plan is archived it carries
  `archived_plans` (a binary that expects every revision in live state would otherwise misnumber plans); and an
  archived plan stub carries `archived`. A binary from before #744 decodes these files refusing unknown fields, so it
  fails to start naming the field instead of running without the archived runs, graphs and plans. To roll back, stop
  the control plane and restore the data directory backup taken before upgrading; work done since the upgrade is lost.
  There is no automatic downgrade, because an older binary cannot read records that left live state.

## Verification

- `go test ./cmd/zenchron -run 'TestFinishedPlansAreArchivedAndStayResolvable|TestArchiveIndexesNeverBlockStartup|TestEarlierFindingsReadArchivedGraphsOfTheRepository' -count=1`:
  the open objective's latest plan stays live; once the objective is closed its plan is reduced to a stub of at most
  1 KiB; the plan list, report, `planOf` and environment resolve it, also after a restart; a missing plan record is a
  500 and refuses the binding; an unreadable archived graph is a `history_warning` on a 200 environment; run and graph
  indexes larger than the 16 MiB state limit open, with a legacy `index.json`; an interrupted append is cut off and
  later appends read back; a corrupt line fails startup; archived findings come from the index without reading the
  record, and an unreadable pre-index record is named in the context.
- `go test ./cmd/zenchron -run 'TestArchiveIndexAppendSurvivesAFailedWrite|TestArchiveIndexLogWinsOverLegacyIndex|TestPlanWithoutAGraphIsArchived|TestEarlierFindingsReindexLegacyArchivedGraphs' -count=1`:
  a half-written failed append is cut back and the next append opens (the test fails without the cut); when the cut also fails, a
  retry in the same process removes the partial line first, and a complete line without its newline is kept; a marked
  `index.json` still loads here and is refused by a decoder without the marker; an id in both indexes resolves to
  the log's entry, for runs and graphs; a plan without a graph is archived and restored; a pre-findings entry is re-indexed once and then needs no record; unreadable and over-the-bound
  archived graphs get distinct warnings.
- `go test ./cmd/zenchron -run 'TestArchivedPlansLeaveLiveState|TestPlanArchiveRecoversFromInterruptionsAndMigratesStubs' -count=1`:
  archived plans leave live state and resolve by revision after a restart; a second pass appends nothing; a stub
  changed after indexing stays live, survives a restart, and is indexed again; a lost index entry fails startup; a
  failed index write leaves live state unchanged; a crash between the index append and the live save recovers from
  the live copy; stubs kept live by an earlier version resolve and then move out. The first test above also checks
  every reader (plan list, report, `planOf`, environment) on the restarted store with no plan in live state.
- `go test ./cmd/zenchron -run 'TestArchiveWithoutItsIndexLogRefusesToOpen' -count=1`: run, graph and plan archives
  that lost `index.jsonl` refuse to open; a run archive whose only record is still live opens.
- `cd dashboard && npm run test:e2e -- e2e/workspace.spec.ts --grep 'history with a warning'`: the WorkGraph History
  card shows the readable history with the warning as an alert.

- `go test ./cmd/zenchron -run 'TestMaximalRunFitsItsStorageBound|TestSettledRunsAreArchivedAndStayResolvable|TestSettledPredicateAndUnreadableArchive|TestArchivedRunsStillCountAgainstTheMonthlyBudget' -count=1`:
  - an undelivered merge, an open pull request, a running run and a run of an unfinished graph stay live;
  - a missing archive file is an error, not a missing run;
  - archived runs still count against a delegation's monthly budget;
  - the maximal run is valid and within its bound;
  - 128 maximal runs persist and reload under the file limit, and the next admission is refused;
  - archiving keeps references, usage and graph history across a restart;
  - changing an archived run is refused;
  - an interrupted pass is recovered without loss or duplication.
- `go test ./cmd/zenchron -run 'TestFinishedWorkGraphsAreArchivedAndStayResolvable' -count=1`: a recently changed graph
  stays live; an idle cancelled graph is archived after its runs and live state shrinks; it leaves the live list; its
  report is byte-identical; delivery costs and graph references are unchanged; its plan binding and
  `GET /api/v1/work-graphs/{id}` resolve it as archived; changing it is refused; after a restart it still resolves,
  an interrupted pass is recovered without a duplicate, a second pass archives nothing, and a missing record is a 500.
