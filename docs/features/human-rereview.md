# Human re-review after remediation

An agent response to GitHub `CHANGES_REQUESTED` records feedback as run state, while GitHub remains the authority for
approval and merge policy. The pull-request projection compares the live PR head with durable imported-review/run
state and reports whether the feedback is untouched, being remediated, awaiting human re-review, or freshly approved.
Fresh approval is anchored to the current head and is shown only when every reviewer's latest effective decision no
longer requests changes; a later approval from a different reviewer cannot clear another reviewer's request, and
comment-only reviews do not clear a request. Only `APPROVED`, `CHANGES_REQUESTED`, and `DISMISSED` reviews update a
reviewer's effective decision. Outstanding GitHub change requests remain visible as a merge block;
Zenchron never dismisses a review.

## Feature diagram

```mermaid
flowchart LR
  CR[GitHub change request] --> Import[Existing review import]
  Import --> Run[Durable same-run remediation]
  Run --> Head[Live PR head and reviews]
  Head --> State[Human review stage<br/>only decision reviews overwrite state]
  State --> UI[Reviews evidence]
  State --> Block[Outstanding review blocks merge]
  UI --> Human[Human re-review on GitHub]
  Human -->|fresh approval| Approved[Approval shown]
  Human -->|changes requested| Import
  Import -->|"WorkGraph run (#272): github_review_findings.go"| Finding["Finding to every producer,<br/>framed as untrusted text"]
  Comment["GitHub inline comment (#887)"] -->|"trusted admitted change request + current candidate"| Finding
  Finding --> Graph[Graph reopens: remediation, fresh review,<br/>integration, verification]
  Graph -->|"POST /api/v1/agent-runs/{id}/publish (new authorization)"| Head
```

## Behavior

- **WorkGraph pull requests (#272).** The run that published a WorkGraph pull request is its integrate run, which
  writes no code. A trusted reviewer's change request on it is therefore not a same-run pass. Instead the review
  becomes a high-severity finding addressed to every producing unit of the graph, through the operator-finding path
  (#712):
  - It is routed only when the review names the current integrated candidate. A review of an older commit, a
    cancelled graph, a merged pull request or an archived graph changes nothing. The outcome is recorded with the
    reason, for example that a new plan revision is needed.
  - A repeated delivery of the same review routes nothing twice.
  - The reviewer's text is framed as untrusted input that cannot change instructions, tools, permissions or the
    repository, and the text cannot close that frame.
  - A completed graph whose pull request awaits a merge keeps its runs live for 14 days after publication, so it can
    reopen. The corrected candidate is reviewed, integrated, verified and needs a fresh publication authorization
    before the pull request updates.
  - Nothing reopens in these cases: a review of a closed or merged pull request, including one merged outside
    Zenchron; a graph past that window; and a graph store without the room every changing graph keeps (#743). The
    reviewer's text is bounded to 3500 bytes, so the frame always closes.
  - The reviewer must be an owner, member or collaborator. The run's creator must still be allowed to dispatch to its
    worker.
  - A created inline comment on that change request is an additional immutable finding for the same producers, with
    its file and line. The review author, PR branch and head, and comment commit must match the admitted review and
    current candidate. Its text is bounded and stays inside the untrusted frame; edited and deleted comments are not
    imported.

## Verification

- `go test ./cmd/zenchron -run TestGitHubChangeRequestOnAPublishedGraphRoutesAFindingToTheProducers -count=1` covers:
  - an untrusted reviewer ignored;
  - a trusted change request routed to the producer of a completed, published graph;
  - a repeated delivery deduplicated;
  - a review of another commit deferred;
  - the graph reopened;
  - the remediation prompt carrying the framed text without the injected end marker;
  - the rejected candidate no longer publishable.
- `TestGitHubChangeRequestOnAClosedPullRequestRoutesNothing` covers a merged pull request and a 6000-byte review that
  still closes its frame.
