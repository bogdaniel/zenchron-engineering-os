//! Deterministic reconciliation of findings from independent review roles (#1022, #1041).
//!
//! Pure: the host admits findings, verifies evidence receipts against the exact subject and persists everything.
//! This module only decides what the admitted facts mean. No vote and no last writer can clear a confirmed defect.

use std::collections::BTreeMap;

use crate::{ReviewSubject, is_valid_identifier};

/// The independent roles that may report findings.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub enum Role {
    CodeReviewer,
    Refutation,
    IndependentTest,
    Specialist,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Severity {
    Low,
    Medium,
    High,
    Critical,
}

/// What a finding's evidence establishes (#1022). A reviewer's claim is an input, not a machine fact.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Classification {
    /// Reproduced by an independent executor.
    Confirmed,
    /// Established by a checkable static demonstration.
    Proven,
    Unverified,
    ExternalAssumption,
    /// Shown not to hold on this subject, for example a fixed defect that no longer reproduces.
    Disproven,
    NotTested,
    NoCounterexampleFound,
}

/// One admitted report. `id` is the stable finding lineage the host assigns, so the same defect keeps its id across
/// roles, heads and restarts. `evidence` names a receipt the host verified against the current subject.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Finding {
    pub id: String,
    pub role: Role,
    pub severity: Severity,
    pub claimed: Classification,
    pub evidence: Option<String>,
}

/// Facts the host supplies for one decision. `carried` are unresolved findings from earlier heads of the same subject.
#[derive(Clone, Debug)]
pub struct ReviewInput<'a> {
    pub subject: &'a ReviewSubject,
    pub required_roles: &'a [Role],
    pub completed_roles: &'a [Role],
    pub findings: &'a [Finding],
    pub carried: &'a [Finding],
    /// An unverified finding at or above this severity blocks pending investigation (host policy).
    pub unverified_blocks_at: Severity,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Verdict {
    Approve,
    RequestChanges,
    /// Advisory only: the subject cannot be approved, for example a merged revision.
    Comment,
    /// A required role did not complete. Never an approval.
    Inconclusive,
    /// Admitted evidence contradicts itself; a person or new evidence must settle it.
    Escalate,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Decision {
    pub verdict: Verdict,
    pub blocking: Vec<String>,
    pub contradictions: Vec<String>,
    pub missing_roles: Vec<Role>,
    pub assumptions: Vec<String>,
    /// Each reconciled finding id with every role that reported it, so duplicates keep their provenance.
    pub reporters: BTreeMap<String, Vec<Role>>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ReviewError {
    InvalidFindingId,
}

/// The classification the evidence supports. A claim of proof without an admitted receipt is only unverified.
fn effective(finding: &Finding) -> Classification {
    match finding.claimed {
        Classification::Confirmed | Classification::Proven | Classification::Disproven
            if finding.evidence.is_none() =>
        {
            Classification::Unverified
        }
        claimed => claimed,
    }
}

/// Reconciles every admitted finding for the subject into one decision.
pub fn decide(input: &ReviewInput<'_>) -> Result<Decision, ReviewError> {
    let all = input.carried.iter().chain(input.findings);
    if all.clone().any(|f| !is_valid_identifier(&f.id)) {
        return Err(ReviewError::InvalidFindingId);
    }
    let mut groups: BTreeMap<&str, Vec<&Finding>> = BTreeMap::new();
    for finding in input.findings {
        groups.entry(&finding.id).or_default().push(finding);
    }
    // Earlier heads' evidence describes earlier heads, so it never contradicts this head's. A carried finding stays
    // open unless this head disproves it with a receipt; if this head also re-confirms it, that contradiction escalates.
    for finding in input.carried {
        let current = groups
            .get(finding.id.as_str())
            .map(Vec::as_slice)
            .unwrap_or_default();
        if !current
            .iter()
            .any(|f| effective(f) == Classification::Disproven)
        {
            groups.entry(&finding.id).or_default().push(finding);
        }
    }
    let mut decision = Decision {
        verdict: Verdict::Approve,
        blocking: Vec::new(),
        contradictions: Vec::new(),
        missing_roles: missing_roles(input),
        assumptions: Vec::new(),
        reporters: BTreeMap::new(),
    };
    for (id, reports) in &groups {
        classify_group(id, reports, input.unverified_blocks_at, &mut decision);
        let mut roles: Vec<Role> = reports.iter().map(|f| f.role).collect();
        roles.sort();
        roles.dedup();
        decision.reporters.insert((*id).to_owned(), roles);
    }
    decision.verdict = verdict(input.subject, &decision);
    Ok(decision)
}

fn missing_roles(input: &ReviewInput<'_>) -> Vec<Role> {
    let mut missing: Vec<Role> = input
        .required_roles
        .iter()
        .copied()
        .filter(|r| !input.completed_roles.contains(r))
        .collect();
    missing.sort();
    missing.dedup();
    missing
}

fn classify_group(
    id: &str,
    reports: &[&Finding],
    unverified_blocks_at: Severity,
    decision: &mut Decision,
) {
    let has = |class: Classification| reports.iter().any(|f| effective(f) == class);
    let defect_shown = has(Classification::Confirmed) || has(Classification::Proven);
    if defect_shown && has(Classification::Disproven) {
        decision.contradictions.push(id.to_owned());
        return;
    }
    // Evidence that the defect does not hold on this subject resolves every unproven report of it.
    if has(Classification::Disproven) {
        return;
    }
    let severity = reports
        .iter()
        .map(|f| f.severity)
        .max()
        .unwrap_or(Severity::Low);
    let blocks = if defect_shown {
        severity >= Severity::Medium
    } else {
        has(Classification::Unverified) && severity >= unverified_blocks_at
    };
    if blocks {
        decision.blocking.push(id.to_owned());
    } else if has(Classification::ExternalAssumption) {
        decision.assumptions.push(id.to_owned());
    }
}

fn verdict(subject: &ReviewSubject, decision: &Decision) -> Verdict {
    if !decision.blocking.is_empty() {
        return Verdict::RequestChanges;
    }
    if !decision.contradictions.is_empty() {
        return Verdict::Escalate;
    }
    if !decision.missing_roles.is_empty() {
        return Verdict::Inconclusive;
    }
    if !subject.can_be_approved() {
        return Verdict::Comment;
    }
    Verdict::Approve
}
