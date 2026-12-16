package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	agentRunLease       = 3 * time.Minute
	maxAgentRunAttempts = 3
	// maxInfrastructureInterruptions bounds the claims a run may lose to its provider or worker without them counting
	// as implementation attempts (#73).
	maxInfrastructureInterruptions = 3
	maxAgentRunDiffSize            = 128 << 10
	maxAgentRunStateFileSize       = 64 << 20
	maxIssueContextSize            = 12_000
	runAdmissionPausedMessage      = "run admission is paused for a managed release transition"
)

// Publication outcomes are separate from the run status and from verification.
const (
	publicationPublished         = "published"
	publicationPushFailed        = "push_failed"
	publicationPullRequestFailed = "pull_request_failed"
	publicationNoChanges         = "no_changes"
	publicationAwaitingAuthority = "awaiting_authorization"
)

// ponytail: 64 MiB run-state ceiling; externalize large run fields before increasing run or field limits.

type agentRun struct {
	ID                        string                     `json:"id"`
	AgentID                   string                     `json:"agent_id"`
	AgentName                 string                     `json:"agent_name"`
	ProjectID                 string                     `json:"project_id"`
	ProjectName               string                     `json:"project_name"`
	Branch                    string                     `json:"branch"`
	BaseBranch                string                     `json:"base_branch,omitempty"`
	CommitSHA                 string                     `json:"commit_sha,omitempty"`
	CommitTreeSHA             string                     `json:"commit_tree_sha,omitempty"`
	DiffAttempt               int                        `json:"diff_attempt,omitempty"`
	DiffAvailable             bool                       `json:"diff_available,omitempty"`
	DiffTruncated             bool                       `json:"diff_truncated,omitempty"`
	CanRequestChanges         bool                       `json:"can_request_changes,omitempty"`
	PullRequestEnabled        bool                       `json:"pull_request_enabled,omitempty"`
	PublishOnly               bool                       `json:"publish_only,omitempty"`
	PullRequestURL            string                     `json:"pull_request_url,omitempty"`
	PullRequestNumber         int                        `json:"pull_request_number,omitempty"`
	PullRequestError          string                     `json:"pull_request_error,omitempty"`
	BranchPushed              bool                       `json:"branch_pushed,omitempty"`
	PublicationAuthorizations []publicationAuthorization `json:"publication_authorizations,omitempty"`
	Repository                string                     `json:"repository,omitempty"`
	IssueNumber               int                        `json:"issue_number,omitempty"`
	// BatchID groups the runs one issue-batch request created (#268); the run store is the batch's durable record.
	BatchID      string `json:"batch_id,omitempty"`
	IssueTitle   string `json:"issue_title,omitempty"`
	IssueURL     string `json:"issue_url,omitempty"`
	IssueContext string `json:"issue_context,omitempty"`
	BaseCommit   string `json:"base_commit,omitempty"`
	// SourceCheckFor binds a source check to the plan it verifies: objective, revision and plan hash.
	SourceCheckFor string `json:"source_check_for,omitempty"`
	// VerifySource marks a plan-approval source check: the worker verifies BaseBranch against origin only.
	VerifySource bool `json:"verify_source,omitempty"`
	// StartCommit is the WorkGraph's pinned base this run must start from; empty starts from BaseBranch.
	StartCommit string `json:"start_commit,omitempty"`
	// AdmitCommit is the finished candidate whose changes this run starts with (#723).
	AdmitCommit       string `json:"admit_commit,omitempty"`
	Provider          string `json:"provider,omitempty"`
	ProviderVersion   string `json:"provider_version,omitempty"`
	TerminationReason string `json:"termination_reason,omitempty"`
	Verification      string `json:"verification,omitempty"`
	Publication       string `json:"publication,omitempty"`
	// Evidence records checks of the exact candidate beyond verification, such as browser checks (#705).
	Evidence []runEvidence `json:"evidence,omitempty"`
	// MergeAudit records a merge Zenchron performed: by a delegate (#632) or by the signed-in operator (#721).
	MergeAudit       *mergeRecord      `json:"merge_audit,omitempty"`
	Usage            *workerapi.Usage  `json:"usage,omitempty"`
	AttemptLog       []agentRunAttempt `json:"attempt_log,omitempty"`
	ImportedReviewID int64             `json:"imported_review_id,omitempty"`
	// CreatedBy is the GitHub login that started the run under an access policy.
	CreatedBy string `json:"created_by,omitempty"`
	// Checks and GitHubReviews are what GitHub webhooks reported for the published commit and pull request.
	Checks                []runCheck             `json:"checks,omitempty"`
	GitHubReviews         []runReview            `json:"github_reviews,omitempty"`
	PendingReviewComments []pendingReviewComment `json:"pending_review_comments,omitempty"`
	ReviewCommentEvents   []reviewCommentEvent   `json:"review_comment_events,omitempty"`
	WorkerID              string                 `json:"worker_id"`
	WorkerName            string                 `json:"worker_name"`
	Prompt                string                 `json:"prompt"`
	Output                string                 `json:"output,omitempty"`
	Error                 string                 `json:"error,omitempty"`
	Status                string                 `json:"status"`
	CancelRequested       bool                   `json:"cancel_requested,omitempty"`
	Attempts              int                    `json:"attempts"`
	// InfrastructureInterruptions counts claims lost to provider unavailability or an expired worker lease; they are
	// included in Attempts but never in implementationAttempts.
	InfrastructureInterruptions int `json:"infrastructure_interruptions,omitempty"`
	// VerificationPreference is the verification policy's request for this run, frozen when the run is created (at
	// its first claim for runs queued before that rule) with the policy revision and the reason, so later policy
	// changes never alter work already queued (#873).
	VerificationPreference     string    `json:"verification_preference,omitempty"`
	VerificationPolicyRevision int       `json:"verification_policy_revision,omitempty"`
	VerificationPolicyReason   string    `json:"verification_policy_reason,omitempty"`
	CreatedAt                  time.Time `json:"created_at"`
	UpdatedAt                  time.Time `json:"updated_at"`
	LeaseUntil                 time.Time `json:"-"`
	// Publishing is set between a pushed result and GitHub's answer about the pull request. It is not
	// persisted: after a restart an unanswered publication is a failed one that can be retried.
	Publishing     bool              `json:"-"`
	Profile        *agentProfile     `json:"profile,omitempty"`
	ReviewComments []agentRunComment `json:"review_comments,omitempty"`
	// GraphID and UnitKey name the WorkUnit this run executes; both are empty for a run started directly.
	GraphID string `json:"graph_id,omitempty"`
	UnitKey string `json:"unit_key,omitempty"`
	// ObjectivePlanner runs are claimable only after a durable objective plan links their ID.
	ObjectivePlanner bool `json:"objective_planner,omitempty"`
	// ReviewRecovery marks the one automatic same-assignment retry allowed after an invocation failure.
	ReviewRecovery bool `json:"review_recovery,omitempty"`
	// Merge makes this an integration run that combines admitted candidates instead of starting a provider.
	Merge []workerapi.MergeInput `json:"merge,omitempty"`
	// DeliveryRunID and DeliveryHead are the delivery this integration continues (#988), kept apart from the candidate:
	// the run that opened the WorkGraph's pull request, and the commit that pull request showed when this run began.
	DeliveryRunID string `json:"delivery_run_id,omitempty"`
	DeliveryHead  string `json:"delivery_head,omitempty"`
	// BuildOn are the accepted upstream candidates a producer's run starts from, combined in this order.
	BuildOn []workerapi.MergeInput `json:"build_on,omitempty"`
	// Result is the typed result reported by attempt ResultAttempt; the WorkGraph admits it.
	Result        string `json:"result,omitempty"`
	ResultAttempt int    `json:"result_attempt,omitempty"`
}

// maxStoredPrompt bounds the task text stored with a run.
const maxStoredPrompt = 5000

type agentRunStore struct {
	mu sync.Mutex
	// reviewCommentMu serializes inline-comment ledger and WorkGraph writes across this run store.
	reviewCommentMu sync.Mutex
	items           map[string]agentRun
	// persistedBytes is the size of the last saved state.
	persistedBytes int64
	// archiveDir holds settled runs moved out of live state (#744); archived indexes them by run to WorkGraph, and
	// archive holds them in memory when the store has no path.
	archiveDir                      string
	archived                        map[string]archivedRun
	archive                         map[string]agentRun
	diffs                           map[string]string
	path                            string
	diffDir                         string
	eventDir                        string
	events                          map[string][]agentRunEvent
	independentExecutionReceiptPath string
	// oracles holds the independently finalized test artifacts protected execution runs (#1040).
	oracles                      *oracleStore
	independentExecutionReceipts map[string]admittedExecutionReceipt
	frozenExecutionExpectations  map[string]frozenExecutionExpectation
	pendingExecutionExpectations map[string]pendingExecutionExpectation
	capturedExecutionArtifacts   map[string]capturedExecutionArtifact
	registry                     *workerRegistry
	agents                       *agentProfileStore
	// webhookSecret authenticates GitHub deliveries; empty disables the webhook endpoint.
	webhookSecret []byte
	deliveries    *webhookDeliveries
	// graphs advances WorkGraphs from run outcomes; nil when no orchestration store is wired.
	graphs *workGraphStore
	// stories supplies the context of story discovery runs; nil when no story store is wired.
	stories  *storyStore
	quiesced bool
	// escapedDefects are append-only records of defects found after delivery (#815), stored beside the state file.
	escapedDefects []escapedDefect
	// beforeEvidenceCommit runs in recordEvidence after the early checks and before the locks the write needs; nil in
	// production. It exists so a test can replace the graph's integration run in exactly that window (#1025).
	beforeEvidenceCommit func()
}

// agentRunAttempt records one claim of a run by a worker and how that attempt ended.
type agentRunAttempt struct {
	Attempt           int        `json:"attempt"`
	WorkerID          string     `json:"worker_id"`
	StartedAt         time.Time  `json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
	Status            string     `json:"status,omitempty"`
	TerminationReason string     `json:"termination_reason,omitempty"`
	CommitSHA         string     `json:"commit_sha,omitempty"`
	// ContextDigest and ContextBytes identify the context Zenchron sent for this attempt (#276): the SHA-256 and size of
	// the task prompt and agent profile as serialized in the command. Equal digests mean identical context.
	// Measured apart from provider-reported tokens, which also count what the provider reads on its own.
	ContextDigest string `json:"context_digest,omitempty"`
	ContextBytes  int    `json:"context_bytes,omitempty"`
	// ContextPackDigest addresses the ContextPack the attempt received; ContextPackReused says its knowledge sections
	// were served from a pack compiled for identical inputs (#819).
	ContextPackDigest string `json:"context_pack_digest,omitempty"`
	ContextPackReused bool   `json:"context_pack_reused,omitempty"`
	// Phases is the worker-measured wall time of the attempt's phases (#276).
	Phases []workerapi.AttemptPhase `json:"phases,omitempty"`
	// VerificationEnvironment is where the attempt's verification ran, as its worker reported it (#873).
	VerificationEnvironment *workerapi.VerificationEnvironment `json:"verification_environment,omitempty"`
	// Usage is what the provider reported for this attempt alone (#276). The run's Usage is only its latest attempt's.
	Usage *workerapi.Usage `json:"usage,omitempty"`
}

// publicAgentRun removes the fields that are only needed to build the worker command.
func publicAgentRun(item agentRun) agentRun {
	// Readers take usage as the run's cost, so it is the total over every attempt; attempt_log keeps each one (#947).
	item.Usage = item.totalUsage()
	item.Profile, item.IssueContext, item.Result, item.PublishOnly, item.PendingReviewComments = nil, "", "", false, nil
	item.ReviewCommentEvents = nil
	return item
}

// update applies one validated change to a run and persists it, or leaves the run untouched.
func (store *agentRunStore) update(runID string, change func(item *agentRun) (int, string)) (agentRun, int, string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	previous, exists := store.items[runID]
	if _, archived := store.archived[runID]; !exists && archived {
		return agentRun{}, http.StatusConflict, "the run is settled and archived; it can no longer change"
	}
	if !exists {
		return agentRun{}, http.StatusNotFound, "agent run not found"
	}
	item := previous
	item.AttemptLog = slices.Clone(previous.AttemptLog)
	item.PublicationAuthorizations = slices.Clone(previous.PublicationAuthorizations)
	if status, message := change(&item); status != 0 {
		return agentRun{}, status, message
	}
	store.items[runID] = item
	if err := store.persistLocked(); err != nil {
		store.items[runID] = previous
		return agentRun{}, http.StatusInternalServerError, "could not persist agent run"
	}
	return item, 0, ""
}

// closeAttempt records how the current attempt ended.
// implementationAttempts are the claims charged to the run's attempt budget.
func (item agentRun) implementationAttempts() int {
	return item.Attempts - item.InfrastructureInterruptions
}

// interruptedByInfrastructure requeues a run whose claim ended for a reason outside its implementation, without
// charging its attempt budget, while the interruption bound allows. It reports whether it did.
func (item *agentRun) interruptedByInfrastructure() bool {
	if item.InfrastructureInterruptions >= maxInfrastructureInterruptions {
		return false
	}
	item.InfrastructureInterruptions++
	item.requeue()
	return true
}

func (item *agentRun) closeAttempt(now time.Time, status, reason string) {
	if len(item.AttemptLog) == 0 || item.AttemptLog[len(item.AttemptLog)-1].FinishedAt != nil {
		return
	}
	last := &item.AttemptLog[len(item.AttemptLog)-1]
	last.FinishedAt, last.Status, last.TerminationReason, last.CommitSHA = &now, status, reason, item.CommitSHA
}

func newAgentRunStore(registry *workerRegistry, agents *agentProfileStore) *agentRunStore {
	// An invalid secret is reported at startup; here it only leaves the endpoint disabled.
	secret, _ := loadWebhookSecret()
	return &agentRunStore{items: make(map[string]agentRun), diffs: make(map[string]string),
		events: make(map[string][]agentRunEvent), independentExecutionReceipts: make(map[string]admittedExecutionReceipt),
		frozenExecutionExpectations:  make(map[string]frozenExecutionExpectation),
		pendingExecutionExpectations: make(map[string]pendingExecutionExpectation),
		capturedExecutionArtifacts:   make(map[string]capturedExecutionArtifact),
		oracles:                      newOracleStore(),
		registry:                     registry, agents: agents,
		webhookSecret: secret, deliveries: &webhookDeliveries{}}
}

func openAgentRunStore(path string, registry *workerRegistry, agents *agentProfileStore) (*agentRunStore, error) {
	store := newAgentRunStore(registry, agents)
	store.path = path
	store.diffDir = path + ".diffs"
	store.eventDir = path + ".events"
	store.independentExecutionReceiptPath = path + ".execution-receipts"
	store.archiveDir = path + ".archive"
	if err := store.openArchiveLocked(); err != nil {
		return nil, err
	}
	if err := store.openEscapedDefectsLocked(); err != nil {
		return nil, err
	}
	if err := store.openIndependentExecutionReceipts(); err != nil {
		return nil, err
	}
	var oracleErr error
	if store.oracles, oracleErr = openOracleStore(path + ".oracles"); oracleErr != nil {
		return nil, oracleErr
	}
	var err error
	if store.deliveries, err = openWebhookDeliveries(path + ".deliveries"); err != nil {
		return nil, err
	}
	var state struct {
		Version int                 `json:"version"`
		Items   map[string]agentRun `json:"items"`
	}
	exists, err := loadStateFileWithLimit(path, &state, maxAgentRunStateFileSize)
	if info, statErr := os.Stat(path); statErr == nil {
		store.persistedBytes = info.Size()
	}
	if err != nil {
		return nil, fmt.Errorf("load agent runs: %w", err)
	}
	if !exists {
		if err := store.validateIndependentExecutionReceiptLinks(); err != nil {
			return nil, err
		}
		return store, nil
	}
	if state.Version != stateFileVersion || state.Items == nil {
		return nil, fmt.Errorf("load agent runs: unsupported or invalid state")
	}
	for id, item := range state.Items {
		if id != item.ID || !validStoredAgentRun(item) {
			return nil, fmt.Errorf("load agent runs: invalid record %q", id)
		}
		item.LeaseUntil = time.Time{}
		if item.Status == "running" {
			item.expireLease(time.Now().UTC())
		}
		state.Items[id] = item
	}
	store.items = state.Items
	if err := store.validateIndependentExecutionReceiptLinks(); err != nil {
		return nil, err
	}
	if err := store.persistLocked(); err != nil {
		return nil, fmt.Errorf("recover agent run leases: %w", err)
	}
	return store, nil
}

func validStoredAgentRun(item agentRun) bool {
	id, err := hex.DecodeString(item.ID)
	agentID, agentErr := hex.DecodeString(item.AgentID)
	projectID, projectErr := hex.DecodeString(item.ProjectID)
	workerID, workerErr := hex.DecodeString(item.WorkerID)
	return err == nil && len(id) == 16 && agentErr == nil && len(agentID) == 16 &&
		projectErr == nil && len(projectID) == 16 && workerErr == nil && len(workerID) == 16 &&
		item.AgentName != "" && item.ProjectName != "" && item.WorkerName != "" &&
		validCommitSHA(item.CommitSHA) && validCommitSHA(item.CommitTreeSHA) &&
		(item.CommitTreeSHA == "" || item.CommitSHA != "") &&
		len(item.Prompt) > 0 && len(item.Prompt) <= maxStoredPrompt && len(item.Output) <= 20000 && len(item.Error) <= workerapi.MaxRunErrorSize &&
		len(item.PullRequestURL) <= 2048 && len(item.PullRequestError) <= 255 && item.PullRequestNumber >= 0 &&
		(item.PullRequestURL == "" || (strings.HasPrefix(item.PullRequestURL, "https://github.com/") && item.PullRequestNumber > 0)) &&
		(item.Status == "queued" || item.Status == "running" || item.Status == "succeeded" || item.Status == "failed" ||
			item.Status == "cancelled") && (!item.CancelRequested || item.Status == "running") &&
		item.InfrastructureInterruptions >= 0 && item.InfrastructureInterruptions <= maxInfrastructureInterruptions &&
		item.implementationAttempts() >= 0 && item.implementationAttempts() <= maxAgentRunAttempts+1 &&
		(item.implementationAttempts() <= maxAgentRunAttempts ||
			item.PullRequestURL != "" && item.publicationAuthorized(item.CommitSHA)) &&
		!item.CreatedAt.IsZero() && !item.UpdatedAt.IsZero() &&
		item.Profile != nil && validStoredAgentProfile(*item.Profile) && validAgentRunComments(item.ReviewComments) &&
		validCommitSHA(item.BaseCommit) && validCommitSHA(item.StartCommit) && validCommitSHA(item.AdmitCommit) && (item.Repository == "" || validGitRemote(item.Repository)) &&
		item.IssueNumber >= 0 && (item.BatchID == "" || validHexID(item.BatchID)) && len(item.IssueContext) <= maxIssueContextSize && len(item.IssueTitle) <= 300 &&
		workerapi.ValidTerminationReason(item.TerminationReason) && workerapi.ValidVerification(item.Verification) &&
		(item.VerificationPreference == "" || validVerificationPreference(item.VerificationPreference, false)) &&
		len(item.VerificationPolicyReason) <= 200 && item.VerificationPolicyRevision >= 0 &&
		len(item.AttemptLog) <= maxAgentRunAttempts+1+maxInfrastructureInterruptions && validPublication(item.Publication) &&
		validRunObservations(item.Checks, item.GitHubReviews) && len(item.CreatedBy) <= 100 &&
		validPendingReviewComments(item.PendingReviewComments) && validReviewCommentEvents(item.ReviewCommentEvents) &&
		validPublicationAuthorizations(item.PublicationAuthorizations, item.Attempts) &&
		(!item.PublishOnly || (item.Status == "queued" || item.Status == "running") && item.PullRequestEnabled &&
			item.publicationAuthorized(item.CommitSHA)) &&
		len(item.Provider) <= 100 && len(item.ProviderVersion) <= 100 && item.DiffAttempt >= 0 && item.DiffAttempt <= item.Attempts &&
		(item.GraphID == "" || validHexID(item.GraphID)) && len(item.UnitKey) <= maxUnitKeySize &&
		len(item.Result) <= workerapi.MaxResultSize && item.ResultAttempt >= 0 && item.ResultAttempt <= item.Attempts &&
		validMergeInputs(item.Merge) && validMergeInputs(item.BuildOn) &&
		(item.DeliveryRunID == "") == (item.DeliveryHead == "") && (item.DeliveryRunID == "" || validHexID(item.DeliveryRunID)) &&
		validCommitSHA(item.DeliveryHead)
}

func validMergeInputs(inputs []workerapi.MergeInput) bool {
	return len(inputs) <= workerapi.MaxMergeInputs && !slices.ContainsFunc(inputs, func(input workerapi.MergeInput) bool {
		return len(input.Branch) == 0 || len(input.Branch) > 255 || input.Commit == "" || !validCommitSHA(input.Commit)
	})
}

func validPublication(publication string) bool {
	switch publication {
	case "", publicationPublished, publicationPushFailed, publicationPullRequestFailed, publicationNoChanges,
		publicationAwaitingAuthority:
		return true
	default:
		return false
	}
}

func validCommitSHA(value string) bool {
	if value == "" {
		return true
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && (len(decoded) == 20 || len(decoded) == 32)
}

func (store *agentRunStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	if err := writeStateFileWithLimit(store.path, struct {
		Version int                 `json:"version"`
		Items   map[string]agentRun `json:"items"`
	}{stateFileVersion, store.items}, maxAgentRunStateFileSize); err != nil {
		return err
	}
	// The state is saved; a failed measurement only leaves the previous size, so it must not fail the save.
	if info, err := os.Stat(store.path); err == nil {
		store.persistedBytes = info.Size()
	} else {
		log.Printf("could not measure the agent run state: %v", err)
	}
	return nil
}

// historyFullLocked says why no new run may be stored, or returns "". Live state holds at most maxLiveRuns runs, so
// every admitted run can reach its largest stored size and still be saved (#743); settled runs are archived as their
// work finishes to make room. The caller holds store.mu.
func (store *agentRunStore) historyFullLocked() string {
	if len(store.items) < maxLiveRuns {
		return ""
	}
	return fmt.Sprintf("%d runs are live, the most whose results are guaranteed to fit; no run was queued. Room returns "+
		"as finished work graphs are archived; finish or cancel stalled work to free it sooner", len(store.items))
}

// authorized hides a run from callers who may not touch its repository, exactly as if it did not exist.
func (store *agentRunStore) authorized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		store.mu.Lock()
		item, exists := store.items[strings.ToLower(r.PathValue("id"))]
		store.mu.Unlock()
		if exists && !accessFor(r).allows(item.Repository) {
			http.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

func (store *agentRunStore) list(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	store.mu.Lock()
	if store.recoverExpiredLocked(time.Now().UTC()) {
		if err := store.persistLocked(); err != nil {
			store.mu.Unlock()
			http.Error(w, "could not persist expired agent run lease", http.StatusInternalServerError)
			return
		}
	}
	items := make([]agentRun, 0, len(store.items))
	for _, item := range store.items {
		if !access.allows(item.Repository) {
			continue
		}
		item.CanRequestChanges = store.canRequestChanges(item)
		items = append(items, publicAgentRun(item))
	}
	store.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	writeJSON(w, http.StatusOK, items)
}

func (store *agentRunStore) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AgentID     string `json:"agent_id"`
		ProjectID   string `json:"project_id"`
		Prompt      string `json:"prompt"`
		IssueNumber int    `json:"issue_number"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.AgentID, input.ProjectID, input.Prompt = strings.ToLower(input.AgentID), strings.ToLower(input.ProjectID), strings.TrimSpace(input.Prompt)
	if !validHexID(input.AgentID) || !validHexID(input.ProjectID) || len(input.Prompt) > maxStoredPrompt ||
		input.IssueNumber < 0 || (input.Prompt == "" && input.IssueNumber == 0) {
		http.Error(w, "agent, project, prompt, or issue is invalid", http.StatusBadRequest)
		return
	}
	store.agents.mu.RLock()
	profile, exists := store.agents.items[input.AgentID]
	store.agents.mu.RUnlock()
	if !exists {
		http.NotFound(w, r)
		return
	}
	profile, exists = store.agents.activeSnapshot(profile)
	if !exists {
		http.Error(w, "agent profile or its linked persona is disabled", http.StatusConflict)
		return
	}
	// Only providers a worker kind can execute are queued; any other profile would wait in the queue for ever.
	if !workerapi.ExecutableProvider(profile.Provider) {
		http.Error(w, "this agent profile's provider has no execution adapter; use codex-cli, claude-code or a "+
			"local:<name> endpoint a worker declares", http.StatusConflict)
		return
	}
	project, online := store.registry.onlineProject(input.ProjectID)
	if !online || !accessFor(r).allows(project.GitRemote) {
		http.Error(w, "project has no online worker", http.StatusConflict)
		return
	}
	if !accessFor(r).mayDispatchTo(project.WorkerID) {
		http.Error(w, "this worker belongs to another user", http.StatusForbidden)
		return
	}
	item := agentRun{AgentID: profile.ID, AgentName: profile.Name, ProjectID: project.ID,
		ProjectName: project.Name, Repository: project.GitRemote,
		BaseBranch: project.Branch, WorkerID: project.WorkerID, WorkerName: project.WorkerName, Prompt: input.Prompt,
		Provider: profile.Provider, Profile: &profile, CreatedBy: accessFor(r).user}
	if input.IssueNumber > 0 {
		if status, message := store.attachIssue(r.Context(), &item, input.IssueNumber); status != 0 {
			http.Error(w, message, status)
			return
		}
	}
	item, status, message := store.enqueue(item)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	writeJSON(w, http.StatusAccepted, publicAgentRun(item))
}

// publishable reports whether a successful run for a repository can become a GitHub pull request.
func (store *agentRunStore) publishable(repository string) bool {
	return store.registry.github.authConfigured() && isGitHubProject(repository)
}

// enqueue gives a run its identity and branch and adds it to the queue. It is the only way a run is created.
func (store *agentRunStore) enqueue(item agentRun) (agentRun, int, string) {
	if item.ID == "" {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return agentRun{}, http.StatusInternalServerError, "could not create agent run id"
		}
		item.ID = hex.EncodeToString(id)
	}
	now := time.Now().UTC()
	item.Status, item.CreatedAt, item.UpdatedAt = "queued", now, now
	item.Branch = workerapi.AgentRunBranch(item.ID)
	// #873: the policy is frozen when the work is created, so a settings change applies to future work and never to a
	// run already queued. Read before the run lock; product and settings locks never take the graph lock.
	store.freezeVerificationPolicy(&item, store.productsOfRepositories())
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.quiesced {
		return agentRun{}, http.StatusServiceUnavailable, runAdmissionPausedMessage
	}
	if full := store.historyFullLocked(); full != "" {
		return agentRun{}, http.StatusInsufficientStorage, full
	}
	if _, exists := store.items[item.ID]; exists {
		return agentRun{}, http.StatusConflict, "agent run id already exists"
	}
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		delete(store.items, item.ID)
		return agentRun{}, http.StatusInternalServerError, "could not persist agent run"
	}
	return item, 0, ""
}

func (store *agentRunStore) isQuiesced() bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.quiesced
}

// workerRunsProfile reports whether a worker has the execution provider an agent profile names.
func workerRunsProfile(worker workerRecord, profile agentProfile) bool {
	return slices.ContainsFunc(worker.Providers, func(status workerapi.ProviderStatus) bool {
		return status.ID == profile.Provider && status.Ready
	})
}

func (store *agentRunStore) claim(w http.ResponseWriter, r *http.Request) {
	workerID := strings.ToLower(r.PathValue("id"))
	if !validHexID(workerID) {
		http.Error(w, "worker id is invalid", http.StatusBadRequest)
		return
	}
	worker, online := store.registry.onlineWorker(workerID)
	if !online {
		http.Error(w, "worker is offline", http.StatusConflict)
		return
	}
	// A worker asking for work is what moves WorkGraphs forward: delegated plans are approved, finished units are
	// admitted and the runnable frontier is queued before the oldest queued run is leased.
	// #59: the approved backlog advances first, so a newly unblocked item is proposed and approved in the same pass.
	store.graphs.advanceBacklog(accessFor(r))
	store.graphs.approveDelegated(accessFor(r))
	if !store.graphs.reconcileAll() {
		http.Error(w, "could not persist run recovery before claiming work", http.StatusInternalServerError)
		return
	}
	// Products are read before the graph lock is taken, so this adds no lock nesting.
	var productsOf map[string][]string
	if store.graphs != nil && store.graphs.objectives != nil && store.graphs.objectives.products != nil {
		productsOf = store.graphs.objectives.products.productsOfRepositories()
	}
	var plannerRunIDs, heldGraphs map[string]struct{}
	if store.graphs != nil {
		store.graphs.mu.Lock()
		plannerRunIDs, heldGraphs = store.graphs.plannerRunIDsLocked(), store.graphs.heldGraphsLocked()
	}
	selected, status, message := store.lease(worker, accessFor(r), plannerRunIDs, heldGraphs,
		store.registry.workerProjects(worker.ID), productsOf)
	if store.graphs != nil {
		store.graphs.mu.Unlock()
	}
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	if selected.ID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	task, discovery := agentRunPrompt(selected), store.stories.discoveryContext(selected.ID)
	runContext, pack, err := store.graphs.runContext(selected)
	if err == nil && pack.Digest != "" {
		// The task prompt and discovery context are given whole too, so they count toward the mandatory limit.
		err = checkMandatoryContext(len(task) + len(discovery) + pack.MandatoryBytes)
	}
	if err != nil {
		store.failContext(selected.ID, selected.Attempts, err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	prompt := task + runContext + discovery
	profile := selected.Profile
	command := workerapi.AgentRunCommand{
		ID: selected.ID, ProjectID: selected.ProjectID, Branch: selected.Branch, BaseBranch: selected.BaseBranch,
		Repository: selected.Repository, StartCommit: selected.StartCommit, VerifySource: selected.VerifySource,
		AdmitCommit: selected.AdmitCommit,
		Prompt:      prompt, Attempts: selected.Attempts,
		PublishPullRequest: selected.PublishOnly, Merge: selected.Merge, BuildOn: selected.BuildOn,
		PublishCommit: store.publicationCommit(selected), PublishBranch: publishBranch(selected),
		VerificationPreference: selected.VerificationPreference,
		PublishOnly:            selected.PublishOnly,
		Profile: workerapi.AgentProfile{Provider: profile.Provider, Model: profile.Model,
			SystemPrompt: profile.SystemPrompt + instructionText(profile.InstructionSnapshots), GoalPrompt: profile.GoalPrompt, Tools: profile.Tools,
			Persona: func() *workerapi.AgentPersona {
				if profile.PersonaSnapshot == nil {
					return nil
				}
				persona := profile.PersonaSnapshot
				return &workerapi.AgentPersona{ID: persona.ID, Name: persona.Name, Role: persona.Role,
					Responsibilities: persona.Responsibilities, Instructions: persona.Instructions,
					Behavior: persona.Behavior, ReviewSpecialization: persona.ReviewSpecialization, Version: persona.Version}
			}()},
	}
	store.recordContext(selected.ID, selected.Attempts, command.Prompt, command.Profile, pack)
	writeJSON(w, http.StatusOK, command)
}

func (store *agentRunStore) publicationCommit(run agentRun) string {
	if !run.PublishOnly || !run.PullRequestEnabled || !run.publicationAuthorized(run.CommitSHA) {
		return ""
	}
	if run.GraphID == "" {
		return run.CommitSHA
	}
	if store.graphs == nil {
		return ""
	}
	return store.graphs.publishCommit(run)
}

// lease hands the worker its oldest queued run, or a run with an empty id when nothing is queued for it.
// lease hands the oldest eligible queued run to worker. Runs of a graph in heldGraphs wait: their item's dependency
// reopened after they were queued.
func (store *agentRunStore) lease(worker workerRecord, access requestAccess, plannerRunIDs, heldGraphs map[string]struct{},
	projects map[string]projectRecord, productsOf map[string][]string) (agentRun, int, string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	now := time.Now().UTC()
	recovered := store.recoverExpiredLocked(now)
	if store.quiesced {
		if recovered {
			if err := store.persistLocked(); err != nil {
				return agentRun{}, http.StatusInternalServerError, "could not persist expired agent run lease"
			}
		}
		return agentRun{}, 0, ""
	}
	var selected agentRun
	for _, item := range store.items {
		// A run waits in the queue until its worker reports the provider it needs, and is never handed to
		// a worker whose grant for the repository has been removed since the run was created. An
		// integration run starts no provider.
		_, plannerLinked := plannerRunIDs[item.ID]
		_, held := heldGraphs[item.GraphID]
		if item.WorkerID == worker.ID && !held && item.Status == "queued" && (!item.ObjectivePlanner || plannerLinked) &&
			(len(item.Merge) > 0 || item.VerifySource || workerRunsProfile(worker, *item.Profile)) &&
			(item.AdmitCommit == "" || slices.Contains(worker.Features, workerapi.FeatureAdmitCommit)) &&
			(item.DeliveryRunID == "" || !item.PublishOnly || slices.Contains(worker.Features, workerapi.FeaturePublishBranch)) &&
			access.allows(item.Repository) &&
			(selected.ID == "" || item.CreatedAt.Before(selected.CreatedAt)) {
			selected = item
		}
	}
	if selected.ID == "" {
		if recovered {
			if err := store.persistLocked(); err != nil {
				return agentRun{}, http.StatusInternalServerError, "could not persist expired agent run lease"
			}
		}
		return agentRun{}, 0, ""
	}
	previous := selected
	// A run queued before policies were frozen at creation is frozen at its first claim.
	store.freezeVerificationPolicy(&selected, productsOf)
	if refusal := verificationRefusal(selected, worker.Name, projects[selected.ProjectID]); refusal != "" {
		// #873: refused before dispatch, with the reason, instead of failing at verification on the worker. The
		// graph sees the failure at the next claim's reconciliation. ponytail: one refusal per claim; refuse every
		// unmeetable run in one pass if many queue up.
		selected.Status, selected.Error, selected.TerminationReason, selected.UpdatedAt =
			"failed", refusal, workerapi.TerminationWorkerError, now
		store.items[selected.ID] = selected
		if err := store.persistLocked(); err != nil {
			store.items[selected.ID] = previous
			return agentRun{}, http.StatusInternalServerError, "could not persist the verification refusal"
		}
		store.appendEventsLocked(selected.ID, selected.Attempts, workerapi.AgentRunEvent{Kind: "error", Message: refusal})
		return agentRun{}, 0, ""
	}
	selected.Status, selected.Attempts, selected.UpdatedAt, selected.LeaseUntil = "running", selected.Attempts+1, now, now.Add(agentRunLease)
	selected.AttemptLog = append(slices.Clone(selected.AttemptLog), agentRunAttempt{
		Attempt: selected.Attempts, WorkerID: worker.ID, StartedAt: now,
	})
	store.items[selected.ID] = selected
	if err := store.persistLocked(); err != nil {
		store.items[selected.ID] = previous
		return agentRun{}, http.StatusInternalServerError, "could not persist agent run lease"
	}
	store.appendEventsLocked(selected.ID, selected.Attempts, workerapi.AgentRunEvent{
		Kind: "status", Message: fmt.Sprintf("Attempt %d claimed by worker %s", selected.Attempts, worker.Name),
	})
	return selected, 0, ""
}

func isGitHubProject(remote string) bool {
	_, _, ok := githubRepositoryParts(remote)
	return ok
}

func (store *agentRunStore) diff(w http.ResponseWriter, r *http.Request) {
	runID := strings.ToLower(r.PathValue("id"))
	if !validHexID(runID) {
		http.Error(w, "agent run id is invalid", http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	item, exists := store.items[runID]
	store.mu.Unlock()
	if !exists || !item.DiffAvailable || item.DiffAttempt < 1 || item.DiffAttempt > item.Attempts {
		http.NotFound(w, r)
		return
	}
	diff, err := store.readDiff(item)
	if err != nil {
		http.Error(w, "agent run diff is unavailable", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		RunID     string `json:"run_id"`
		Diff      string `json:"diff"`
		Truncated bool   `json:"truncated"`
	}{runID, diff, item.DiffTruncated})
}

// get returns a live run, or the archived copy of a settled one: every reference to a run keeps resolving (#744).
func (store *agentRunStore) get(runID string) (agentRun, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if item, exists := store.items[runID]; exists {
		return item, true
	}
	item, found, err := store.archivedLocked(runID)
	if err != nil {
		log.Printf("%v", err)
	}
	return item, found && err == nil
}

// unitRuns returns the runs that execute the units of one WorkGraph, by run id.
func (store *agentRunStore) unitRuns(graphID string) map[string]agentRun {
	store.mu.Lock()
	defer store.mu.Unlock()
	runs := unitRunsForGraph(store.items, graphID)
	for id, entry := range store.archived {
		if _, live := runs[id]; entry.GraphID != graphID || live {
			continue
		}
		item, _, err := store.archivedLocked(id)
		if err != nil {
			// The graph's history then reports the run as missing, which reports show as unknown evidence.
			log.Printf("%v", err)
			continue
		}
		runs[id] = item
	}
	return runs
}

// anyRun returns a run whether it is live or archived. An archived run whose record cannot be read is an error, so a
// caller never mistakes it for a run that does not exist.
func (store *agentRunStore) anyRun(id string) (agentRun, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if item, live := store.items[id]; live {
		return item, true, nil
	}
	return store.archivedLocked(id)
}

func unitRunsForGraph(items map[string]agentRun, graphID string) map[string]agentRun {
	runs := map[string]agentRun{}
	for id, item := range items {
		if item.GraphID == graphID {
			runs[id] = item
		}
	}
	return runs
}

// readDiff returns the stored diff of a run's latest attempt that captured one.
func (store *agentRunStore) readDiff(item agentRun) (string, error) {
	if store.diffDir == "" {
		store.mu.Lock()
		defer store.mu.Unlock()
		return store.diffs[fmt.Sprintf("%s-%d", item.ID, item.DiffAttempt)], nil
	}
	path := filepath.Join(store.diffDir, fmt.Sprintf("%s-%d.diff", item.ID, item.DiffAttempt))
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxAgentRunDiffSize {
		return "", fmt.Errorf("agent run diff is not a readable file within the size limit")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read agent run diff: %w", err)
	}
	return string(data), nil
}

func (store *agentRunStore) writeDiff(runID string, attempt int, diff string) error {
	if store.diffDir == "" {
		store.diffs[fmt.Sprintf("%s-%d", runID, attempt)] = diff
		return nil
	}
	if err := ensurePrivateDirectory(store.diffDir); err != nil {
		return err
	}
	temp, err := os.CreateTemp(store.diffDir, ".zenchron-diff-*.tmp")
	if err != nil {
		return err
	}
	path := temp.Name()
	defer os.Remove(path)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.WriteString(diff); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(store.diffDir, fmt.Sprintf("%s-%d.diff", runID, attempt)))
}

func (store *agentRunStore) recoverExpiredLocked(now time.Time) bool {
	changed := false
	for id, item := range store.items {
		if item.Status == "running" && !now.Before(item.LeaseUntil) {
			item.AttemptLog = slices.Clone(item.AttemptLog)
			item.expireLease(now)
			store.items[id] = item
			changed = true
		}
	}
	return changed
}

// expireLease ends an attempt whose worker stopped renewing it. Losing a worker is an infrastructure failure: the
// run is queued again without charging its attempt budget while the interruption bound allows (#73), and after that
// until its attempts are used up.
func (item *agentRun) expireLease(now time.Time) {
	item.LeaseUntil, item.UpdatedAt = time.Time{}, now
	item.closeAttempt(now, "lease_expired", workerapi.TerminationLeaseLost)
	publishOnly := item.PublishOnly
	switch {
	case item.CancelRequested:
		item.Status, item.Error, item.CancelRequested, item.PublishOnly = "cancelled", "Worker stopped after cancellation was requested.", false, false
	case item.interruptedByInfrastructure():
		item.PublishOnly, item.UpdatedAt = publishOnly, now
	case item.implementationAttempts() >= maxAgentRunAttempts:
		item.Status, item.Error, item.TerminationReason, item.PublishOnly = "failed", "worker lease expired", workerapi.TerminationLeaseLost, false
	default:
		item.Status = "queued"
	}
}

func validHexID(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 16
}
