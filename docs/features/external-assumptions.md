# External assumptions

A reviewer that finds correctness resting on external behavior it could not observe (a provider, service or
dependency contract) records it as an external assumption instead of a defect (#1032). The assumption is a WorkGraph
finding message classified `external-assumption`, with the subject it was made on, the contract source it relied on and
the consequence if that contract is false. It never blocks, as in the Chronwarden core, which keeps such findings in
`decision.assumptions` and never in `blocking`. It is never treated as resolved: no producer can make an external
contract true, and nothing in Zenchron revalidates one yet. There is no separate registry: the owner is the WorkGraph
finding (`graphMessage`), and every place findings already surface shows the label.

This is a partial slice of #1032. Expiry, revalidation triggers, observed revalidation evidence and the "expired
high-risk assumption creates an obligation" rule are outstanding (see Outstanding).

## Feature diagram

```mermaid
flowchart LR
  R["Reviewer run"] -->|"zenchron-result review: accept or block; finding classification external-assumption, contract_source, consequence, severity"| P["parseUnitResult (work_graph_admission.go)"]
  P -->|"invalid: one retry, then unit failure"| F["Review unit failure"]
  P -->|"admitReview: recordAssumption, To = none, Commit = reviewed commit"| G[("work-graphs.json graphMessage")]
  P -->|"other findings: findingOwner"| Prod["Producer unit (remediation pass)"]
  G -->|"archive: indexedFinding.classification"| A[("archive index.jsonl")]
  G -->|"GET /api/v1/work-graphs"| UI["WorkGraphView GraphMessages: External assumption · not revalidated"]
  G -->|"GET /api/v1/products/{id}/engineering-knowledge"| K["EngineeringKnowledge panel"]
  A -->|"GET /api/v1/products/{id}/engineering-knowledge"| K
  G -->|"earlierFindings on the claim's files"| Ctx["Producer and reviewer context"]
  A -->|"earlierFindings on the claim's files"| Ctx
  G -.->|"POST /api/v1/products/{id}/knowledge: 409"| PK["Product knowledge curation"]
  G -.->|"reusableReview: not reused"| Reuse["Integrated review reuse (#900)"]
```

## Behavior

- A review finding may carry `"classification":"external-assumption"`. It then needs a severity, a one-line
  `contract_source` of at most 300 bytes and a `consequence` of at most 500 bytes. An unclassified finding may carry
  neither; any other classification (for example `confirmed`) is rejected until #1022 admits evidence receipts.
- External assumptions never block. `accept` may carry only external assumptions; `block` needs at least one finding
  that is not one; `unable` carries no findings. A `block` made only of assumptions is an invalid result: the review
  gets its one recovery run, then the unit fails with the reason.
- The assumption is stored in `work-graphs.json` as a finding message from the review unit with the review run, attempt
  and reviewed commit, its classification, contract source and consequence, and no recipients. It starts no
  remediation pass, is not carried into a recovery graph, and never reads as addressed.
- Graph messages show it with an "External assumption · not revalidated" badge, the contract source and the
  consequence as plain text, never as a link. Engineering knowledge shows "External assumption · not revalidated"
  instead of Addressed or Open; a live or read graph gives the contract source, an archived graph past the read limit
  gives the label from its index entry.
- Earlier-findings context labels it "external assumption, not revalidated". Like every earlier finding, it reaches a
  claim only when its file is one of the claim's files.
- An accepted review that recorded an assumption is not reused for an integrated candidate (#900): the integrated
  candidate gets a fresh review.
- A person cannot curate an assumption into product knowledge (HTTP 409), so frozen planning context never carries it
  as fact.
- Delivery reports and the product environment do not count assumptions as findings.
- Nothing marks an assumption revalidated.

Data classification: `contract_source`, `consequence` and the detail are reviewer text, readable by anyone who can
read the graph, through the work-graph and engineering-knowledge APIs. They are bounded and shown verbatim; there is
no export and no redaction.

Compatibility: the fields are additive. A binary older than this change refuses `work-graphs.json` and every archived
graph record that holds an assumption, because those files are decoded strictly. Rolling back needs a backup of
`work-graphs.json` from before the upgrade, and archived graph records written since then that hold an assumption
become unreadable to the older binary. The archive index is read leniently.

## Verification

- `go test ./cmd/zenchron -run 'TestExternalAssumption|TestAcceptWithExternalAssumption|TestReviewWithExternalAssumption|TestEngineeringKnowledgeShowsExternalAssumptionsUnrevalidated|TestEarlierFindingsLabelExternalAssumptions' -count=1`
  covers the result contract, durable record and restart, routing and resolution, accept without remediation, the
  delivery-report count, review reuse, curation refusal, engineering knowledge (live and indexed) and context.
- `cd dashboard && npm run test:e2e -- e2e/external-review-findings.spec.ts e2e/workspace-intelligence.spec.ts`
  checks the badge, contract source and consequence as text with no link, and the knowledge status, at 1672 and
  390 px without horizontal overflow.

## Outstanding

- Expiry and revalidation triggers (provider, dependency or policy change, expiry date) and the obligation an expired
  high-risk assumption creates. The trigger belongs to #1032; the revalidation work it starts to #1016/#1024 under #292,
  and it needs observed evidence from a protected executor (#1023).
- Who may mark an assumption revalidated, and how (owner decision; nobody can today).
- Whether open assumptions gate delegated merge or delivery (#1026/#292). Today an `accept` with assumptions counts
  as an accept everywhere a verdict is read, except review reuse.
- Stable assumption identity across review rounds (#1022/#1041); a reviewer may record the same assumption each round.
- The other Chronwarden classifications and evidence receipts (#1022). Parity with the core holds for single-report,
  non-carried assumption groups only.
- Labels in `objectiveEvidence.ts` and `RunGraphContext.tsx` surfaces beyond the shared message list.
