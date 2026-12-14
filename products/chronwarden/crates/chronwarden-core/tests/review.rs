//! Acceptance tests for #1022 and #1041, derived from their criteria and the #731/#785 regressions.

use chronwarden_core::{
    Classification::{self, *},
    Commit, Decision, Finding, RepositoryId, ReviewError, ReviewInput, ReviewSubject, Revision,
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

fn finding(
    id: &str,
    role: Role,
    severity: Severity,
    claimed: Classification,
    evidence: Option<&str>,
) -> Finding {
    Finding {
        id: id.into(),
        role,
        severity,
        claimed,
        evidence: evidence.map(Into::into),
    }
}

fn run(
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
        unverified_blocks_at: High,
    })
    .unwrap_or_else(|e| unreachable!("{e:?}"))
}

#[test]
fn clean_review_with_every_role_approves() {
    let none = run(
        &pr(),
        &[finding("n1", Refutation, Low, NoCounterexampleFound, None)],
        &[],
        &ALL_ROLES,
    );
    assert_eq!(none.verdict, Verdict::Approve);
}

#[test]
fn a_confirmed_race_blocks_even_when_the_reviewer_approves() {
    let findings = [finding(
        "race",
        Refutation,
        High,
        Confirmed,
        Some("receipt-1"),
    )];
    let d = run(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!(
        (d.verdict, d.blocking),
        (Verdict::RequestChanges, vec!["race".to_owned()])
    );
}

#[test]
fn a_claimed_confirmation_without_a_receipt_is_only_unverified() {
    let medium = [finding("x", CodeReviewer, Medium, Confirmed, None)];
    assert_eq!(
        run(&pr(), &medium, &[], &ALL_ROLES).verdict,
        Verdict::Approve
    );
    let high = [finding("x", CodeReviewer, High, Confirmed, None)];
    assert_eq!(
        run(&pr(), &high, &[], &ALL_ROLES).verdict,
        Verdict::RequestChanges
    );
}

#[test]
fn a_confirmed_cosmetic_issue_does_not_block() {
    let findings = [finding("typo", CodeReviewer, Low, Confirmed, Some("r"))];
    assert_eq!(
        run(&pr(), &findings, &[], &ALL_ROLES).verdict,
        Verdict::Approve
    );
}

#[test]
fn duplicates_collapse_and_keep_every_reporter() {
    let findings = [
        finding("lease", IndependentTest, High, Confirmed, Some("t1")),
        finding("lease", CodeReviewer, High, Unverified, None),
        finding("lease", Refutation, High, Confirmed, Some("r1")),
    ];
    let d = run(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!(d.blocking, vec!["lease".to_owned()]);
    assert_eq!(
        d.reporters["lease"],
        vec![CodeReviewer, Refutation, IndependentTest]
    );
}

#[test]
fn complementary_findings_are_both_acted_on_without_a_false_conflict() {
    // #785: different findings on one unit are not a contradiction.
    let findings = [
        finding("provenance", CodeReviewer, High, Confirmed, Some("a")),
        finding("visibility", Refutation, High, Confirmed, Some("b")),
    ];
    let d = run(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!(
        d.blocking,
        vec!["provenance".to_owned(), "visibility".to_owned()]
    );
    assert!(d.contradictions.is_empty());
}

#[test]
fn contradictory_evidence_escalates_instead_of_voting() {
    // #731: a genuine contradiction asks for a decision, whichever side has more reports.
    let findings = [
        finding("clamp", CodeReviewer, Medium, Confirmed, Some("a")),
        finding("clamp", Refutation, Medium, Disproven, Some("b")),
        finding("clamp", IndependentTest, Medium, Disproven, Some("c")),
    ];
    let d = run(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!(
        (d.verdict, d.contradictions),
        (Verdict::Escalate, vec!["clamp".to_owned()])
    );
}

#[test]
fn a_blocker_is_not_cleared_by_contradiction_elsewhere() {
    let findings = [
        finding("race", Refutation, High, Confirmed, Some("a")),
        finding("clamp", CodeReviewer, Medium, Confirmed, Some("b")),
        finding("clamp", Refutation, Medium, Disproven, Some("c")),
    ];
    assert_eq!(
        run(&pr(), &findings, &[], &ALL_ROLES).verdict,
        Verdict::RequestChanges
    );
}

#[test]
fn a_carried_blocker_survives_a_new_head_until_disproven_with_evidence() {
    let carried = [finding(
        "race",
        Refutation,
        High,
        Confirmed,
        Some("h1-receipt"),
    )];
    assert_eq!(
        run(&pr(), &[], &carried, &ALL_ROLES).verdict,
        Verdict::RequestChanges
    );
    let claimed_fixed = [finding("race", CodeReviewer, High, Disproven, None)];
    assert_eq!(
        run(&pr(), &claimed_fixed, &carried, &ALL_ROLES).verdict,
        Verdict::RequestChanges
    );
    let reverified = [finding(
        "race",
        IndependentTest,
        High,
        Disproven,
        Some("h2-receipt"),
    )];
    assert_eq!(
        run(&pr(), &reverified, &carried, &ALL_ROLES).verdict,
        Verdict::Approve
    );
    let still_reproduces = [
        finding("race", IndependentTest, High, Disproven, Some("h2-a")),
        finding("race", Refutation, High, Confirmed, Some("h2-b")),
    ];
    assert_eq!(
        run(&pr(), &still_reproduces, &carried, &ALL_ROLES).verdict,
        Verdict::Escalate
    );
}

#[test]
fn an_unverified_carried_blocker_is_resolved_by_disproof_on_the_new_head() {
    let carried = [finding("leak", CodeReviewer, Critical, Unverified, None)];
    let reverified = [finding(
        "leak",
        IndependentTest,
        Critical,
        Disproven,
        Some("h2"),
    )];
    assert_eq!(
        run(&pr(), &reverified, &carried, &ALL_ROLES).verdict,
        Verdict::Approve
    );
}

#[test]
fn a_missing_role_is_inconclusive_never_approval() {
    let d = run(&pr(), &[], &[], &[CodeReviewer, IndependentTest]);
    assert_eq!(
        (d.verdict, d.missing_roles),
        (Verdict::Inconclusive, vec![Refutation])
    );
}

#[test]
fn retrospective_review_comments_and_records_assumptions() {
    let findings = [finding(
        "api-rate",
        Refutation,
        Medium,
        ExternalAssumption,
        None,
    )];
    let d = run(
        &subject(SubjectMode::Retrospective),
        &findings,
        &[],
        &ALL_ROLES,
    );
    assert_eq!(
        (d.verdict, d.assumptions),
        (Verdict::Comment, vec!["api-rate".to_owned()])
    );
}

#[test]
fn not_tested_is_not_evidence_of_correctness_but_does_not_block() {
    let findings = [finding("perf", IndependentTest, High, NotTested, None)];
    let d = run(&pr(), &findings, &[], &ALL_ROLES);
    assert_eq!((d.verdict, d.blocking.len()), (Verdict::Approve, 0));
}

#[test]
fn invalid_finding_ids_are_refused() {
    let bad = [finding("two words", CodeReviewer, Low, Unverified, None)];
    let input = ReviewInput {
        subject: &pr(),
        required_roles: &[],
        completed_roles: &[],
        findings: &bad,
        carried: &[],
        unverified_blocks_at: High,
    };
    assert_eq!(decide(&input), Err(ReviewError::InvalidFindingId));
}
