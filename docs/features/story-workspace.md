# Story workspace

A Story is a product-scoped discovery record (#621): the client's own words, follow-up questions and answers,
decisions, assumptions and attachment references, kept exactly as recorded. Entries are append-only, so later AI
interpretation (#622) can cite them but never replace them. Stories live in the Product Workspace **Stories** tab in
Live; Mock has no Stories tab and does not fabricate discovery records.

## Feature diagram

```mermaid
flowchart LR
  Owner[Product owner] --> Tab["Stories tab · WorkspaceStories.tsx<br/>Live only"]
  Tab -->|"GET /api/v1/products/{id}/stories?q= · story_search.go"| API[Go control plane · stories.go]
  Tab -->|"PATCH /api/v1/stories/{id} · title, expected_revision · story_rename.go"| API
  Tab -->|"POST /api/v1/products/{id}/stories"| API
  Tab -->|"POST /api/v1/stories/{id}/entries"| API
  API -->|"product.visible(access); archived → 409"| Products[(products.json)]
  API -->|"append, then atomic snapshot write"| Stories[(stories.json)]
  Tab -->|"POST /api/v1/stories/{id}/discovery · agent_id, project_id, as_delegate?"| API
  API -->|"as_delegate: active product delivery delegation, else 403"| Products
  API -->|"enqueue read-only agent run"| Runs[(agent-runs.json)]
  Worker[Local worker + Codex/Claude CLI] -->|"POST /api/v1/workers/{id}/claim · prompt + story context (requirements in force, pending marked not in force) + discovery contract"| API
  Worker -->|"typed zenchron-result: discovery"| Runs
  API -->|"on next read: validate sources, admit once"| Stories
  API -->|"decision_request instead: pass waiting_for_decision, run already ended"| Stories
  Person[Local or signed-in person] -->|"POST /api/v1/stories/{id}/discoveries/{run}/decision · option"| API
  API -->|"decision entry + new pass with question and answer · enqueue"| Runs
  Tab -->|"POST/PATCH /api/v1/stories/{id}/requirements[/{rid}] · expected_revision"| API
  Tab -->|"POST/PATCH /api/v1/stories/{id}/proposals[/{pid}] · split, merge, reject; POST as_delegate?"| API
  Tab -->|"PATCH /api/v1/stories/{id}/requirements/{rid} · statement, acceptance_criteria, status proposed · ReviseRequirement"| API
  Tab -->|"POST /api/v1/stories/{id}/proposals/{pid}/approve · objective_id? · ProposalApproval.tsx"| API
  Tab -->|"GET /api/v1/objectives · same-product, same-kind targets with requirement_refs"| API
  API -->|"objectiveStore.insert · requirement_refs pinned"| Objectives[(objectives.json)]
  Tab -.->|"GET /api/v1/stories/{id}/requirements/{rid}/impact · read-only"| API
  API -->|"delivering items: own refs, else (completed) refs of the plan of the latest completed graph, else nearest ancestor's · story_requirement_impact.go"| Objectives
  API -->|"plans (requirement_refs frozen), graphs, integrate candidate"| Graphs[(work-graphs.json)]
  API -->|"evidence on the integrate run"| Runs
  API -->|"obligations by origin graph"| Obligations[(regression-obligations.json)]
  Publisher[Person, local operator or delivery delegate] -->|"POST /api/v1/agent-runs/{id}/publish · POST /api/v1/projects/{id}/pull-requests/{n}/merge"| Gate{plan frozen at revision in force?}
  Gate -->|"no: 409 requirement … changed after this candidate's plan was approved"| Publisher
  Gate -->|"re-checked with no lock held as the last step before the GitHub pull request or merge call"| GitHub[GitHub API]
```

## Behavior

- A story belongs to one product. Listing, reading and appending require the product to be visible to the caller under
  the existing product grant; otherwise the API answers 404, exactly as for a missing story.
- Archived products keep their stories readable and reject new stories and entries with 409.
- Entry kinds: `conversation`, `note`, `question`, `answer`, `decision`, `assumption`, `attachment_ref`. An
  answer must set `replies_to` to a question in the same story; no other kind may set it.
- Entries are never edited or deleted. Each records its author (the signed-in login, or `local`) and time.
- **Search** (`GET /api/v1/products/{id}/stories?q=`) keeps stories whose title or any entry text contains the
  trimmed query, case-insensitively. The query is at most 200 bytes (longer answers 400), and the product's usual
  visibility applies (404 for a product the caller cannot see). The Stories list has a **Search stories** box: Live
  asks the control plane; Mock filters its sample locally and sends no request.
- **Title edit** (`PATCH /api/v1/stories/{id}` with `title`, `expected_revision`): each story carries a `revision`,
  starting at 1 (stories saved before revisions existed load as revision 1). A stale revision answers 409, a title that
  fails the create rule answers 400, and an archived product answers 409. Only the title and revision change; entries
  are untouched.
- **Delegated actors.** `POST /api/v1/stories/{id}/discovery` and `POST /api/v1/stories/{id}/proposals` accept an
  optional `as_delegate` (body or query). It requires an active (unpaused, unexpired) delivery delegation of the
  story's product to that delegate, else 403, and records `requested_by` / `proposed_by` as `delegate:<name>`;
  the UI shows it as "<name> (agent, delegated)". Without it the signed-in person (or `local`) is recorded as before.
  Proposal edits (`PATCH`) refuse `as_delegate` with 400; approvals, requirement confirmation and discovery
  decisions stay person-only.
- Limits: title 1–200 bytes, entry text 1–20,000 bytes, 1,000 entries per story.
- Client documents (PDF, PNG, JPEG, plain text, Markdown, CSV; up to 5 MiB) are uploaded as `attachment` entries
  (`POST /api/v1/stories/{id}/attachments`, raw body, `X-Zenchron-File-Name`). Bytes are stored under the control-plane
  data directory at a path built from IDs, written through a temporary file and rename, with their SHA-256 recorded.
  Downloads (`GET /api/v1/stories/{id}/attachments/{entry}`) need the same product access, are served as attachments
  with `nosniff`, and are refused if the stored bytes no longer match the digest. `attachment_ref` remains for
  references to documents held elsewhere.
- The tab shows loading, load-failure with Retry, empty-workspace and empty-story states, and the server's message
  when a save is refused.

### Retention

- Stories, their entries and their uploaded attachments are never deleted while their product exists: no endpoint
  removes a story, an entry or an attachment file. The only file removal is the rollback of an upload whose entry
  could not be saved, so no recorded attachment is lost.
- Archiving a product unlinks it from the catalog but keeps its stories, entries and attachments, read-only: reads
  succeed and new stories or entries answer 409
  (`go test ./cmd/zenchron -run TestArchivedProductKeepsStoriesReadableButRefusesWrites`).

### Change requests (#630)

- A **change request** entry names 1 to 50 requirements of the story it asks to change. It is append-only like every
  entry, and a person decides it once, with a **decision** entry replying to it and an outcome of `approved` or
  `rejected`. A second decision answers 409. Deciding uses the dashboard's person access (`localOrAuthorizedClient`): workers
  calling with worker credentials are refused, but a local process using the operator's loopback access counts as the
  operator.
- Requirements coverage lists each requirement's change requests with their status, and marks a requirement
  "change requested" while one is open.
- Deciding changes no requirement. An approved change is applied by revising the requirement, which flags only the
  work approved against the older revision as impacted. Unaffected work and earlier evidence are untouched.
- Coverage is read again after any story change.
- Covered by `go test ./cmd/zenchron -run TestChangeRequestIsRecordedDecidedOnceAndShownOnCoverage` and
  `npx playwright test e2e/requirement-coverage.spec.ts --grep "change request"`.

### Requirements and AI discovery (#622)

- A requirement has a stable ID, kind (`functional`, `non_functional`), 1–10 sources (story entry IDs other than
  questions), acceptance criteria, and an append-only revision history. Status is `proposed`, `conflicting`,
  `confirmed` or `rejected`.
- **Run AI discovery** queues an ordinary agent run on an online checkout of one of the product's repositories with an
  active, read-only Codex or Claude Code profile (no `code.write`). One pass runs per story at a time. When the worker
  claims the run, its prompt gets the story entries, marked as client-supplied data rather than instructions, and the
  typed `discovery` result contract (at most 30 requirements and 10 questions). No commit is needed. The contract asks
  for business context as well as features: what the product is, sells or contains, and whom it serves becomes a
  sourced `non_functional` requirement. Once a person confirms it, plans and final reviews carry it like any confirmed
  requirement (#700; `TestDiscoveryContractCapturesBusinessContext`).
- Uploaded plain-text, Markdown and CSV documents are ingested: their text (at most 20 KB each, only while the stored
  bytes match the recorded digest) is added to the discovery context after the attachment entry, marked as
  client-supplied data rather than instructions, and requirements may cite the attachment entry. PDFs and images are
  stored and downloadable but not ingested.
- The result is admitted once, the next time the story is read, after the run ends. Proposals citing unknown entries or
  questions are dropped and listed under the pass. Kept proposals are `proposed` (`conflicting` when the agent flags a
  contradiction) and are attributed to the agent. Agent questions become question entries authored `AI (<agent>)`.
  Original entries are never changed.
- A follow-up pass revises only the requirements it names: a proposal with `revises: <requirement id>` appends one
  `proposed` (or `conflicting`) revision to that requirement, keeping earlier revisions, including a confirmed one,
  unchanged until a person confirms the new wording. Proposals without `revises` become new records, and a restated
  requirement is dropped as a repeat. A revision of an unknown requirement, or of one changed since the pass read it,
  is dropped and listed as a problem.
- A confirmed requirement stays in force at its latest confirmed revision while a later revision is pending (an agent's
  `proposed` or `conflicting` wording, or a person's edit of that wording). Coverage, proposal admission, the
  revision a proposal pins, staleness checks and change impact all use this effective revision, so a pending revision
  neither drops the requirement from coverage nor makes pinned proposals stale. A person confirming the pending
  revision makes it the effective revision, which is a real change and flags work approved at the older one. A person
  rejecting it appends the rejection to the history and leaves the earlier confirmed revision in force. A person
  rejecting or reopening the confirmed revision itself takes effect at once. The story API returns each requirement's
  `effective_revision` (0 when no confirmed revision is in force); the dashboard's proposal form lists requirements by
  that revision and its wording, while the requirement list still shows the pending revision as pending.
- **Confirmed intent stays visible (#631).** Wherever a requirement has a pending revision, the revision in force is
  shown beside it, never replaced by it: the Stories requirement card shows an **In force** block (revision, wording,
  criteria, who confirmed it and when) next to a **Proposed/Conflicting, not in force** block (revision, wording,
  criteria, who proposed it and when), and the history quotes each revision's wording and marks the one in force.
  Proposal requirement lists, entry "affects" lines and the change-request picker use the wording in force and mark a
  pending revision as not in force. A rejected rewording never displaces the confirmed wording on the card. The card's
  header badge shows the status of the revision in force; a pending revision's status appears only in its own block.
- Agent context uses the same rule. A discovery pass is given each requirement at its revision in force (at the
  revision count the pass pinned), followed by any pending revision marked "NOT in force". A plan's requirement
  context keeps the approved specification and adds a "Requirement changes since approval" section naming a newer
  confirmed revision now in force, a pending revision that must not be planned, or approved wording that is no longer
  agreed because a person rejected or reopened it after approval (it must not be planned).
- A discovery run may instead end with `{"decision_request":{"question":"…","options":[…]}}` (2–4 options) when only
  a person can settle a choice (#625). The pass is recorded durably as `waiting_for_decision` with the question and
  options; the run itself has ended, so no worker is held, and no new pass starts on the story while one waits. A
  person answers with `POST /api/v1/stories/{id}/discoveries/{run}/decision` (`resolution`, one of the options; any
  other answer is 400), shown in the dashboard as option buttons under the pass. A request with an empty question or
  one over 1000 bytes, or without 2–4 distinct non-empty options of at most 200 bytes, fails the pass instead. Like
  work-graph decisions it is refused (403) for `as_delegate` callers and
  unauthenticated remote clients. The answer is appended as a `decision` entry, the pass becomes `decided`, and a new
  pass with the same agent, checkout and workflow starts with the question and answer in its context. Replaying the
  identical answer returns 200 without a second pass; a different answer after the decision is 409, and an unknown
  run or a pass that never asked is 404. The resumed prompt labels the question and options as written by the earlier
  agent run and only the answer as person-supplied. Rollback: binaries before this change refuse to load a stories
  file containing `waiting_for_decision` or `decided` passes. Covered by
  `go test ./cmd/zenchron -run 'TestDiscoveryDecision'` and
  `npx playwright test e2e/workspace-stories.spec.ts --grep "decision"`.
- Only a person confirms or rejects. Each decision or edit appends a revision. A stale `expected_revision` is rejected
  with 409. A person may also record a sourced requirement directly.
- **Person revisions (#790).** **Revise** on a requirement card opens its wording and acceptance criteria (one per
  line); saving sends `PATCH …/requirements/{rid}` with `statement`, `acceptance_criteria`, `status: proposed` and
  `expected_revision`. A person's unconfirmed revision that changes the wording or criteria of the confirmed
  revision waits beside it, exactly like an agent's: the card shows **In force** next to **Proposed, not in force**
  and offers Confirm or Reject. Reopening (status `proposed` with unchanged wording) still takes effect at once, and a
  wording edit without a status stays confirmed as before. Mixed-version note: a binary before this change reads a
  stored person rewording as a reopening, taking the requirement out of force until it is confirmed.
- Each requirement card shows its short ID (first 8 hex characters; the full ID is in the element's title).
- The tab polls every 3 seconds while a pass is running.

### Objective proposals (#623)

- A proposal suggests one Objective or Task that delivers 1–50 **confirmed** requirements of the story. Discovery
  agents may add `"objectives"` suggestions to the same pass; their context lists requirement IDs with status and
  the product's existing Objectives and Tasks so they reuse instead of duplicating. Suggestions citing anything other
  than confirmed requirements are dropped and reported.
- People propose, edit, reject, **split** (a new proposal with some requirements, then an edit removing them from the
  original) and **merge** (the target takes over every requirement of the merged proposal) on the revision they
  read; stale revisions return 409. Only `proposed` proposals change.
- **Approve** creates the Objective or Task in the story's product through the same validated insert as
  `POST /api/v1/objectives`, with `requirement_refs` pinning each story, requirement and revision delivered. The new
  work item reuses the proposal ID, so a retried approval after a failed story write cannot create a duplicate.
  Approval dispatches nothing: execution still needs an approved plan.
- Approval (new item or into an existing one) is refused with 409 naming the requirement while any requirement it
  delivers has a proposed or conflicting revision pending beside the confirmed one; a person confirms or rejects that
  wording first (#631 owner review). The card disables Approve and Approve into it and says which requirement waits.
- **Approve into an existing work item** (`objective_id`) adds the proposal's pinned requirement revisions to a work
  item of the same product and kind instead of creating one, so several Stories feed one Objective. The item records a
  contribution receipt (story, proposal, revision, approver).
- New or re-pinned requirements are a scope change, as an edit is: acceptance and the delivery record are cleared,
  `scope_revision` advances and ancestors lose their acceptance. Unlike an edit, a completed item also reopens, because
  the added requirements are undelivered scope.
- A requirement already pinned at the same revision is kept once. A newer revision re-pins it.
- If the story write fails after the item was written, the next read or write of the story finishes the approval from
  the receipt, so the proposal cannot then be rejected or approved again as a new item.
- A cancelled item, another product's item, a different kind, or a parent or ordering given together with
  `objective_id` is refused. The card lists only same-kind items, and if they cannot load it says so with a Retry.
- The Objectives detail Structure card shows how many story requirements the item delivers.
- **Decision record (#788).** Each proposal card shows its short ID, who proposed it, `created_at` (recorded from this
  change; absent on older proposals), `updated_at` and revision. Approved, rejected and merged (superseded) proposals
  stay listed with "<Outcome> by <person> · <time>" (the decision time is the proposal's `updated_at`, since a decided
  proposal no longer changes) and, for a merge, the proposal it was merged into. Rejected and merged cards are dashed
  and muted.
- **Approval choice (#789).** A proposed card asks "Approve … as" **Create new item** or **Add to existing
  Objective/Task** (disabled when the product has no item of that kind). Neither is preselected: the button reads
  "Choose a target to approve" and stays disabled until the person picks one, then states the effect ("Create new
  Objective" or "Add to <title>"), so one click cannot create a new item by accident. The existing items are listed as
  "title · short ID". The card lists each delivered requirement with what approval does to its link: "links revision
  N", "revision M → N" when the chosen item holds an older revision, or "already at revision N, unchanged". Approval
  stays person-only (no `as_delegate`). A refused approval shows the server's message, for example the 409
  "the proposal is no longer the proposed revision you reviewed; reload and retry".

### Coverage and change impact (#630)

- **Requirements coverage** at the top of the Stories tab (`GET /api/v1/products/{id}/coverage`) lists every
  confirmed requirement with the work items whose `requirement_refs` cite it. Each requirement shows **not covered**,
  **in delivery**, or **delivered** (every delivering item accepted by a person).
- When a confirmed requirement is revised after approval, items approved at an older revision are listed as
  **changed since approval** with the revision they were approved at. Nothing is invalidated automatically. Unrelated
  requirements and their work are unaffected.
- **Inherited requirements (#632).** A work item without `requirement_refs` of its own (a Task created by decomposition
  or by hand under an Objective) delivers its nearest ancestor's refs. Staleness (acceptance refuses a stale item),
  requirements assurance on delegated merge, the plan's requirement context and the specification and acceptance-check
  prompts all use these delivered refs. Coverage still lists only items that cite the requirement directly; their
  descendants are covered through them, and acceptance of a parent already waits for its open children.
- **Completed inherited work keeps its delivered revision (#793).** A completed item without refs of its own is
  judged by the `requirement_refs` of the plan of its latest completed WorkGraph for its current scope (plans before
  its last scope change are skipped), not by what its ancestor holds now; acceptance, the specification and the
  acceptance-check prompts use the same pinned refs.
  When the parent adopts a newer revision, the completed Task stays stale in the impact report (approved revision is
  the delivered one) and acceptance refuses it, until a new plan frozen at the revision in force completes. Items
  completed before this change are derived from their stored plans the same way; one whose latest completed plan
  predates frozen revisions keeps the ancestor's refs. Open items still follow their ancestor, as above.
- A plan freezes the delivered refs it was proposed against as `requirement_refs`. A candidate is **stale** when one of
  them is no longer the revision in force. A plan proposed before this field is judged by its item's delivered refs and
  is also stale when one of them was confirmed after the plan was created, so approving the change into the item does
  not make its old candidate current. Every
  publication (`POST /api/v1/agent-runs/{id}/publish`, by a person, the local operator or with `as_delegate`) and
  every merge of a pull request Zenchron published (`POST /api/v1/projects/{id}/pull-requests/{n}/merge`, approved
  or delegated) answer 409
  `requirement <id> changed after this candidate's plan was approved; re-plan against the revision in force`. A
  pending (unconfirmed) revision changes nothing. After the owner approves the change into the work item (a proposal
  approved with `objective_id`), the old candidate stays stale and a new plan against the new revision may be
  published and merged, still subject to the existing regression obligations. Staleness is re-checked with no lock
  held as the last step before GitHub is asked to create the pull request or merge, so a change confirmed after a
  publish was authorized leaves the run unpublished with that message as its pull request error; a change confirmed
  during the GitHub request itself is not caught. A failed or missing push is still recorded as such.
- **Change impact** (`GET /api/v1/stories/{id}/requirements/{rid}/impact`, read-only, story visibility) returns the
  effective revision (0 when none is confirmed), undecided pending revisions, and every visible item delivering the
  requirement (`inherited_from` names the ancestor) with the revision it was approved against, a stale flag, its
  latest plans (frozen revision, status, stale), their WorkGraphs (status, queued or running units, integrated
  candidate SHA, effective evidence on the integrate run) and the regression obligations each graph delivered. Plans
  and graphs of repositories the caller may not read are omitted. Lists are bounded (100 items, 20 plans, 10 graphs,
  50 obligations per graph) with `*_truncated` flags.

## Verification

- `go test ./cmd/zenchron -run 'TestDiscoveryContextKeepsConfirmedRevisionInForce|TestPlanRequirementContextMarksPendingRevisionNotInForce' -count=1`:
  discovery and plan context carry the confirmed wording in force and mark a conflicting revision as not in force
  (#631). `npm run test:e2e -- e2e/workspace-stories.spec.ts --grep "pending|Mock Stories"` checks the In force and
  pending blocks in Live (real control plane, pending revision appended to the response) and in Mock.

- `go test ./cmd/zenchron -run TestRequirementChangeMakesDecomposedWorkAndItsCandidateStale -count=1` (#632): a Task
  decomposed under an Objective inherits its requirement; a pending revision changes nothing; a confirmed one makes
  the Task, its plan and its candidate stale (acceptance, delegated and local-operator publication, delegated merge
  and an approved operator merge answer 409); the
  impact report lists the Task, its graph, candidate, evidence and obligation, and answers 404 to a caller outside the
  product; after the owner approves the change and the Task is re-planned, the new candidate needs the existing
  regression obligation re-verified and then passes the delegated merge check.
- `go test ./cmd/zenchron -run TestCompletedInheritedWorkKeepsTheRevisionItWasDeliveredAgainst -count=1` (#793): a
  merged, completed Task stays stale at revision 2 in the impact report and cannot be accepted after its parent adopts
  revision 4, beside an open sibling that follows the parent; a sibling completed without a graph, a legacy plan
  without frozen revisions and a scope change fall back to the parent; own refs win; delivering a new plan frozen at
  revision 4 makes it current.
- `go test ./cmd/zenchron -run TestStaleCandidateIsPublishedByNobody -count=1` (#632): the local operator authorizes
  publication of a current candidate, the requirement change is confirmed before the worker reports the pushed
  branch, and no pull request is created; the operator's retry answers the same 409.
- `go test ./cmd/zenchron -run TestRequirementCoverage -count=1` and
  `npm run test:e2e -- e2e/requirement-coverage.spec.ts`: in delivery → accepted → delivered, then flagged after
  the requirement changes.
- `go test ./cmd/zenchron -run 'TestCoverageAndAcceptance|TestSharedWorkGraphEvidence' -count=1`: under an enforced
  access policy another product's coverage and work items answer 404 and cannot be accepted while the caller's own
  product's coverage loads and its work is accepted; coverage, change-impact flags and the recorded acceptance are
  identical after reopening the objective and story stores from disk; one completed WorkGraph behind a work item that
  delivers two requirements lists the item once per requirement and is recorded once as acceptance evidence.

- `go test ./cmd/zenchron -run TestStory -count=1`: append-only entries, answer/question linkage, restart persistence,
  and 404 for a caller outside the product.
- `go test ./cmd/zenchron -run 'TestStorySearch|TestStoryRename' -count=1`: search by title and entry text, no match,
  overlong query, hidden product; rename success, stale 409, invalid title 400, entries unchanged, persisted revision.
  `npm run test:e2e -- e2e/workspace-stories.spec.ts --grep "search"` searches the Live list through the control plane.
- `go test ./cmd/zenchron -run TestStoryDiscovery -count=1`: read-only profile required, one pass at a time, story
  context and contract in the claimed prompt, invented sources dropped, agent questions added as entries, person-only
  confirmation with revision history and stale-write rejection.
- `go test ./cmd/zenchron -run 'TestFollowUpDiscoveryRevisesOnlyTheAffectedRequirement|TestDiscoveryDropsRequirementsTheStoryAlreadyHolds' -count=1`:
  one new proposed revision on the revised requirement with its confirmed revision intact, one new record, the other
  requirements unchanged, unknown and stale revisions refused; the API JSON carries `effective_revision` 1 for the
  revised requirement and 0 for the unconfirmed one.
- `go test ./cmd/zenchron -run TestPendingRevisionKeepsTheConfirmedRequirementInForce -count=1`: with an agent revision
  pending the requirement stays covered at its confirmed revision, new proposals are admitted but a proposal pinned
  earlier cannot be approved until the pending wording is decided; rejecting the pending wording keeps the confirmed revision; confirming it flags impact.
- `go test ./cmd/zenchron -run 'TestStoryProposal|TestStoryDiscoverySuggests' -count=1`: confirmed-only proposals,
  merge moves requirements, revision-bound and single approval, pinned `requirement_refs`, agent suggestions filtered.
- `go test ./cmd/zenchron -run TestProposalApprovalWaitsForPendingRequirementRevision -count=1`: approval with a
  conflicting revision pending is 409 naming the requirement and creates nothing; after rejecting it the approval
  succeeds. E2E "Live proposal approval waits for a pending requirement revision at 390" checks the disabled Approve,
  the visible reason, full-width selects and no horizontal overflow.
- `TestContributionEdgesAndRecovery`: kind and cancelled refusals, identical retry, re-pinned revision, recovery of an
  approval interrupted after the work item was written.
- `TestSeveralStoriesContributeToOneObjective`: a second Story's proposal joins an existing Objective, reopening it and
  clearing acceptance; cross-product targets and a parent together with `objective_id` are refused.
- `go test ./cmd/zenchron -run 'TestStoryProposalRecordsCreationAndDecisionTime|TestPersonRewordingWaitsBesideConfirmedRevision' -count=1`:
  `created_at` on a new proposal kept through rejection with the decider; a person's proposed rewording leaves the
  confirmed revision in force until confirmed, while reopening with unchanged wording takes effect at once.
- `npm run test:e2e -- e2e/story-decisions.spec.ts`: proposal short IDs, times, proposer and decisions; a rejected
  proposal stays listed; approving into an existing Objective by title and short ID with the revision list; the
  server's 409 for a stale proposal; a person revision beside the revision in force, then confirmed; Mock shows the
  same components with every action disabled and no writes; no horizontal overflow at 390 px.
- `npm run test:e2e -- e2e/workspace-stories.spec.ts`: "a second Story adds its requirements to an existing
  Objective" approves through the card's "Add to existing Objective" choice; proposal split, merge and approve in Live, then the Objective's
  Structure card shows both requirements. "Live proposal form keeps a confirmed requirement while an agent revision
  is pending" reads the server's `effective_revision`, appends an agent revision to the response, and checks the
  pending wording shows as proposed while only the confirmed wording is offered in the proposal form. The discovery test runs on the isolated real worker with the
  fake Codex CLI (deterministic fixture; it proves the pipeline, not model extraction quality) and confirms the
  requirement in the UI. Also: against the isolated control plane, creates a story, records a
  conversation, question and linked answer, reloads, and checks no horizontal overflow at 390 px; Mock shows no Stories
  tab and makes no story requests.
