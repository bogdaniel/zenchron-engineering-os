//! Systematic framing and malformed-input checks over every accepted golden request. A golden example shows one
//! input works; these show that no nearby corruption of a valid request is accepted, that the parser never panics,
//! and that every response is framed the same way.

use std::fs;
use std::path::Path;

use chronwarden_api::{Outcome, Response, check_subject, decide_review};

type Command = fn(&[u8]) -> Response;

/// The accepted requests of both fixture directories, with the command that accepts them.
fn accepted_requests() -> Vec<(String, Vec<u8>, Command)> {
    let mut accepted = Vec::new();
    for (directory, command) in [
        ("protocol", check_subject as Command),
        ("review-decide", decide_review as Command),
    ] {
        let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../fixtures")
            .join(directory);
        for entry in fs::read_dir(&dir).unwrap_or_else(|e| unreachable!("{}: {e}", dir.display())) {
            let path = entry.unwrap_or_else(|e| unreachable!("{e}")).path();
            if path.extension().is_none_or(|ext| ext != "request") {
                continue;
            }
            let request = fs::read(&path).unwrap_or_else(|e| unreachable!("{e}"));
            if matches!(command(&request).outcome, Outcome::Accepted(_)) {
                accepted.push((path.display().to_string(), request, command));
            }
        }
    }
    assert!(
        accepted.len() >= 8,
        "only {} accepted fixtures",
        accepted.len()
    );
    accepted
}

/// Every response, whatever the input, is the version line, a request line, a known status, its body and "end".
fn assert_framed(response: &Response, original_id: &str, context: &str) {
    let text = response.to_string();
    let lines: Vec<&str> = text.split('\n').collect();
    assert!(
        lines.len() >= 5
            && lines[0] == "chronwarden/1"
            && lines[lines.len() - 2] == "end"
            && lines[lines.len() - 1].is_empty(),
        "{context}: badly framed response {text:?}"
    );
    let echoed = lines[1]
        .strip_prefix("request ")
        .unwrap_or_else(|| unreachable!("{context}: {text:?}"));
    assert!(
        echoed == original_id || echoed == "-",
        "{context}: echoed {echoed:?}"
    );
    assert!(
        matches!(
            lines[2],
            "status accepted" | "status rejected" | "status error"
        ),
        "{context}: {text:?}"
    );
}

fn request_id(request: &[u8]) -> String {
    let text = String::from_utf8_lossy(request);
    let id = text.lines().find_map(|line| line.strip_prefix("request "));
    id.unwrap_or_else(|| unreachable!("fixture without a request id"))
        .to_owned()
}

fn refuse(command: Command, input: &[u8], id: &str, context: &str) {
    let response = command(input);
    assert_framed(&response, id, context);
    assert!(
        !matches!(response.outcome, Outcome::Accepted(_)),
        "{context}: corrupted request accepted: {:?}",
        String::from_utf8_lossy(input)
    );
}

#[test]
fn every_truncation_of_an_accepted_request_is_refused() {
    for (name, request, command) in accepted_requests() {
        let id = request_id(&request);
        for length in 0..request.len() {
            refuse(
                command,
                &request[..length],
                &id,
                &format!("{name} cut at {length}"),
            );
        }
    }
}

#[test]
fn hostile_bytes_anywhere_in_an_accepted_request_are_refused() {
    let hostile: [&[u8]; 12] = [
        b"\0",
        b"\r",
        b"\t",
        b" ",
        b"\x7f",
        b"\x1b",
        "\u{e9}".as_bytes(),
        "\u{feff}".as_bytes(),
        "\u{a0}".as_bytes(),
        "\u{2028}".as_bytes(),
        b"\xff",
        b"\n",
    ];
    for (name, request, command) in accepted_requests() {
        let id = request_id(&request);
        for offset in 0..=request.len() {
            for bytes in hostile {
                let mut corrupted = request[..offset].to_vec();
                corrupted.extend_from_slice(bytes);
                corrupted.extend_from_slice(&request[offset..]);
                refuse(
                    command,
                    &corrupted,
                    &id,
                    &format!("{name} with {bytes:?} at {offset}"),
                );
            }
        }
    }
}

#[test]
fn dropping_or_repeating_a_single_valued_line_is_refused() {
    for (name, request, command) in accepted_requests() {
        let id = request_id(&request);
        let text = String::from_utf8(request).unwrap_or_else(|e| unreachable!("{e}"));
        let lines: Vec<&str> = text.lines().collect();
        for (index, line) in lines.iter().enumerate() {
            // A finding line may legitimately be absent or listed twice.
            if line.starts_with("finding ") || line.starts_with("carried ") {
                continue;
            }
            let mut dropped = lines.clone();
            dropped.remove(index);
            refuse(
                command,
                (dropped.join("\n") + "\n").as_bytes(),
                &id,
                &format!("{name} without {line:?}"),
            );
            let mut repeated = lines.clone();
            repeated.insert(index, line);
            refuse(
                command,
                (repeated.join("\n") + "\n").as_bytes(),
                &id,
                &format!("{name} with {line:?} twice"),
            );
        }
    }
}

#[test]
fn only_the_exact_version_line_is_spoken() {
    for (name, request, command) in accepted_requests() {
        let id = request_id(&request);
        let body = &request["chronwarden/1".len()..];
        for (version, code) in [
            ("chronwarden/0", "unsupported-version"),
            ("chronwarden/2", "unsupported-version"),
            ("chronwarden/10", "unsupported-version"),
            ("chronwarden/01", "unsupported-version"),
            ("Chronwarden/1", "malformed"),
            ("chronwarden/1 ", "malformed"),
            ("chronwarden/", "malformed"),
            ("chronwarden/1.0", "malformed"),
            ("", "malformed"),
        ] {
            let input = [version.as_bytes(), body].concat();
            let response = command(&input);
            assert_framed(&response, &id, name.as_str());
            assert_eq!(
                response.outcome,
                Outcome::Error(code),
                "{name} as {version:?}"
            );
            assert_eq!(
                response.request, None,
                "{name} as {version:?} echoed an unvalidated id"
            );
        }
    }
}

/// Field order and role-list order are not part of the meaning: the spec does not fix them, so a reordered request is
/// the same request. Pinned here so a change to that rule is deliberate.
#[test]
fn reordered_fields_and_roles_are_the_same_request() {
    for (name, request, command) in accepted_requests() {
        let text = String::from_utf8(request.clone()).unwrap_or_else(|e| unreachable!("{e}"));
        let lines: Vec<&str> = text.lines().collect();
        let mut fields = lines[1..lines.len() - 1].to_vec();
        fields.reverse();
        let reversed = [vec![lines[0]], fields, vec!["end"]].concat().join("\n") + "\n";
        assert_eq!(
            command(reversed.as_bytes()),
            command(&request),
            "{name} reversed"
        );
        let reordered_roles: String = text
            .lines()
            .map(|line| match line.strip_prefix("required-roles ") {
                Some(roles) if roles != "-" => {
                    let mut roles: Vec<&str> = roles.split(',').collect();
                    roles.reverse();
                    format!("required-roles {}\n", roles.join(","))
                }
                _ => format!("{line}\n"),
            })
            .collect();
        assert_eq!(
            command(reordered_roles.as_bytes()),
            command(&request),
            "{name} roles reversed"
        );
    }
}
