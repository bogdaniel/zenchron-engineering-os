# ADR: Action-scoped autonomy and the self-merge/adoption boundary (#1014)

Status: **Proposed — not active until owner approval.** Nothing in this document changes behaviour or grants a
permission. Statements marked **Implemented** cite the code on `main` at `f48eb170`; paths are under `cmd/zenchron/`
unless another directory is named. Statements marked **Proposed** describe work that starts only after the owner approves
it, each behind a failing test written first. Open PRs #1059, #1074 and #1098 are cited as **Open PR**, never as current
behaviour; their line numbers come from the PR heads and may move.

Extends #389 (governed merge), #68 (publication identity; PRs #1059, #1074), #747 (actor and delegation attribution) and
#289 (authorized decisions). Defers to #1039 (service identity), #1043 (queue and dependencies), #1030 (effective
policy) and #292 (trusted-main advancement). Reconciles E04 in `docs/architecture/m3.1-reconciliation.md:101` ("Merge
preconditions are hard-coded in `delegated_merge.go`"; gap "Autonomy and risk settings") and A05 at `:44`. Naming
note: that document's row `A03` (`:42`) is the intake of PRs no run published, a different item from this issue's
"M3.1 A03"; this ADR is the authority item and is referred to as #1014.

### Existing owners reconciled

- **#176 (independent PR review role, open).** Owns review execution and GitHub review actions. This ADR only scopes
  who may publish them: today COMMENT / REQUEST_CHANGES by a local or signed-in person (`github.go:563-597`); a delegate
  path is the proposed C4 field `publish_reviews`.
- **#844 (dependency-aware merge policy, closed).** Delivered as reviewer policy in `AGENTS.md` §13.1 (commit
  `3e1c8360`), not as runtime enforcement; `m3.1-reconciliation.md:87` records that dependent PRs are not ordered.
  Delegated merge does not read it; ordering stays with #1043.
- **#198 (human review clearance, open).** Preserved: a trusted change request on the current head keeps the PR
  awaiting a person, and only a later trusted APPROVED on the exact head yields `fresh_approval_received`
  (`agent_run_issues.go:139-174`). Zenchron cannot satisfy that today because it never publishes APPROVE
  (`github.go:594-596`); COMMENT_ONLY keeps it so.
- **#232 (feedback disposition, open).** Preserved: the webhook turns only a trusted `changes_requested` review with a
  body into remediation feedback (`github_webhook.go:658`, `:664`), so approval text never queues a repair. Both #198
  and #232 select reviews by GitHub association only (`github_delivery.go:51-53`); neither checks whether the reviewer
  is the identity Zenchron published with. Whether an echo of Zenchron's own REQUEST_CHANGES is imported as human
  feedback was not probed; the proposed rule is that it never is.

## Decision (proposed)

1. **Authority is granted per action, never per trust level.** The action matrix below is the contract. L1–L4 are only
   named presets over it, for the E04 settings surface; a preset never adds an action the matrix marks not grantable.
2. **Default deny.** Without a grant, every action below is performed by a local or signed-in person only.
3. **Approval is not merge.** Recommending or publishing an approval gives no credential and no write.
4. **A candidate never authorizes its own adoption and never changes the policy it runs under.** This is the target
   invariant. It does **not** hold today in two places (see "Where the invariants do not hold today").
5. **#59 self-merge of Zenchron's own repository stays prohibited** unless the owner amends #59 (decision C1).

## Feature diagram

The mechanism as implemented on `main` today. Dotted edges are reads that do not exist.

```mermaid
flowchart LR
  Person -->|PUT/DELETE /api/v1/products/{id}/delivery-delegation| Grant[(product.delivery_delegation)]
  Person -->|PUT/DELETE /api/v1/products/{id}/delegation, /api/v1/objectives/{id}/delegation| PlanDeleg[(plan delegation)]
  Person -->|PUT /api/v1/products/{id}/engineering-policy| Policy[(engineering policy, versioned)]
  Person -->|PUT /api/v1/workflows/{id}| Workflow[(workflow definitions)]
  Delegate -->|POST /api/v1/agent-runs/{id}/publish as_delegate| Publish{grant.publish}
  Delegate -->|POST /api/v1/projects/{id}/pull-requests/{number}/merge as_delegate| Merge{grant.merge + delegatedMergeCheck + strictCIPassed}
  Grant --> Publish
  Grant --> Merge
  Merge -->|PUT /repos/{owner}/{repo}/pulls/{n}/merge, control-plane credential| GitHub
  GitHub -->|signed main commit, required checks green, any merged PR into main| TrustedMain[trustedMain]
  TrustedMain -->|every 5 min: build, verify, re-check x3, exec| Adopted[adopted release]
  Grant -. not read .-> TrustedMain
  Grant -. not read .-> Policy
```

## Action matrix

"no" = not grantable at any level. Preset columns are **Proposed**; the last column is **Implemented** today.

| Action | L1 Review | L2 Deliver | L3 Integrate | L4 Self-integrate | Implemented today |
|---|---|---|---|---|---|
| Review execution (review units) | yes | yes | yes | yes | Units of an approved plan; policy obligations compiled at `engineering_policy.go:96-128` |
| Review publication: COMMENT / REQUEST_CHANGES | yes (new grant field, C4) | yes | yes | yes | Person only, local or signed-in: `github.go:563-597`. No grant field and no delegate path exist |
| Review publication: APPROVE | no: COMMENT_ONLY | no | no | no | Not accepted on `main` (`github.go:594-596`). Open PR #1074 adds it only through a review App |
| Finding admission (internal) | yes | yes | yes | yes | Runtime-owned WorkGraph messages; GitHub text admitted only from `trustedGitHubAuthor` (`github_delivery.go:50-52`) |
| Plan approval | no | opt-in | opt-in | opt-in | `ApprovePlans` on the delivery grant (`orchestration_plan_api.go:360-366`, `delivery_delegation.go:115-121`); plan delegation (`plan_delegation.go:185-199`) |
| Publication (PR from the exact verified candidate) | no | yes | yes | yes | `grant.publish` at `agent_run_results.go:311-319` |
| Repair (remediation on its own published PR) | no | yes | yes | yes | Runtime-owned; human change requests count only from trusted associations (`agent_run_issues.go:138-143`) |
| Push (candidate branch or continuation) | no | yes | yes | yes | Only for a candidate with a recorded publication authorization (`agent_run_publication.go:40-44`). Open PR #1098 records a pushed continuation without a person |
| Issue creation on GitHub | no | proposed | proposed | proposed | Person only, local client: `github_delivery.go:173-198` |
| Merge: Zenchron-published PR, another repository | no | no | yes | yes | `grant.merge` + `delegated_merge.go:263-304` + `github_merge.go:140-181` |
| Merge: Zenchron's own (managed) repository | no | no | no | owner decision C1 | **Not distinguished in code**; see below |
| Merge: PR not published by Zenchron | no | no | no | no | Refused for delegates (`delegated_merge.go:266-267`); a person needs a trusted approval on the head (`github_merge.go:165`, `:256-263`) |
| Post-merge trust (trusted main) | no | no | no | no | GitHub: signed commit, required checks, merged PR into main (`github_update.go:84-87`, `:134`, `:146-151`) |
| Adoption (successor release) | no | no | no | no | `managed_runtime.go:241-317`; reads no grant, but see below |
| Policy edit | no | no | no | no | Last editor or admin **only under an access policy** (`engineering_policy.go:223-226`; `access.owns` is true for everyone when access is not enforced, `access.go:205-206`). No `localOrAuthorizedClient` gate (`engineering_policy.go:199-228`), and without sign-in the version is stored with an empty `UpdatedBy` (`:228`). Delegate declaration not refused (C2). See point 4 |
| Grant edit (delivery, product and objective plan delegation) | no | no | no | no | Local or signed-in person (`delivery_delegation.go:57`, `plan_delegation.go:59`, objective at `:140-147`); delegate declaration not refused (C2) |
| Workflow edit | no | no | no | no | Creator or admin **only under an access policy** (`workflows.go:285`, open when unenforced per `access.go:205-206`). No `localOrAuthorizedClient` gate (`workflows.go:252-307`); without sign-in `CreatedBy` is empty (`:228`). Delegate declaration not refused (C2) |
| Workflow use | via plan delegation | yes | yes | yes | `planDelegation.WorkflowIDs` (`plan_delegation.go:26`, `:191`), IDs not versions |
| Workflow schedule (advance backlog) | no | opt-in | opt-in | opt-in | `planDelegation.AdvanceBacklog` (`plan_delegation.go:35-39`) |
| Decision resolution | no | no | no | no | Person only, delegate refused: `run_decision.go:70`, `orchestration_api.go:271` |

"opt-in" means the preset leaves the action off until the grant names it; "proposed" means no code path exists yet.

### Scope, grant actor, revocation and expiry

| Dimension | Implemented today | Proposed |
|---|---|---|
| Repository | `RepositoryIDs` must belong to the product (`delivery_delegation.go:83-88`). At use, `deliveryGrant` takes the first visible product whose grant lists the repository (`:160-164`), so it is not bound to the run's product. The audit field `GrantProduct` stores the run's `ProjectID`, not a product (`delivery_reconcile.go:136`) | Bind the grant to the run's product and record the product ID |
| Target branch | Bound to the candidate, not to the grant: `github_merge.go:155` | Unchanged; branch rules stay with GitHub |
| Role / identity | Merge runs with the control-plane credential; audit records `delegate:<name>` and the grantor (`delivery_reconcile.go:136`) | Integration App per #1059/#1074; service identity per #1039 |
| Category | Not modelled | Change category of the diff (for example docs, dependencies, code, CI, governance files). Governance files (policy, workflows, `.github/`, `AGENTS.md`) are never delegated |
| Risk | Not modelled | `risk_ceiling` on the grant; unknown risk counts as high and is refused (C3) |
| Workflow version | Workflow ID only (`plan_delegation.go:26`) | Pin `workflow_id@version` (C4) |
| Grant actor | The local or signed-in person, recorded (`delivery_delegation.go:92`) | Also refuse any delegate declaration on grant and policy edits (C2) |
| Revocation | DELETE, or `paused`, effective at the next check (`delivery_delegation.go:49-51`) | Unchanged |
| Expiry | At most 30 days at issue (`delivery_delegation.go:34`, `:42`), checked again at use (`:50`, `:131`) | Unchanged |

## Allowed identity/action combinations by PR origin

COMMENT_ONLY (**Proposed**, from the approved second-audit refinement): a review that may not count as a GitHub approval
is recorded as a COMMENT, and the GitHub requirement it could not satisfy stays outstanding. An observed echo of
Zenchron's own published review never clears a human review, never counts as an approval and never queues a repair.

| Origin | Zenchron review publication | Counts as GitHub approval? | Repair | Delegated merge | Person merge |
|---|---|---|---|---|---|
| Zenchron-published | COMMENT / REQUEST_CHANGES. Implemented: a change request GitHub refuses (422) is re-sent as a COMMENT (`github.go:613-619`). APPROVE by the authoring or engineering identity, or by the run's starter or publication authorizer: COMMENT_ONLY (proposed) | Only a trusted-association approval on the exact head (`github_merge.go:256-263`) | yes (L2) | L3; L4 if own repository (C1) | yes |
| Manual (person-authored) | COMMENT / REQUEST_CHANGES. Implemented: a refused change request returns 502, no downgrade (`github.go:620-622`, since `runID == ""`) | Only a person's trusted approval | no | no (`delegated_merge.go:266-267`) | yes |
| External agent | Same as manual. Logical independence never implies GitHub identity eligibility | Only a person's trusted approval | no | no | yes |
| Dependabot | COMMENT_ONLY (proposed). Implemented: same as manual; no Dependabot-specific code exists, and its text is admitted only if `trustedGitHubAuthor` accepts its association | no | no | no | yes |

Open PR #1074 refuses an approval by the run's starter or authorizer, by the authoring App and by an App that is the
engineering account with **409** (`github_review_publication.go:185-203` on the PR head), rather than recording a
COMMENT. That is a different contract from COMMENT_ONLY; see decision C5.

## Where the invariants do not hold today

1. **A delegated merge into the managed repository is an adoption.** The supervisor polls trusted main every five
   minutes (`managed_runtime.go:26`, `:145`) and adopts it. `trustedMain` accepts any merged PR into main and never
   checks who merged it (`github_update.go:146-151`); a merge through the GitHub API produces a GitHub-signed commit, so
   the signature check (`:84-87`) passes too. A merge grant on a product whose repository is Zenchron's own is therefore
   an adoption grant: controller A merges candidate B under the grant, and B is adopted with no further step. Today
   only the owner's choice not to issue such a grant prevents this.
2. **The control plane does not know its own repository.** The repository the supervisor adopts from comes from
   `ZENCHRON_UPDATE_REPOSITORY`, defaulting to `bogdaniel/zenchron-engineering-os` (`managed_runtime.go:70-73`), and only
   in managed mode. Unmanaged runs (`./dev.sh`) have no such value, and forks or the legacy repository name differ.
   Any enforcement of C1 first needs one source of truth the control plane can read, refusing when it is unknown.
3. **Governance edits ignore a delegate declaration in the query.** PUT/DELETE delivery-delegation, product and
   objective plan delegation, engineering policy and workflows do not read `?as_delegate=`, unlike `run_decision.go:70`,
   so a declaration there passes silently. A declaration in the request body is already refused with 400, but only by
   accident on PUT: `decodeJSONBody` disallows unknown fields (`workflows.go:371`) and none of these input types
   declares `as_delegate` (`delivery_delegation.go:75`, `plan_delegation.go:77`, `engineering_policy.go:201`,
   `workflows.go:260`). An honest delegate that uses the query form can widen its own grant or change policy and is
   recorded as the person. Refusing the declaration stops only honest delegates; a caller that omits it is
   indistinguishable from the person until #1039.
4. **A candidate may reach the control plane as the local person (plausible, not probed).** Without an access policy,
   policy and workflow edits have no ownership check (`access.go:205-206`) and do not call `localOrAuthorizedClient`
   (`engineering_policy.go:199-228`, `workflows.go:252-307`), so today policy edit is weaker than grant edit, which at
   least requires a loopback caller. With authentication not configured, a loopback caller is a person
   (`github.go:332-338`); mutating `/api/v1/` requests need only an `Origin` matching the loopback host
   (`auth.go:115-120`, `system_update.go:129-141`), which a non-browser process can send. Seatbelt verification allows
   the network except named sockets (`cmd/zenchron-worker/verification_sandbox.go:83`, `:111-119`), and
   `docs/architecture/verification-vm.md:8` records that Seatbelt cannot isolate loopback. A candidate's verification
   command could then call the policy or grant endpoints as "local operator". The verification VM, where a repository
   selects it, has no host network. Next step: probe from inside the Seatbelt sandbox.
5. **"Exact-head CI" for delegated merge is not GitHub's required checks.** `strictCIPassed` requires every reported
   check finished and at least one success (`delegated_merge.go:358-376`); it does not read branch rules. GitHub still
   enforces its own rules on the merge call. This matters if L4 is ever granted.

## #59 self-merge (owner choice required)

Default: **prohibited**. #59 states that it "does not authorize Zenchron to merge/adopt itself unilaterally" and lists
no autonomous merge of Zenchron itself as a non-goal. Today that holds only by grant issuance (point 1 above).

## Owner decisions

- **C1. #59 self-merge.** (A) Keep the prohibition and enforce it: delegated merge refuses when the PR repository is the
  managed repository, and refuses when that repository is unknown (needs point 2 first). (B) Keep it as an issuance
  rule only (status quo). (C) Amend #59 for a bounded L4: low risk only, GitHub required checks on the exact head, an
  independent different-vendor review, an integration App distinct from engineering, and adoption gated separately
  (for example on who merged), since today merge implies adoption. Recommendation: A. Default until decided: B.
- **C2. Governance edits.** Refuse any delegate declaration on the grant, plan-delegation, policy and workflow edits, as
  `run_decision.go:70` does, deliberately for both the `?as_delegate=` query and the body field, with a test for each
  form (today only the body form is refused, by accident; point 3). Recommendation: yes; it closes the honest-delegate
  path only. Point 4 needs its own probe and fix (authentication or VM verification), owned with #1039.
- **C3. Risk and category.** Who assigns them: the plan declares, a person confirms, unknown is high. Needed before any
  E04 risk setting or C1(C).
- **C4. Grant shape.** Additive `omitempty` fields on the existing `product.delivery_delegation` and `planDelegation`
  (`publish_reviews`, `risk_ceiling`, `categories`, workflow version), where an absent field keeps today's behaviour.
  No second grant store. Owner: "Policy, authorization, delegation" in `ownership-map.md`.
- **C5. Unsupported self-approval.** COMMENT_ONLY as #1014 states (#1074 then records the refused approval as a COMMENT
  and leaves the requirement outstanding), or refusal with 409 as #1074 does. Default until decided: refusal, which
  publishes nothing.

## Invariants and their checks

| Invariant | Status | Check |
|---|---|---|
| No grant, wrong delegate or paused grant: refused | Implemented | `delivery_delegation_test.go:28-29`, `:42-47`; `delegated_merge_test.go:57` |
| Publication never implies merge or plan approval; a grant expired after issue authorizes nothing | Implemented | `TestDeliveryGrantAuthorizesOnlyItsNamedActions` (`delivery_grant_scope_test.go`) |
| Revoking a grant ends merge authority at once | Implemented | `delegated_merge_test.go:84-87` |
| Delegated merge replaces only the human approval | Implemented | `TestDelegatedMergeCheckRefusesUntilEveryRequirementHolds`, `TestDelegatedMergeThroughTheEndpointIsAudited` |
| Adoption only from protected, green, merged trusted main | Implemented | `github_update_test.go:27`, `:78`, `:304` |
| A tightened policy fails approval closed | Implemented | `engineering_policy_test.go:13` |
| Workflow edit by a non-creator refused (access enforced only) | Implemented | `workflows_test.go:92-95` |
| Policy edit by another user refused (access enforced only) | Implemented | `TestEngineeringPolicyEditRefusesAnotherUserUnderAccessPolicy` (`engineering_policy_test.go`) |
| Policy and workflow edits need an owner without an access policy | **Does not hold** | Outstanding (point 4) |
| Decisions are never resolved by a delegate | Implemented | `objective_decomposition_decision_test.go:127`, `story_discovery_decision_test.go:121` |
| A merge grant cannot cause adoption of Zenchron itself | **Does not hold** | Outstanding (C1) |
| Grant and policy edits refuse a delegate declaration | **Does not hold** | Outstanding (C2) |
| A candidate cannot change active policy | **Unverified** | Outstanding (point 4 probe) |
| Unauthorized high-risk change denied | **Not modelled** | Outstanding (C3) |

## Outstanding

Risk and category scoping, workflow-version pinning, review-publication and issue-creation grants, the integration App,
enforcement of C1 and C2, and the point 4 probe are proposed, not built. Nothing here is active until the owner approves.
