//! Chronwarden core: validated review subjects. Partial #1013 A02: repository, target, head, base, merge base, tree
//! and provenance mode (//! integration subject and workflow/policy versions are not modelled yet).
//!
//! A subject names exactly what is reviewed. The host resolves it from GitHub or a WorkGraph; this crate only decides
//! whether the supplied facts form a truthful, current subject. It performs no I/O.

mod review;
mod subject;

pub use review::{
    Classification, Decision, Evidence, EvidenceKind, Finding, ReviewError, ReviewInput, Role,
    Severity, Verdict, decide,
};
pub use subject::{
    Commit, Observation, RepositoryId, ReviewSubject, Revision, SubjectError, SubjectMode,
    is_valid_identifier,
};
