//! Golden protocol fixtures shared with the Go host (`internal/chronwarden`). Both sides must agree on every file.

use std::fs;
use std::path::Path;

use chronwarden_api::{MAX_REQUEST_BYTES, Outcome, Response, check_subject, decide_review};

fn check_directory(name: &str, command: fn(&[u8]) -> Response) -> usize {
    let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../fixtures")
        .join(name);
    let mut checked = 0;
    for entry in fs::read_dir(&dir).unwrap_or_else(|e| unreachable!("{}: {e}", dir.display())) {
        let path = entry.unwrap_or_else(|e| unreachable!("{e}")).path();
        if path.extension().is_none_or(|ext| ext != "request") {
            continue;
        }
        let request = fs::read(&path).unwrap_or_else(|e| unreachable!("{e}"));
        let expected = fs::read_to_string(path.with_extension("response"))
            .unwrap_or_else(|e| unreachable!("{e}"));
        assert_eq!(
            command(&request).to_string(),
            expected,
            "{}",
            path.display()
        );
        checked += 1;
    }
    checked
}

#[test]
fn every_subject_check_fixture_produces_its_golden_response() {
    let checked = check_directory("protocol", check_subject);
    assert!(checked >= 23, "only {checked} fixtures found");
}

#[test]
fn every_review_decide_fixture_produces_its_golden_response() {
    let checked = check_directory("review-decide", decide_review);
    assert!(checked >= 12, "only {checked} fixtures found");
}

#[test]
fn subject_check_refuses_review_fields() {
    let request = fs::read(
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../fixtures/review-decide/clean-approve.request"),
    )
    .unwrap_or_else(|e| unreachable!("{e}"));
    assert_eq!(
        check_subject(&request).outcome,
        Outcome::Error("unknown-field")
    );
}

#[test]
fn oversized_and_non_utf8_requests_fail_closed() {
    for command in [check_subject, decide_review] {
        let oversized = vec![b'a'; MAX_REQUEST_BYTES + 1];
        assert_eq!(command(&oversized).outcome, Outcome::Error("too-large"));
        assert_eq!(
            command(b"chronwarden/1\n\xff\nend\n").outcome,
            Outcome::Error("not-utf8")
        );
        assert_eq!(command(b"").outcome, Outcome::Error("malformed"));
    }
}
