//! Chronwarden core: validated review subjects (partial #1013 A02: repository, head, base, tree and provenance mode;
//! merge base, target, integration subject and workflow/policy versions are not modelled yet).
//!
//! A subject names exactly what is reviewed. The host resolves it from GitHub or a WorkGraph; this crate only decides
//! whether the supplied facts form a truthful, current subject. It performs no I/O.

mod subject;

pub use subject::{
    Commit, Observation, RepositoryId, ReviewSubject, SubjectError, SubjectMode,
    is_valid_identifier,
};
