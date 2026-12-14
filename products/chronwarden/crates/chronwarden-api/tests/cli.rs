//! The real `chronwarden` binary: exit codes, unsupported commands and stdin bounds.

use std::io::Write;
use std::process::{Command, Output, Stdio};

fn run(args: &[&str], stdin: &[u8]) -> Output {
    let mut child = Command::new(env!("CARGO_BIN_EXE_chronwarden"))
        .args(args)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .unwrap_or_else(|e| unreachable!("spawn: {e}"));
    if let Some(mut input) = child.stdin.take() {
        // The binary may stop reading early (oversized input); a broken pipe is expected then.
        let _ = input.write_all(stdin);
    }
    child
        .wait_with_output()
        .unwrap_or_else(|e| unreachable!("wait: {e}"))
}

fn fixture(name: &str) -> Vec<u8> {
    let path = format!(
        "{}/../../fixtures/protocol/{name}",
        env!("CARGO_MANIFEST_DIR")
    );
    std::fs::read(&path).unwrap_or_else(|e| unreachable!("{path}: {e}"))
}

#[test]
fn accepted_rejected_and_error_have_distinct_exit_codes() {
    let accepted = run(
        &["subject", "check"],
        &fixture("standalone-accepted.request"),
    );
    assert_eq!(accepted.status.code(), Some(0));
    assert_eq!(accepted.stdout, fixture("standalone-accepted.response"));
    let rejected = run(&["subject", "check"], &fixture("stale-head.request"));
    assert_eq!(rejected.status.code(), Some(1));
    let error = run(&["subject", "check"], &fixture("unknown-field.request"));
    assert_eq!(error.status.code(), Some(2));
}

#[test]
fn unsupported_commands_fail_without_output() {
    for args in [
        &[][..],
        &["review"],
        &["review", "check"],
        &["subject"],
        &["subject", "check", "extra"],
    ] {
        let out = run(args, b"");
        assert_eq!(out.status.code(), Some(2), "{args:?}");
        assert!(out.stdout.is_empty(), "{args:?}");
    }
}

#[test]
fn oversized_stdin_is_refused() {
    let out = run(&["subject", "check"], &vec![b'x'; 1 << 20]);
    assert_eq!(out.status.code(), Some(2));
    assert!(String::from_utf8_lossy(&out.stdout).contains("code too-large"));
}

#[test]
fn review_decide_runs_through_the_binary() {
    let path = format!(
        "{}/../../fixtures/review-decide/confirmed-race-blocks",
        env!("CARGO_MANIFEST_DIR")
    );
    let read =
        |ext: &str| std::fs::read(format!("{path}.{ext}")).unwrap_or_else(|e| unreachable!("{e}"));
    let out = run(&["review", "decide"], &read("request"));
    assert_eq!((out.status.code(), out.stdout), (Some(0), read("response")));
}

#[test]
fn version_reports_the_protocol_and_the_embedded_product_tree() {
    let output = run(&["version"], b"");
    assert!(output.status.success(), "{output:?}");
    let text = String::from_utf8(output.stdout).unwrap_or_else(|e| unreachable!("{e}"));
    let tree = option_env!("CHRONWARDEN_PRODUCT_TREE").unwrap_or("unknown");
    assert_eq!(text, format!("chronwarden/1\nproduct-tree {tree}\nend\n"));
    assert!(!run(&["version", "extra"], b"").status.success());
}
