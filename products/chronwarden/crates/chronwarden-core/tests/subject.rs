//! Acceptance tests for #1013: derived from its criteria, through the public API only.

use chronwarden_core::{
    Commit, Observation, RepositoryId, ReviewSubject, Revision, SubjectError, SubjectMode,
};

fn commit(c: char) -> Commit {
    Commit::parse(&c.to_string().repeat(40)).unwrap_or_else(|e| unreachable!("fixture commit: {e}"))
}

fn repo(id: &str) -> RepositoryId {
    RepositoryId::parse(id).unwrap_or_else(|e| unreachable!("fixture repository: {e}"))
}

fn revision() -> Revision {
    Revision {
        head: commit('a'),
        base: commit('b'),
        merge_base: commit('9'),
        tree: commit('c'),
    }
}

fn subject(mode: SubjectMode) -> Result<ReviewSubject, SubjectError> {
    ReviewSubject::new(repo("123"), "main", revision(), mode)
}

fn standalone() -> ReviewSubject {
    subject(SubjectMode::StandalonePullRequest { number: 7 })
        .unwrap_or_else(|e| unreachable!("{e}"))
}

fn current() -> Observation {
    Observation {
        repository: repo("123"),
        target: "main".into(),
        head: commit('a'),
        base: commit('b'),
    }
}

#[test]
fn commit_must_be_full_lowercase_hex() {
    for bad in [
        "",
        "abc1234",
        &"a".repeat(39),
        &"a".repeat(41),
        &"A".repeat(40),
        &"g".repeat(40),
    ] {
        assert_eq!(
            Commit::parse(bad),
            Err(SubjectError::InvalidCommit),
            "{bad:?}"
        );
    }
    assert_eq!(commit('0').to_string(), "0".repeat(40));
}

#[test]
fn repository_id_is_bounded_and_visible() {
    for bad in ["", "a b", "x\n", &"r".repeat(201)] {
        assert_eq!(
            RepositoryId::parse(bad),
            Err(SubjectError::InvalidRepositoryId),
            "{bad:?}"
        );
    }
    assert!(RepositoryId::parse(&"r".repeat(200)).is_ok());
}

#[test]
fn target_branch_is_bounded_and_visible() {
    for bad in ["", "release 1", &"t".repeat(201)] {
        let got = ReviewSubject::new(repo("123"), bad, revision(), SubjectMode::Retrospective);
        assert_eq!(got, Err(SubjectError::InvalidTarget), "{bad:?}");
    }
}

#[test]
fn delivery_requires_the_run_to_have_produced_the_head() {
    let false_producer = subject(SubjectMode::Delivery {
        run: "run-1".into(),
        run_head: commit('d'),
    });
    assert_eq!(false_producer, Err(SubjectError::ProducerMismatch));
    for bad in [String::new(), "   ".into(), "r".repeat(201)] {
        let unnamed = subject(SubjectMode::Delivery {
            run: bad,
            run_head: commit('a'),
        });
        assert_eq!(unnamed, Err(SubjectError::InvalidRunId));
    }
    let delivery = subject(SubjectMode::Delivery {
        run: "r".repeat(200),
        run_head: commit('a'),
    });
    assert!(delivery.is_ok_and(|s| s.can_be_approved()));
}

#[test]
fn standalone_pull_request_needs_no_run_but_a_real_number() {
    assert_eq!(
        subject(SubjectMode::StandalonePullRequest { number: 0 }),
        Err(SubjectError::ZeroPullRequestNumber)
    );
    assert!(standalone().can_be_approved());
}

#[test]
fn retrospective_revision_is_never_approvable() {
    let retro = subject(SubjectMode::Retrospective);
    assert!(retro.is_ok_and(|s| !s.can_be_approved()));
}

#[test]
fn current_check_accepts_only_the_exact_observed_subject() {
    assert_eq!(standalone().check_current(&current()), Ok(()));
}

#[test]
fn current_check_rejects_wrong_repository_first() {
    let observed = Observation {
        repository: repo("124"),
        head: commit('e'),
        base: commit('f'),
        ..current()
    };
    assert_eq!(
        standalone().check_current(&observed),
        Err(SubjectError::WrongRepository)
    );
}

#[test]
fn current_check_rejects_a_moved_head_base_or_target() {
    let moved_head = Observation {
        head: commit('e'),
        ..current()
    };
    let moved_base = Observation {
        base: commit('f'),
        ..current()
    };
    let retargeted = Observation {
        target: "release".into(),
        ..current()
    };
    for observed in [moved_head, moved_base, retargeted] {
        assert_eq!(
            standalone().check_current(&observed),
            Err(SubjectError::Stale),
            "{observed:?}"
        );
    }
}

#[test]
fn subject_keeps_each_fact_in_its_role() {
    let s = subject(SubjectMode::Retrospective).unwrap_or_else(|e| unreachable!("{e}"));
    assert_eq!(s.revision(), revision());
    assert_eq!(s.target(), "main");
    assert_eq!(s.mode(), &SubjectMode::Retrospective);
}
