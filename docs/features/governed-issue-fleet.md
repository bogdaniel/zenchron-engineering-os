# Governed issue fleet

An issue batch (#268) runs one agent per issue. Its finished candidates then enter governed delivery instead of
becoming unreviewed pull requests (#723). Each issue becomes a Task with its candidate admitted. Tasks whose
candidates change the same files are ordered. Each Task is then planned, reviewed, integrated, verified, published
and merged through the ordinary WorkGraph path. Finished work is reviewed and remediated, not regenerated.

## Feature diagram

```mermaid
flowchart LR
  Operator -->|POST /api/v1/issue-batches| Batch[issue_batches.go: one run per issue]
  Batch --> Runs[(agent-runs.json: candidate, diff, issue)]
  Operator -->|"POST /api/v1/issue-batches/{id}/admit"| Admit[issue_batch_admission.go]
  Runs -->|finished commit and stored diff per issue| Admit
  Admit -->|one Objective, one Task per issue: GitHub issue link, admitted_run, depends_on by shared files| Objectives[(objectives.json)]
  Objectives -->|"POST /api/v1/objectives/{id}/plans (planner told the admitted run, or a manual plan)"| Plan[produce unit with from_run]
  Plan -->|approve: owner or delegation| Graph[WorkGraph]
  Graph -->|first produce run continues the admitted branch| Worker[zenchron-worker]
  Graph --> Review[independent review, findings, remediation]
  Review --> Integrate[integration on the pinned base; a conflict is a finding]
  Integrate --> Publish[publication and merge under the existing gates]
  Publish -->|#721 reconciliation| Objectives
  Objectives -->|dependency delivered: next Task may be planned| Plan
```

## Behavior

- `POST /api/v1/issue-batches/{id}/admit` (body `{"product_id": ...}`, optional) needs every run of the batch to have
  finished with a commit and a stored diff. Otherwise it answers 409 and creates nothing. It creates one Objective
  naming the batch and one Task per issue in issue order. Each Task:
  - links its existing GitHub issue (`created_by_zenchron: false`);
  - takes the run's issue prompt as its description;
  - records the run in `admitted_run`.
- Conflict risk comes from the candidates' real diffs: a Task depends on every earlier Task whose candidate changed
  one of the same files. The existing dependency hold refuses to plan it until that Task is delivered, so it is
  integrated on a fresh base rather than published as a conflicting pull request. Independent Tasks can proceed in
  parallel.
- A plan's produce unit may set `from_run`: an existing run whose candidate it admits. Proposal, and admission of a
  planner's plan, refuse a `from_run` on another unit kind, an unknown run, a run in another repository, or a run
  without a finished commit. The planner of a Task with `admitted_run` is told to use it.
- The admitted unit's first run starts on the admitted run's branch. Its prompt names the candidate and asks it to keep
  that work, changing only what findings and acceptance criteria require. Retries, reviews, findings, integration,
  verification, publication and merge are unchanged. No review, verification or approval of the admitted run is
  assumed or imported: the graph's own reviewers judge the result.
- Admission publishes and merges nothing; the batch's earlier standalone pull requests are left as they are.

## Verification

- `go test ./cmd/zenchron -run 'TestAdmittingABatchCreatesOrderedGovernedTasks|TestProduceUnitAdmitsAFinishedCandidate' -count=1`
  covers:
  - refusal of an unfinished batch;
  - the Tasks, their issue links and admitted runs;
  - a shared file ordering two Tasks, and the dependent Task's plan refused while the first is open;
  - `from_run` validation;
  - the admitted produce run starting on the candidate's branch.
