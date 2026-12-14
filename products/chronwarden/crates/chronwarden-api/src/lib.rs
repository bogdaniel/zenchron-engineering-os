//! The `chronwarden/1` subprocess protocol. The specification is `docs/protocol.md`.
//!
//! One request on stdin, one response on stdout. Every line is `key value`, and values are single tokens. Any
//! deviation fails closed with a stable error code.

use std::collections::BTreeMap;
use std::fmt;

use chronwarden_core::{
    Commit, Observation, RepositoryId, ReviewSubject, Revision, SubjectError, SubjectMode,
    is_valid_identifier,
};

pub const PROTOCOL: &str = "chronwarden/1";
/// Requests larger than this are refused after reading one byte past it. A valid request is under 1 KiB.
pub const MAX_REQUEST_BYTES: usize = 16 * 1024;

const FIELDS: [&str; 15] = [
    "request",
    "repository",
    "target",
    "mode",
    "pull-request",
    "run",
    "run-head",
    "head",
    "base",
    "merge-base",
    "tree",
    "observed-repository",
    "observed-target",
    "observed-head",
    "observed-base",
];

/// The protocol's outcome for one request.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Outcome {
    /// The subject is valid and current.
    Accepted { approvable: bool },
    /// The request was well formed, but the subject is invalid or not current.
    Rejected(&'static str),
    /// The request itself is malformed. The host has a bug or is incompatible.
    Error(&'static str),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Response {
    /// Echoed only once it has been validated; otherwise the response carries `-`.
    pub request: Option<String>,
    pub outcome: Outcome,
}

impl fmt::Display for Response {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        writeln!(f, "{PROTOCOL}")?;
        writeln!(f, "request {}", self.request.as_deref().unwrap_or("-"))?;
        match self.outcome {
            Outcome::Accepted { approvable } => {
                writeln!(f, "status accepted")?;
                writeln!(f, "approvable {}", if approvable { "yes" } else { "no" })?;
            }
            Outcome::Rejected(code) => writeln!(f, "status rejected\ncode {code}")?,
            Outcome::Error(code) => writeln!(f, "status error\ncode {code}")?,
        }
        writeln!(f, "end")
    }
}

/// Evaluates one `subject check` request. It never panics, whatever the input.
pub fn check_subject(input: &[u8]) -> Response {
    let fields = match parse(input) {
        Ok(fields) => fields,
        Err(code) => {
            return Response {
                request: None,
                outcome: Outcome::Error(code),
            };
        }
    };
    let request = match fields.get("request") {
        // "-" marks an unvalidated request in responses, so it cannot be a real id.
        Some(id) if is_valid_identifier(id) && *id != "-" => Some((*id).to_owned()),
        Some(_) => {
            return Response {
                request: None,
                outcome: Outcome::Error("invalid-request-id"),
            };
        }
        None => {
            return Response {
                request: None,
                outcome: Outcome::Error("missing-field"),
            };
        }
    };
    let outcome = match evaluate(&fields) {
        Ok(approvable) => Outcome::Accepted { approvable },
        Err(Failure::Protocol(code)) => Outcome::Error(code),
        Err(Failure::Subject(error)) => Outcome::Rejected(error.code()),
    };
    Response { request, outcome }
}

enum Failure {
    Protocol(&'static str),
    Subject(SubjectError),
}

impl From<SubjectError> for Failure {
    fn from(error: SubjectError) -> Self {
        Self::Subject(error)
    }
}

type Fields<'a> = BTreeMap<&'a str, &'a str>;

fn parse(input: &[u8]) -> Result<Fields<'_>, &'static str> {
    if input.len() > MAX_REQUEST_BYTES {
        return Err("too-large");
    }
    let text = std::str::from_utf8(input).map_err(|_| "not-utf8")?;
    let mut lines = text.split('\n');
    match lines.next() {
        Some(PROTOCOL) => {}
        Some(line)
            if line.strip_prefix("chronwarden/").is_some_and(|version| {
                !version.is_empty() && version.bytes().all(|b| b.is_ascii_digit())
            }) =>
        {
            return Err("unsupported-version");
        }
        _ => return Err("malformed"),
    }
    let mut fields = Fields::new();
    loop {
        let line = lines.next().ok_or("missing-end")?;
        // The empty piece after the request's final newline: input ended without "end".
        if line.is_empty() && lines.clone().next().is_none() {
            return Err("missing-end");
        }
        if line == "end" {
            break;
        }
        let (key, value) = line.split_once(' ').ok_or("malformed")?;
        if !FIELDS.contains(&key) {
            return Err("unknown-field");
        }
        if value.is_empty() || value.contains(char::is_whitespace) {
            return Err("malformed");
        }
        if fields.insert(key, value).is_some() {
            return Err("duplicate-field");
        }
    }
    // Only the newline that terminates "end" may follow.
    if !matches!((lines.next(), lines.next()), (Some(""), None) | (None, _)) {
        return Err("trailing-data");
    }
    Ok(fields)
}

fn required<'a>(fields: &Fields<'a>, key: &str) -> Result<&'a str, Failure> {
    fields
        .get(key)
        .copied()
        .ok_or(Failure::Protocol("missing-field"))
}

fn forbid(fields: &Fields<'_>, keys: &[&str]) -> Result<(), Failure> {
    if keys.iter().any(|key| fields.contains_key(key)) {
        return Err(Failure::Protocol("unexpected-field"));
    }
    Ok(())
}

fn commit(fields: &Fields<'_>, key: &str) -> Result<Commit, Failure> {
    Ok(Commit::parse(required(fields, key)?)?)
}

/// Canonical decimal only: no sign and no leading zero, so one number has one encoding.
fn pull_request_number(text: &str) -> Result<u64, Failure> {
    let canonical =
        text.bytes().all(|b| b.is_ascii_digit()) && !(text.len() > 1 && text.starts_with('0'));
    if !canonical {
        return Err(Failure::Protocol("invalid-field"));
    }
    text.parse().map_err(|_| Failure::Protocol("invalid-field"))
}

fn evaluate(fields: &Fields<'_>) -> Result<bool, Failure> {
    let mode = match required(fields, "mode")? {
        "delivery" => {
            forbid(fields, &["pull-request"])?;
            SubjectMode::Delivery {
                run: required(fields, "run")?.to_owned(),
                run_head: commit(fields, "run-head")?,
            }
        }
        "standalone" => {
            forbid(fields, &["run", "run-head"])?;
            let number = pull_request_number(required(fields, "pull-request")?)?;
            SubjectMode::StandalonePullRequest { number }
        }
        "retrospective" => {
            forbid(fields, &["pull-request", "run", "run-head"])?;
            SubjectMode::Retrospective
        }
        _ => return Err(Failure::Protocol("invalid-field")),
    };
    let revision = Revision {
        head: commit(fields, "head")?,
        base: commit(fields, "base")?,
        merge_base: commit(fields, "merge-base")?,
        tree: commit(fields, "tree")?,
    };
    let subject = ReviewSubject::new(
        RepositoryId::parse(required(fields, "repository")?)?,
        required(fields, "target")?,
        revision,
        mode,
    )?;
    subject.check_current(&Observation {
        repository: RepositoryId::parse(required(fields, "observed-repository")?)?,
        target: required(fields, "observed-target")?.to_owned(),
        head: commit(fields, "observed-head")?,
        base: commit(fields, "observed-base")?,
    })?;
    Ok(subject.can_be_approved())
}
