// Package workerapi is the single home of the wire contract between the control plane and local workers.
package workerapi

import "regexp"

const (
	// ProtocolVersion identifies the control-plane/worker contract recorded in managed releases.
	ProtocolVersion = 1

	// FeatureAdmitCommit is advertised by workers that apply AgentRunCommand.AdmitCommit (#723).
	FeatureAdmitCommit = "admit_commit"
	// FeaturePublishBranch is advertised by workers that push to AgentRunCommand.PublishBranch (#988).
	FeaturePublishBranch = "publish_branch"
	// FeatureIndependentExecution is advertised by workers that run a frozen protected oracle and upload its raw output
	// (#1023). The host derives the executor class from it; no request field names a class.
	FeatureIndependentExecution = "independent_execution"

	ProviderCodex  = "codex-cli"
	ProviderClaude = "claude-code"

	// MaxJSONRequestBodySize is the largest JSON request body accepted by the control plane.
	MaxJSONRequestBodySize = 1 << 20

	AgentRunResultAlreadyAccepted = "agent run result was already accepted"

	agentRunBranchPrefix = "zenchron/agent-run/"

	MaxProgressEvents   = 50
	MaxEventMessageSize = 1000

	// ResultFence labels the fenced block in an agent's final message that carries its typed result.
	ResultFence = "zenchron-result"
	// MaxResultSize bounds one typed result. A plan of several units with full instructions needs most of it.
	// ponytail: results are stored on the run record, so 200 runs of 48 KiB stay under the 16 MiB snapshot;
	// move results to per-run files, like diffs, if either limit has to grow.
	MaxResultSize  = 48 << 10
	MaxMergeInputs = 8
)

// Verification outcomes reported by the worker. An empty value means verification did not run.
const (
	VerificationPassed        = "passed"
	VerificationFailed        = "failed"
	VerificationNotConfigured = "not_configured"
)

// Termination reasons explain why an execution attempt ended, independent of the run status.
const (
	TerminationCompleted    = "completed"
	TerminationProviderExit = "provider_exit"
	// TerminationProviderUnavailable ends an attempt the provider refused for its own readiness (usage limit, rate
	// limit, sign-in): no implementation was judged, so the attempt is not charged to the run (#73).
	TerminationProviderUnavailable = "provider_unavailable"
	TerminationWallClock           = "wall_clock_timeout"
	TerminationInactivity          = "inactivity_timeout"
	TerminationToolTimeout         = "tool_timeout"
	TerminationCancelled           = "cancelled"
	TerminationLeaseLost           = "lease_lost"
	TerminationVerification        = "verification_failed"
	TerminationWorkerError         = "worker_error"
	// TerminationMergeConflict ends an integration run whose inputs could not be combined.
	TerminationMergeConflict = "merge_conflict"
)

// IsCLIProvider reports whether an agent profile provider runs through a locally installed coding CLI.
func IsCLIProvider(provider string) bool {
	return provider == ProviderCodex || provider == ProviderClaude
}

// nativeProviderPattern is the id of a native harness endpoint an operator declares in worker.json (#256 K6).
var nativeProviderPattern = regexp.MustCompile(`^local:[a-z0-9][a-z0-9-]{0,39}$`)

// IsNativeProvider reports whether a provider id names a native harness endpoint, such as "local:coder".
func IsNativeProvider(provider string) bool { return nativeProviderPattern.MatchString(provider) }

// ExecutableProvider reports whether some worker kind can execute a profile with this provider: a coding CLI or a
// native harness endpoint. Whether one is installed, ready and capable for a role is the worker's report, not this.
func ExecutableProvider(provider string) bool {
	return IsCLIProvider(provider) || IsNativeProvider(provider)
}

// AgentRunBranch is the only branch a run may create, commit to, and push.
func AgentRunBranch(runID string) string {
	return agentRunBranchPrefix + runID
}

// IsAgentRunBranch reports whether branch is some run's branch: the only kind a delivery may be pushed to.
func IsAgentRunBranch(branch string) bool {
	return agentRunBranchPattern.MatchString(branch)
}

var agentRunBranchPattern = regexp.MustCompile("^" + regexp.QuoteMeta(agentRunBranchPrefix) + "[0-9a-f]{32}$")

func ValidTerminationReason(reason string) bool {
	switch reason {
	case "", TerminationCompleted, TerminationProviderExit, TerminationWallClock, TerminationInactivity,
		TerminationToolTimeout, TerminationCancelled, TerminationLeaseLost, TerminationVerification,
		TerminationWorkerError, TerminationMergeConflict, TerminationProviderUnavailable:
		return true
	default:
		return false
	}
}

func ValidVerification(status string) bool {
	return status == "" || status == VerificationPassed || status == VerificationFailed ||
		status == VerificationNotConfigured
}

func ValidEventKind(kind string) bool {
	switch kind {
	case "status", "message", "tool", "verification", "usage", "error":
		return true
	default:
		return false
	}
}

type ProviderStatus struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Ready   bool   `json:"ready"`
	// Reason says why an installed provider is not ready, for example a failed sandbox self-test. At most
	// MaxProviderReasonSize bytes on one line: the control plane refuses a heartbeat that carries a longer one.
	Reason string `json:"reason,omitempty"`
	// SandboxedCommands reports that the provider can run repository commands, such as tests, inside
	// its sandbox on this worker. Without it the provider edits files but cannot execute anything.
	SandboxedCommands bool `json:"sandboxed_commands"`
	// NoFileEdits reports that the provider cannot change repository files on this worker, for example a native
	// endpoint the operator did not declare tool-capable (#256 K6). Absent means it can, as every coding CLI does, so
	// an older worker's report keeps its meaning. A model being available is not the capability to implement.
	NoFileEdits bool `json:"no_file_edits,omitempty"`
}

type Project struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Branch string `json:"branch"`
	Remote string `json:"git_remote,omitempty"`
	// Head is the checkout's current commit.
	Head string `json:"head,omitempty"`
	// Verification is "configured" or "missing": whether this worker has verify commands for the repository (#703).
	// Empty means an older worker that does not say.
	Verification string `json:"verification,omitempty"`
	// VerificationEnvironments are the environments this worker can verify the repository in (#873):
	// host_confined and isolated_vm. Absent (null) means an older worker that does not say; an empty list means this
	// worker can verify the repository nowhere, so it is not omitted.
	VerificationEnvironments []string `json:"verification_environments"`
	// VerificationRequirements are what this worker's operator-declared verify groups for the repository need (#873),
	// so the control plane can refuse an unmeetable policy before dispatch. A candidate's own declaration is known
	// only at its commit and is still enforced at verification.
	VerificationRequirements []string `json:"verification_requirements,omitempty"`
}

const (
	VerificationSetupConfigured = "configured"
	VerificationSetupMissing    = "missing"
)

type Heartbeat struct {
	Name            string           `json:"name"`
	Projects        []Project        `json:"projects"`
	Providers       []ProviderStatus `json:"providers,omitempty"`
	ProtocolVersion int              `json:"protocol_version,omitempty"`
	ReleaseRevision string           `json:"release_revision,omitempty"`
	// Features lists additive command fields this worker honors, so a command needing one is never handed to an
	// older worker that would silently ignore it.
	Features []string `json:"features,omitempty"`
	// CloneResults reports clone commands that finished since the last heartbeat.
	CloneResults []CloneResult `json:"clone_results,omitempty"`
	// DeletionResults reports checkout deletions that finished since the last heartbeat.
	DeletionResults []DeletionResult `json:"deletion_results,omitempty"`
}

const (
	SkippedProjectRepositoryNotGranted = "repository_not_granted"
	SkippedProjectRegisteredElsewhere  = "project_id_registered_by_another_worker"
)

type SkippedProject struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type HeartbeatReply struct {
	SkippedProjects []SkippedProject `json:"skipped_projects,omitempty"`
	// Clones asks the worker to clone repositories the owner created for new products (#540).
	Clones []CloneCommand `json:"clones,omitempty"`
	// Deletions asks the worker to delete local checkouts of removed products the owner confirmed (#540).
	Deletions []DeletionCommand `json:"deletions,omitempty"`
}

// DeletionCommand names the confirmed checkout to delete: the folder <projects root>/<Name> with this project ID,
// origin, and HEAD. The worker refuses if any of them changed, or if deleting would lose Git work.
type DeletionCommand struct {
	DeletionID string `json:"deletion_id"`
	AttemptID  string `json:"attempt_id"`
	ProjectID  string `json:"project_id"`
	Name       string `json:"name"`
	Remote     string `json:"remote"`
	Head       string `json:"head"`
}

// DeletionResult reports one deletion attempt: an empty Error means the checkout is gone.
type DeletionResult struct {
	DeletionID string `json:"deletion_id"`
	AttemptID  string `json:"attempt_id"`
	Error      string `json:"error,omitempty"`
}

// CloneCommand names a GitHub repository to clone into the worker's projects root as <Name>.
type CloneCommand struct {
	RequestID string `json:"request_id"`
	// AttemptID identifies this dispatch; the result must carry it so a late result of an older attempt is ignored.
	AttemptID string `json:"attempt_id"`
	Owner     string `json:"owner"`
	Name      string `json:"name"`
}

// CloneResult reports one finished clone: the new checkout's project ID and commit, or why it failed.
type CloneResult struct {
	RequestID string `json:"request_id"`
	AttemptID string `json:"attempt_id"`
	ProjectID string `json:"project_id,omitempty"`
	Head      string `json:"head,omitempty"`
	Error     string `json:"error,omitempty"`
}

// MaxCloneResults bounds the clone results one heartbeat may carry.
const MaxCloneResults = 16

type AgentProfile struct {
	Provider     string        `json:"provider"`
	Model        string        `json:"model"`
	SystemPrompt string        `json:"system_prompt"`
	GoalPrompt   string        `json:"goal_prompt"`
	Tools        []string      `json:"tools"`
	Persona      *AgentPersona `json:"persona,omitempty"`
}

type AgentPersona struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Role                 string   `json:"role"`
	Responsibilities     []string `json:"responsibilities"`
	Instructions         string   `json:"instructions"`
	Behavior             string   `json:"behavior"`
	ReviewSpecialization string   `json:"review_specialization"`
	Version              int      `json:"version"`
}

// MaxProviderReasonSize is the longest provider reason the control plane accepts in a heartbeat.
const MaxProviderReasonSize = 100

// MaxRunErrorSize is the longest failure message the control plane accepts in a run result.
const MaxRunErrorSize = 255

type AgentRunCommand struct {
	ID                 string       `json:"id"`
	ProjectID          string       `json:"project_id"`
	Branch             string       `json:"branch"`
	BaseBranch         string       `json:"base_branch"`
	Prompt             string       `json:"prompt"`
	Profile            AgentProfile `json:"profile"`
	Attempts           int          `json:"attempts"`
	PublishPullRequest bool         `json:"publish_pull_request,omitempty"`
	// VerifySource asks the worker only to verify the base branch against origin and report its commit as
	// base_commit; no provider runs and no worktree is created. Plan approval waits for it.
	VerifySource bool `json:"verify_source,omitempty"`
	// StartCommit, when set, is the WorkGraph's pinned base: the run branch starts from exactly this commit.
	StartCommit string `json:"start_commit,omitempty"`
	// AdmitCommit, when set, is a finished candidate whose changes the worker applies to a fresh run branch before the
	// agent starts (#723); conflicting files keep their conflict markers for the agent to resolve.
	AdmitCommit string `json:"admit_commit,omitempty"`
	// Repository, when set, is the GitHub repository this run belongs to; its base must be verified against it.
	Repository string `json:"repository,omitempty"`
	// PublishCommit, when set, is the only commit this attempt may push: the reviewed candidate.
	PublishCommit string `json:"publish_commit,omitempty"`
	// PublishBranch, when set, is the run branch of the pull request a WorkGraph already published (#988): the
	// candidate is pushed there, never forced, so a remediation round updates the reviewed pull request.
	PublishBranch string `json:"publish_branch,omitempty"`
	// VerificationPreference is the policy's request for this run's verification environment (#873): auto,
	// host_confined or isolated_vm. The worker honors it within its own configuration and never falls back.
	VerificationPreference string `json:"verification_preference,omitempty"`
	// PublishOnly pushes the previously completed candidate without re-running its agent or integration.
	PublishOnly bool `json:"publish_only,omitempty"`
	// Merge makes this an integration run: the worker combines these local branches in order instead of
	// starting a provider. Each branch must still point at the commit named here.
	Merge []MergeInput `json:"merge,omitempty"`
	// BuildOn, on a provider run, are the accepted upstream candidates the run builds on: the worker merges them, in
	// order and exactly as named, into the run branch before the provider starts. A conflict stops the run.
	BuildOn []MergeInput `json:"build_on,omitempty"`
}

// MergeInput is one admitted candidate an integration run combines.
type MergeInput struct {
	Branch string `json:"branch"`
	Commit string `json:"commit"`
}

// MergeResult is what the worker observed while combining branches. It is the typed result of an
// integration run, under the key "integration".
type MergeResult struct {
	Merged []MergeInput `json:"merged,omitempty"`
	// Stale lists branches that no longer point at the commit the control plane admitted.
	Stale []string `json:"stale,omitempty"`
	// ConflictBranch is the first branch that could not be merged, with the files in conflict.
	ConflictBranch string   `json:"conflict_branch,omitempty"`
	ConflictFiles  []string `json:"conflict_files,omitempty"`
}

// Usage carries only what the provider reported. CostUSD is nil when the provider reports no cost.
type Usage struct {
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	// CachedInputTokens is the part of InputTokens the provider served from its prompt cache (#276); nil when the
	// provider did not report it, which is unknown, not zero.
	CachedInputTokens *int64 `json:"cached_input_tokens,omitempty"`
	// CacheWriteInputTokens is the part of InputTokens the provider wrote to its prompt cache, billed at its own rate by
	// API providers (#256 K0); nil when the provider did not report it.
	CacheWriteInputTokens *int64 `json:"cache_write_input_tokens,omitempty"`
}

// ValidUsage reports whether reported counts are possible: none negative, and the cached and cache-write parts within
// the input they belong to.
func (usage Usage) ValidUsage() bool {
	cached, written := int64(0), int64(0)
	if usage.CachedInputTokens != nil {
		cached = *usage.CachedInputTokens
	}
	if usage.CacheWriteInputTokens != nil {
		written = *usage.CacheWriteInputTokens
	}
	// Compared by subtraction so huge counts cannot overflow past the check.
	return usage.InputTokens >= 0 && usage.OutputTokens >= 0 && (usage.CostUSD == nil || *usage.CostUSD >= 0) &&
		cached >= 0 && written >= 0 && cached <= usage.InputTokens && written <= usage.InputTokens-cached
}

type AgentRunResult struct {
	Status            string  `json:"status"`
	Output            string  `json:"output,omitempty"`
	Error             string  `json:"error,omitempty"`
	Attempts          int     `json:"attempts"`
	BaseCommit        string  `json:"base_commit,omitempty"`
	CommitSHA         string  `json:"commit_sha,omitempty"`
	CommitTreeSHA     string  `json:"commit_tree_sha,omitempty"`
	Diff              *string `json:"diff,omitempty"`
	DiffTruncated     bool    `json:"diff_truncated,omitempty"`
	BranchPushed      bool    `json:"branch_pushed,omitempty"`
	BranchPushFailed  bool    `json:"branch_push_failed,omitempty"`
	ProviderVersion   string  `json:"provider_version,omitempty"`
	TerminationReason string  `json:"termination_reason,omitempty"`
	Verification      string  `json:"verification,omitempty"`
	Usage             *Usage  `json:"usage,omitempty"`
	// Result is the typed result of the attempt as JSON: the block an agent ended its final message with,
	// or what the worker observed in an integration run. The control plane validates it.
	Result string `json:"result,omitempty"`
	// VerificationEnvironment is where the attempt's verification ran, when it ran any (#873).
	VerificationEnvironment *VerificationEnvironment `json:"verification_environment,omitempty"`
	// Phases is the measured wall time of the attempt's phases on the worker (#276).
	Phases []AttemptPhase `json:"phases,omitempty"`
}

type AgentRunEvent struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// AgentRunProgress renews the attempt lease and carries any new events. An empty batch is a heartbeat.
type AgentRunProgress struct {
	Attempts int             `json:"attempts"`
	Events   []AgentRunEvent `json:"events,omitempty"`
}

type AgentRunProgressReply struct {
	CancelRequested bool `json:"cancel_requested"`
}

// ExecutionOutput is what a worker uploads for one frozen execution expectation: the process output it captured and the
// per-test results it observed. The host binds everything else (subject, check, oracle, lineage, class) from the
// expectation it froze before dispatch, so none of those fields exist here.
type ExecutionOutput struct {
	Output   []byte                 `json:"output"`
	Manifest []ExecutionTestOutcome `json:"manifest"`
	// NotTestedReason says why a run that executed nothing was not run, from the closed set below. Empty on an executed
	// run. The host accepts it only when every required test is skipped; it is a label, never evidence of a result.
	NotTestedReason string `json:"not_tested_reason,omitempty"`
}

// ExecutionTestOutcome is one discovered test and its status: passed, failed or skipped.
type ExecutionTestOutcome struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
