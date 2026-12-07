# Regression obligations

Behaviour already delivered for a product keeps holding (#734). When a governed merge delivers an objective whose
integrated candidate passed a required browser check, that criterion becomes a regression obligation of the product.
Later work that may affect it cannot merge until fresh evidence on its own exact candidate shows the behaviour still
holds. The original evidence is history, never proof for a new candidate.

## Feature diagram

```mermaid
flowchart LR
  Merge[Governed merge] -->|recordGovernedMerge| Reconcile[reconcileDeliveries]
  Reconcile -->|integrate criteria with passed browser evidence; files the candidate changed| Store[(regression-obligations.json)]
  Store -->|active obligations of the product| Context[runContext: producers and reviewers]
  Store -->|applicableObligations: changed files ∩ obligation files, or unknown impact| Gate[delegatedMergeCheck]
  Operator[Operator or delegate] -->|"POST /api/v1/agent-runs/{id}/evidence with obligation"| Evidence[(run evidence)]
  Evidence --> Gate
  Evidence --> Report["GET /api/v1/work-graphs/{id}/report: regressions"]
  Person[Person] -->|"POST /api/v1/regression-obligations/{id}/retire"| Store
  Product["GET /api/v1/products/{id}/regression-obligations"] --> Store
```

## Behavior

- One evidence record may re-verify many obligations at once: `obligations: [ids]` (or a single `obligation`, not
  both), all with the record's result. A run holds at most `maxRunEvidence` records, so a product's obligations can
  outgrow that count without blocking merges (#743). Record failures separately from passes. Every cited id must be an
  active obligation that applies to the candidate; at most 200 per record. A correction covers exactly the same set.

- **Creation.** When delivery reconciliation (#721) marks an objective delivered, each integrate acceptance criterion
  that names a browser check and has passed effective browser evidence on the merged candidate becomes an obligation.
  It records:
  - product, repository, objective and its revision, criterion, method;
  - the original graph, run, candidate and evidence summary;
  - the files that candidate changed (its known components);
  - an `active` status and a history.

  Obligations are derived on every reconciliation pass from each delivered item, outside any objective lock, and only
  for saved deliveries. A failed save is retried, and deliveries made before obligations existed are covered.
  Creation is idempotent and survives a restart (`regression-obligations.json`).
- **Change impact.** An obligation applies to a later integrated candidate of the same product and repository when
  any of these hold:
  - the candidate changed one of the obligation's files;
  - the obligation's files are unknown;
  - the candidate's own changes are unknown.

  An empty diff counts as unknown. It never applies to the graph that delivered it, and changes to other files are not
  bound. Components are the files the delivering candidate changed, so a change to a file they depend on is not seen
  until repository dependency edges are used.
- **Context.** Producers and reviewers of the product's other graphs see the active obligations as behaviour they
  must keep.
- **Evidence.** A check of an obligation is recorded as browser evidence with `obligation` set. It is accepted only
  for an obligation that applies to that run's current candidate. Corrections follow #733 and must concern the same
  obligation.
- **Gate.** The delegated merge gate refuses a candidate until every applicable obligation has effective passed
  evidence bound to it on that exact head. A failure blocks too. The refusal names the obligation, the delivering
  objective and how to record evidence.
- **Report.** The delivery report's `regressions` list each applicable obligation with its status and the evidence
  on the integrated candidate. The Objective workspace shows them as "Regression obligations".
- **Retirement.** Only a local or signed-in person can retire an obligation, with a reason. The obligation and its
  history are kept. `GET /api/v1/products/{id}/regression-obligations` lists active and retired ones.
- **Limits.**
  - Obligations come from browser-evidenced criteria; automated checks stay with each run's verification.
  - Only the delegated merge gate enforces obligations. A person merging is making that decision and is not gated;
    the report shows any outstanding obligation.
  - One passing browser record evidences every browser criterion of the integrate unit, so obligations from one
    delivery share its evidence summary.

## Verification

- `TestOneRecordReverifiesManyObligations`: `maxRunEvidence`+1 obligations re-verified by one record; non-applicable ids,
  both fields at once, and a correction with a different set are refused.

- `go test ./cmd/zenchron -run TestRegressionObligationBlocksALaterChangeUntilFreshEvidence -count=1` replays the
  description-clamp regression:
  - a clamp verified in a browser is delivered and becomes an obligation on `style.css`;
  - a later stylesheet change sees the obligation in its context, and its candidate is checked: its own criterion
    passes, the obligation fails, and the report shows it failed;
  - an operator finding sends it back for remediation;
  - the remediated candidate is refused until the obligation is re-verified on it, then accepted;
  - a README change is not bound;
  - retirement needs a reason and keeps the history.
- `cd dashboard && npm run test:e2e -- e2e/orchestration.spec.ts --grep "delivery report distinguishes"` shows an
  outstanding obligation at both viewports.
