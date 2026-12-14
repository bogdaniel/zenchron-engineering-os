use std::fmt;

const COMMIT_LEN: usize = 40;
const MAX_ID_LEN: usize = 200;

/// A full lowercase 40-character Git object id. Abbreviations are refused: a subject must be exact.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub struct Commit([u8; COMMIT_LEN]);

impl Commit {
    /// Parses a full commit or tree id.
    ///
    /// ```
    /// use chronwarden_core::Commit;
    /// assert!(Commit::parse(&"a".repeat(40)).is_ok());
    /// assert!(Commit::parse("abc1234").is_err());
    /// ```
    pub fn parse(text: &str) -> Result<Self, SubjectError> {
        let bytes: [u8; COMMIT_LEN] = text
            .as_bytes()
            .try_into()
            .map_err(|_| SubjectError::InvalidCommit)?;
        if !bytes.iter().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f')) {
            return Err(SubjectError::InvalidCommit);
        }
        Ok(Self(bytes))
    }
}

impl fmt::Display for Commit {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        // Only ASCII hex digits are ever stored, so the bytes are valid UTF-8.
        f.write_str(std::str::from_utf8(&self.0).map_err(|_| fmt::Error)?)
    }
}

/// The host's stable repository identity (for GitHub, the numeric repository id), never a mutable owner/name.
#[derive(Clone, Debug, PartialEq, Eq, Hash)]
pub struct RepositoryId(String);

impl RepositoryId {
    pub fn parse(text: &str) -> Result<Self, SubjectError> {
        if !is_valid_identifier(text) {
            return Err(SubjectError::InvalidRepositoryId);
        }
        Ok(Self(text.to_owned()))
    }
}

/// Why a subject exists. Each mode is truthful about provenance: only a delivery has a producing run.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum SubjectMode {
    /// A Zenchron delivery. The host verified that `run` produced `run_head`.
    Delivery { run: String, run_head: Commit },
    /// An open pull request with no originating run (manual, external agent, dependency update).
    StandalonePullRequest { number: u64 },
    /// An already-merged revision. It can yield findings, never an approval.
    Retrospective,
}

/// An exact, validated review subject.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ReviewSubject {
    repository: RepositoryId,
    target: String,
    revision: Revision,
    mode: SubjectMode,
}

/// The exact commits under review. `base` is the target branch tip the review is against; `merge_base` is their common
/// ancestor as the host computed it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Revision {
    pub head: Commit,
    pub base: Commit,
    pub merge_base: Commit,
    pub tree: Commit,
}

/// What the host currently observes for the subject's repository, read just before the subject is used.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Observation {
    pub repository: RepositoryId,
    pub target: String,
    pub head: Commit,
    pub base: Commit,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SubjectError {
    InvalidCommit,
    InvalidRepositoryId,
    InvalidTarget,
    /// The delivery run id is empty, too long or contains non-visible characters.
    InvalidRunId,
    ZeroPullRequestNumber,
    /// The producing run's recorded head differs from the subject head: the run did not produce this candidate.
    ProducerMismatch,
    WrongRepository,
    /// The head, base or target branch changed after the subject was resolved.
    Stale,
}

impl fmt::Display for SubjectError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::InvalidCommit => "commit must be a full 40-character lowercase hex id",
            Self::InvalidRepositoryId => "repository id must be 1-200 visible ASCII characters",
            Self::InvalidTarget => "target branch must be 1-200 visible ASCII characters",
            Self::InvalidRunId => "delivery run id must be 1-200 visible ASCII characters",
            Self::ZeroPullRequestNumber => "pull request number must be positive",
            Self::ProducerMismatch => "producing run did not produce the subject head",
            Self::WrongRepository => "observation is for a different repository",
            Self::Stale => "subject head, base or target is no longer current",
        })
    }
}

impl SubjectError {
    /// Stable wire code for this error. Codes are part of the protocol and never change meaning.
    pub fn code(self) -> &'static str {
        match self {
            Self::InvalidCommit => "invalid-commit",
            Self::InvalidRepositoryId => "invalid-repository-id",
            Self::InvalidTarget => "invalid-target",
            Self::InvalidRunId => "invalid-run-id",
            Self::ZeroPullRequestNumber => "zero-pull-request-number",
            Self::ProducerMismatch => "producer-mismatch",
            Self::WrongRepository => "wrong-repository",
            Self::Stale => "stale",
        }
    }
}

impl std::error::Error for SubjectError {}

/// The shared identifier rule: 1-200 visible ASCII characters, no whitespace.
pub fn is_valid_identifier(text: &str) -> bool {
    !text.is_empty() && text.len() <= MAX_ID_LEN && text.bytes().all(|b| b.is_ascii_graphic())
}

impl ReviewSubject {
    /// `target` is the branch the change merges into (for example `main`).
    pub fn new(
        repository: RepositoryId,
        target: &str,
        revision: Revision,
        mode: SubjectMode,
    ) -> Result<Self, SubjectError> {
        if !is_valid_identifier(target) {
            return Err(SubjectError::InvalidTarget);
        }
        match &mode {
            SubjectMode::Delivery { run, .. } if !is_valid_identifier(run) => {
                return Err(SubjectError::InvalidRunId);
            }
            SubjectMode::Delivery { run_head, .. } if *run_head != revision.head => {
                return Err(SubjectError::ProducerMismatch);
            }
            SubjectMode::StandalonePullRequest { number: 0 } => {
                return Err(SubjectError::ZeroPullRequestNumber);
            }
            _ => {}
        }
        Ok(Self {
            repository,
            target: target.to_owned(),
            revision,
            mode,
        })
    }

    /// Fails closed unless the observation is for this repository and still targets the same branch at this exact
    /// head and base. A retargeted pull request is stale.
    pub fn check_current(&self, observed: &Observation) -> Result<(), SubjectError> {
        if observed.repository != self.repository {
            return Err(SubjectError::WrongRepository);
        }
        let moved = observed.head != self.revision.head || observed.base != self.revision.base;
        if moved || observed.target != self.target {
            return Err(SubjectError::Stale);
        }
        Ok(())
    }

    /// Only a live candidate may be approved; a merged revision is reviewed for findings only.
    pub fn can_be_approved(&self) -> bool {
        !matches!(self.mode, SubjectMode::Retrospective)
    }

    pub fn revision(&self) -> Revision {
        self.revision
    }

    pub fn target(&self) -> &str {
        &self.target
    }

    pub fn mode(&self) -> &SubjectMode {
        &self.mode
    }
}
