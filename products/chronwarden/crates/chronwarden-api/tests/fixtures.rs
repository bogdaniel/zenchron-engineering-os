//! Golden protocol fixtures shared with the Go host (`internal/chronwarden`). Both sides must agree on every file.

use std::fs;
use std::path::Path;

use chronwarden_api::{MAX_REQUEST_BYTES, Outcome, check_subject};

#[test]
fn every_fixture_produces_its_golden_response() {
    let dir = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../fixtures/protocol");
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
            check_subject(&request).to_string(),
            expected,
            "{}",
            path.display()
        );
        checked += 1;
    }
    assert!(checked >= 17, "only {checked} fixtures found");
}

#[test]
fn oversized_and_non_utf8_requests_fail_closed() {
    let oversized = vec![b'a'; MAX_REQUEST_BYTES + 1];
    assert_eq!(
        check_subject(&oversized).outcome,
        Outcome::Error("too-large")
    );
    assert_eq!(
        check_subject(b"chronwarden/1\n\xff\nend\n").outcome,
        Outcome::Error("not-utf8")
    );
    assert_eq!(check_subject(b"").outcome, Outcome::Error("malformed"));
}
