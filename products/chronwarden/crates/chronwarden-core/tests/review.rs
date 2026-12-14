//! Acceptance tests for #1022 and #1041, derived from their criteria. The contradiction and complementary cases are
//! Rust analogues of the Go #731/#785 regressions in `cmd/zenchron/work_graph_contradictions_test.go`, which stay
//! authoritative until #1038.

use chronwarden_core::{
    Classification::{self, *},
    Commit, Decision, Evidence, EvidenceKind, Finding, RepositoryId, ReviewError, ReviewInput,
    ReviewSubject, Revision,
    Role::{self, *},
    Severity::{self, *},
    SubjectMode, Verdict, decide,
};

const ALL_ROLES: [Role; 3] = [CodeReviewer, Refutation, IndependentTest];

fn subject(mode: SubjectMode) -> ReviewSubject {
    let commit =
        |c: char| Commit::parse(&c.to_string().repeat(40)).unwrap_or_else(|e| unreachable!("{e}"));
    let repository = RepositoryId::parse("123").unwrap_or_else(|e| unreachable!("{e}"));
    let revision = Revision {
        head: commit('a'),
        base: commit('b'),
        merge_base: commit('b'),
        tree: commit('c'),
    };
    ReviewSubject::new(repository, "main", revision, mode).unwrap_or_else(|e| unreachable!("{e}"))
}

fn pr() -> ReviewSubject {
    subject(SubjectMode::StandalonePullRequest { number: 9 })
}

fn executed(receipt: &str) -> Option<Evidence> {
    Some(Evidence {
        receipt: receipt.into(),
        kind: EvidenceKind::IndependentExecution,
    })
}

fn proof(receipt: &str) -> Option<Evidence> {
    Some(Evidence {
        receipt: receipt.into(),
        kind: EvidenceKind::StaticProof,
    })
}

fn finding(
    id: &str,
    role: Role,
    severity: Severity,
    claimed: Classification,
    evidence: Option<Evidence>,
) -> Finding {
    Finding {
        id: id.into(),
        role,
        severity,
        claimed,
        evidence,
    }
}

fn decision(
    subject: &ReviewSubject,
    findings: &[Finding],
    carried: &[Finding],
    completed: &[Role],
) -> Decision {
    decide(&ReviewInput {
        subject,
        required_roles: &ALL_ROLES,
        completed_roles: completed,
        findings,
        carried,
        unknown_blocks_at: High,
    })
    .unwrap_or_else(|e| unreachable!("{e:?}"))
}

fn verdict(findings: &[Finding], carried: &[Finding]) -> Verdict {
    decision(&pr(), findings, carried, &ALL_ROLES).verdict
}

#[test]
fn clean_review_with_every_role_approves() {
    assert_eq!(
        verdict(
            &[finding("n1", Refutation, Low, NoCounterexampleFound, None)],
            &[]
        ),
        Verdict::Approve
    );
}

#[test]
fn a_host_that_requires_no_role_cannot_get_an_approval() {
    let input = ReviewInput {
        subject: &pr(),
        required_roles: &[],
        completed_roles: &[],
        findings: &[],
        carried: &[],
        unknown_blocks_at: High,
    };
    assert_eq!(decide(&input), Err(ReviewError::NoRequiredRoles));
}

#[test]
fn a_confirmed_race_blocks_even_when_the_reviewer_approves() {
    let d = decision(
        &pr(),
        &[finding("race", Refutation, High, Confirmed, executed("r1"))],
        &[],
        &ALL_ROLES,
    );
    assert_eq!(
        (d.verdict, d.blocking),
        (Verdict::RequestChanges, vec!["race".to_owned()])
    );
}

#[test]
fn proof_claims_need_the_right_kind_of_receipt() {
    // Without a receipt, or with only a static proof, "confirmed" is unverified: medium does not block, high does.
    for evidence in [None, proof("p")] {
        let medium = finding("x", CodeReviewer, Medium, Confirmed, evidence.clone());
        assert_eq!(verdict(&[medium], &[]), Verdict::Approve);
        let high = finding("x", CodeReviewer, High, Confirmed, evidence);
        assert_eq!(verdict(&[high], &[]), Verdict::RequestChanges);
    }
    assert_eq!(
        verdict(
            &[finding("x", CodeReviewer, Medium, Proven, proof("p"))],
            &[]
        ),
        Verdict::RequestChanges
    );
    let unbacked_proof = finding("x", CodeReviewer, Medium, Proven, None);
    assert_eq!(verdict(&[unbacked_proof], &[]), Verdict::Approve);
}

#[test]
fn high_risk_unknowns_block_pending_investigation() {
    for class in [Unverified, NotTested] {
        assert_eq!(
            verdict(&[finding("u", IndependentTest, High, class, None)], &[]),
            Verdict::RequestChanges
        );
        assert_eq!(
            verdict(&[finding("u", IndependentTest, Medium, class, None)], &[]),
            Verdict::Approve
        );
    }
}

#[test]
fn a_confirmed_cosmetic_issue_does_not_block() {
    assert_eq!(
        verdict(
            &[finding("typo", CodeReviewer, Low, Confirmed, executed("r"))],
            &[]
        ),
        Verdict::Approve
    );
}

#[test]
fn an_unbacked_disproof_is_ignored_not_turned_into_a_defect() {
    let d = decision(
        &pr(),
        &[finding("nope", CodeReviewer, High, Disproven, None)],
        &[],
        &ALL_ROLES,
    );
    assert_eq!((d.verdict, d.blocking.len()), (Verdict::Approve, 0));
}

#[test]
fn duplicates_collapse_and_keep_every_reporter() {
    let findings = [
        finding("lease", IndependentTest, High, Confirmed, executed("t1")),
        finding("lease", CodeReviewer, Low, Unverified, None),
        finding("lease", Refutation, High, Confirmed, executed("r1")),
    ];
    let d = decision(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!(d.blocking, vec!["lease".to_owned()]);
    assert_eq!(
        d.reporters["lease"],
        vec![CodeReviewer, Refutation, IndependentTest]
    );
}

#[test]
fn complementary_findings_are_both_acted_on_without_a_false_conflict() {
    let findings = [
        finding("provenance", CodeReviewer, High, Confirmed, executed("a")),
        finding("visibility", Refutation, High, Confirmed, executed("b")),
    ];
    let d = decision(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!(
        d.blocking,
        vec!["provenance".to_owned(), "visibility".to_owned()]
    );
    assert!(d.contradictions.is_empty());
}

#[test]
fn contradictory_evidence_escalates_instead_of_voting() {
    let findings = [
        finding("clamp", CodeReviewer, Medium, Confirmed, executed("a")),
        finding("clamp", Refutation, Medium, Disproven, executed("b")),
        finding("clamp", IndependentTest, Medium, Disproven, executed("c")),
    ];
    let d = decision(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!(
        (d.verdict, d.contradictions),
        (Verdict::Escalate, vec!["clamp".to_owned()])
    );
}

#[test]
fn a_blocker_is_not_cleared_by_contradiction_elsewhere() {
    let findings = [
        finding("race", Refutation, High, Confirmed, executed("a")),
        finding("clamp", CodeReviewer, Medium, Confirmed, executed("b")),
        finding("clamp", Refutation, Medium, Disproven, executed("c")),
    ];
    assert_eq!(verdict(&findings, &[]), Verdict::RequestChanges);
}

#[test]
fn a_carried_blocker_survives_a_new_head_until_re_executed_there() {
    let carried = [finding(
        "race",
        Refutation,
        Critical,
        Confirmed,
        executed("h1"),
    )];
    assert_eq!(verdict(&[], &carried), Verdict::RequestChanges);
    for assertion in [None, proof("llm-claimed")] {
        let claimed_fixed = [finding("race", CodeReviewer, Low, Disproven, assertion)];
        assert_eq!(verdict(&claimed_fixed, &carried), Verdict::RequestChanges);
    }
    let reverified = [finding(
        "race",
        IndependentTest,
        High,
        Disproven,
        executed("h2"),
    )];
    assert_eq!(verdict(&reverified, &carried), Verdict::Approve);
    let still_reproduces = [
        finding("race", IndependentTest, High, Disproven, executed("h2-a")),
        finding("race", Refutation, High, Confirmed, executed("h2-b")),
    ];
    assert_eq!(verdict(&still_reproduces, &carried), Verdict::Escalate);
}

#[test]
fn a_role_outside_the_review_cannot_clear_a_blocker_by_assertion() {
    let findings = [
        finding("q", Specialist, Low, Disproven, proof("s")),
        finding("q", CodeReviewer, High, Unverified, None),
    ];
    assert_eq!(verdict(&findings, &[]), Verdict::RequestChanges);
}

#[test]
fn a_missing_role_is_inconclusive_never_approval() {
    let d = decision(&pr(), &[], &[], &[CodeReviewer, IndependentTest]);
    assert_eq!(
        (d.verdict, d.missing_roles),
        (Verdict::Inconclusive, vec![Refutation])
    );
}

#[test]
fn retrospective_review_only_comments_but_keeps_defects_and_assumptions() {
    let findings = [
        finding("api-rate", Refutation, Medium, ExternalAssumption, None),
        finding("race", Refutation, High, Confirmed, executed("r")),
        finding("race", CodeReviewer, High, ExternalAssumption, None),
    ];
    let d = decision(
        &subject(SubjectMode::Retrospective),
        &findings,
        &[],
        &ALL_ROLES,
    );
    assert_eq!(d.verdict, Verdict::Comment);
    assert_eq!(d.blocking, vec!["race".to_owned()]);
    assert_eq!(
        d.assumptions,
        vec!["api-rate".to_owned(), "race".to_owned()]
    );
}

#[test]
fn invalid_finding_ids_are_refused() {
    let bad = [finding("two words", CodeReviewer, Low, Unverified, None)];
    let input = ReviewInput {
        subject: &pr(),
        required_roles: &ALL_ROLES,
        completed_roles: &ALL_ROLES,
        findings: &bad,
        carried: &[],
        unknown_blocks_at: High,
    };
    assert_eq!(decide(&input), Err(ReviewError::InvalidFindingId));
}
