//! The `chronwarden/1` subprocess protocol. The specification is `docs/protocol.md`.
//!
//! One request on stdin, one response on stdout. Every line is `key value`. Any deviation fails closed with a
//! stable error code. Two commands exist: `subject check` and `review decide`.

use std::collections::BTreeMap;
use std::fmt;

use chronwarden_core::{
    Classification, Commit, Decision, Evidence, EvidenceKind, Finding, Observation, RepositoryId,
    ReviewError, ReviewInput, ReviewSubject, Revision, Role, Severity, SubjectError, SubjectMode,
    Verdict, decide, is_valid_identifier,
};

pub const PROTOCOL: &str = "chronwarden/1";
/// Requests larger than this are refused after reading one byte past it. A finding line is under 400 bytes.
pub const MAX_REQUEST_BYTES: usize = 64 * 1024;

const SUBJECT_FIELDS: [&str; 15] = [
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
const DECIDE_FIELDS: [&str; 3] = ["required-roles", "completed-roles", "unknown-blocks-at"];
/// Keys that may repeat, one finding per line: `<id> <role> <severity> <classification> <evidence-kind> <receipt>`.
const FINDING_LISTS: [&str; 2] = ["finding", "carried"];

/// What an accepted request produced.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Accepted {
    Subject { approvable: bool },
    Decision(Decision),
}

/// The protocol's outcome for one request.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Outcome {
    Accepted(Accepted),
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
        match &self.outcome {
            Outcome::Accepted(Accepted::Subject { approvable }) => {
                writeln!(f, "status accepted")?;
                writeln!(f, "approvable {}", if *approvable { "yes" } else { "no" })?;
            }
            Outcome::Accepted(Accepted::Decision(decision)) => write_decision(f, decision)?,
            Outcome::Rejected(code) => writeln!(f, "status rejected\ncode {code}")?,
            Outcome::Error(code) => writeln!(f, "status error\ncode {code}")?,
        }
        writeln!(f, "end")
    }
}

fn write_decision(f: &mut fmt::Formatter<'_>, decision: &Decision) -> fmt::Result {
    writeln!(f, "status accepted")?;
    writeln!(f, "verdict {}", verdict_name(decision.verdict))?;
    for id in &decision.blocking {
        writeln!(f, "blocking {id}")?;
    }
    for id in &decision.contradictions {
        writeln!(f, "contradiction {id}")?;
    }
    for role in &decision.missing_roles {
        writeln!(f, "missing-role {}", role_name(*role))?;
    }
    for id in &decision.assumptions {
        writeln!(f, "assumption {id}")?;
    }
    Ok(())
}

/// The `chronwarden version` handshake: the protocol and the product tree this binary was built from. Release builds
/// set `CHRONWARDEN_PRODUCT_TREE` to `git rev-parse <commit>:products/chronwarden`; any other build reports
/// `unknown`, which a host verifying a distributed binary refuses.
pub fn version() -> String {
    let tree = option_env!("CHRONWARDEN_PRODUCT_TREE")
        .filter(|tree| Commit::parse(tree).is_ok())
        .unwrap_or("unknown");
    format!("{PROTOCOL}\nproduct-tree {tree}\nend\n")
}

/// Evaluates one `subject check` request. It never panics, whatever the input.
pub fn check_subject(input: &[u8]) -> Response {
    respond(input, &[], |request| {
        let subject = subject(&request.fields)?;
        Ok(Accepted::Subject {
            approvable: subject.can_be_approved(),
        })
    })
}

/// Evaluates one `review decide` request: a current subject plus admitted findings. It never panics.
pub fn decide_review(input: &[u8]) -> Response {
    respond(input, &DECIDE_FIELDS, |request| {
        let subject = subject(&request.fields)?;
        let required_roles = roles(required(&request.fields, "required-roles")?)?;
        let completed_roles = roles(required(&request.fields, "completed-roles")?)?;
        let findings = request.list("finding")?;
        let carried = request.list("carried")?;
        let decision = decide(&ReviewInput {
            subject: &subject,
            required_roles: &required_roles,
            completed_roles: &completed_roles,
            findings: &findings,
            carried: &carried,
            unknown_blocks_at: severity(required(&request.fields, "unknown-blocks-at")?)?,
        })
        .map_err(|error| match error {
            ReviewError::InvalidFindingId => Failure::Protocol("invalid-finding"),
            ReviewError::NoRequiredRoles => Failure::Protocol("no-required-roles"),
        })?;
        Ok(Accepted::Decision(decision))
    })
}

fn respond(
    input: &[u8],
    extra_fields: &[&str],
    evaluate: impl FnOnce(&Request<'_>) -> Result<Accepted, Failure>,
) -> Response {
    let error = |code| Response {
        request: None,
        outcome: Outcome::Error(code),
    };
    let request = match parse(input, extra_fields) {
        Ok(request) => request,
        Err(code) => return error(code),
    };
    let id = match request.fields.get("request") {
        // "-" marks an unvalidated request in responses, so it cannot be a real id.
        Some(id) if is_valid_identifier(id) && *id != "-" => (*id).to_owned(),
        Some(_) => return error("invalid-request-id"),
        None => return error("missing-field"),
    };
    let outcome = match evaluate(&request) {
        Ok(accepted) => Outcome::Accepted(accepted),
        Err(Failure::Protocol(code)) => Outcome::Error(code),
        Err(Failure::Subject(error)) => Outcome::Rejected(error.code()),
    };
    Response {
        request: Some(id),
        outcome,
    }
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

struct Request<'a> {
    fields: Fields<'a>,
    lists: Vec<(&'a str, &'a str)>,
}

impl Request<'_> {
    fn list(&self, key: &str) -> Result<Vec<Finding>, Failure> {
        self.lists
            .iter()
            .filter(|(k, _)| *k == key)
            .map(|(_, value)| finding(value))
            .collect()
    }
}

fn parse<'a>(input: &'a [u8], extra_fields: &[&str]) -> Result<Request<'a>, &'static str> {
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
    let lists_allowed = !extra_fields.is_empty();
    let mut request = Request {
        fields: Fields::new(),
        lists: Vec::new(),
    };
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
        if lists_allowed && FINDING_LISTS.contains(&key) {
            request.lists.push((key, value));
            continue;
        }
        if !SUBJECT_FIELDS.contains(&key) && !extra_fields.contains(&key) {
            return Err("unknown-field");
        }
        if value.is_empty() || value.contains(char::is_whitespace) {
            return Err("malformed");
        }
        if request.fields.insert(key, value).is_some() {
            return Err("duplicate-field");
        }
    }
    // "end" must be terminated by its newline and nothing may follow it, so a truncated stream is never complete.
    match (lines.next(), lines.next()) {
        (Some(""), None) => {}
        (None, _) => return Err("missing-end"),
        _ => return Err("trailing-data"),
    }
    Ok(request)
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

/// Builds the subject and fails unless it is valid and still current.
fn subject(fields: &Fields<'_>) -> Result<ReviewSubject, Failure> {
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
    Ok(subject)
}

const ROLES: [(&str, Role); 4] = [
    ("code-reviewer", Role::CodeReviewer),
    ("refutation", Role::Refutation),
    ("independent-test", Role::IndependentTest),
    ("specialist", Role::Specialist),
];

fn role(text: &str) -> Result<Role, Failure> {
    ROLES
        .iter()
        .find(|(name, _)| *name == text)
        .map(|(_, role)| *role)
        .ok_or(Failure::Protocol("invalid-field"))
}

fn role_name(role: Role) -> &'static str {
    ROLES
        .iter()
        .find(|(_, r)| *r == role)
        .map_or("unknown", |(name, _)| name)
}

/// A comma-separated role list; `-` is the empty list.
fn roles(text: &str) -> Result<Vec<Role>, Failure> {
    if text == "-" {
        return Ok(Vec::new());
    }
    text.split(',').map(role).collect()
}

fn severity(text: &str) -> Result<Severity, Failure> {
    match text {
        "low" => Ok(Severity::Low),
        "medium" => Ok(Severity::Medium),
        "high" => Ok(Severity::High),
        "critical" => Ok(Severity::Critical),
        _ => Err(Failure::Protocol("invalid-field")),
    }
}

fn classification(text: &str) -> Result<Classification, Failure> {
    match text {
        "confirmed" => Ok(Classification::Confirmed),
        "proven" => Ok(Classification::Proven),
        "unverified" => Ok(Classification::Unverified),
        "external-assumption" => Ok(Classification::ExternalAssumption),
        "disproven" => Ok(Classification::Disproven),
        "not-tested" => Ok(Classification::NotTested),
        "no-counterexample-found" => Ok(Classification::NoCounterexampleFound),
        _ => Err(Failure::Protocol("invalid-field")),
    }
}

/// `<kind> <receipt>`: both `-`, or a kind and a receipt token.
fn evidence(kind: &str, receipt: &str) -> Result<Option<Evidence>, Failure> {
    let kind = match (kind, receipt) {
        ("-", "-") => return Ok(None),
        (_, "-") => return Err(Failure::Protocol("invalid-finding")),
        ("execution", _) => EvidenceKind::IndependentExecution,
        ("static-proof", _) => EvidenceKind::StaticProof,
        _ => return Err(Failure::Protocol("invalid-finding")),
    };
    if !is_valid_identifier(receipt) {
        return Err(Failure::Protocol("invalid-finding"));
    }
    Ok(Some(Evidence {
        receipt: receipt.to_owned(),
        kind,
    }))
}

fn finding(value: &str) -> Result<Finding, Failure> {
    let invalid = |_| Failure::Protocol("invalid-finding");
    let tokens: Vec<&str> = value.split(' ').collect();
    let [id, role_text, severity_text, class, kind, receipt] = tokens[..] else {
        return Err(Failure::Protocol("invalid-finding"));
    };
    // "-" means "none" elsewhere in the protocol, so it cannot name a finding.
    if id == "-" {
        return Err(Failure::Protocol("invalid-finding"));
    }
    Ok(Finding {
        id: id.to_owned(),
        role: role(role_text).map_err(invalid)?,
        severity: severity(severity_text).map_err(invalid)?,
        claimed: classification(class).map_err(invalid)?,
        evidence: evidence(kind, receipt)?,
    })
}

fn verdict_name(verdict: Verdict) -> &'static str {
    match verdict {
        Verdict::Approve => "approve",
        Verdict::RequestChanges => "request-changes",
        Verdict::Comment => "comment",
        Verdict::Inconclusive => "inconclusive",
        Verdict::Escalate => "escalate",
    }
}
