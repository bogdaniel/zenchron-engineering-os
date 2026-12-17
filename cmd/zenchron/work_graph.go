package main

import (
	"cmp"
	"fmt"
	"log"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// WorkUnit states, projected from the unit's durable record and its current run on every reconcile.
const (
	unitWaiting = "waiting"
	// unitAwaitingPublication is an integrated, reviewed candidate whose pull request waits for authorization (#706).
	unitAwaitingPublication = "awaiting_publication"
	unitQueued              = "queued"
	unitRunning             = "running"
	unitBlocked             = "blocked"
	unitCompleted           = "completed"
	unitFailed              = "failed"
	unitCancelled           = "cancelled"

	graphActive    = "active"
	graphBlocked   = "blocked"
	graphCompleted = "completed"
	graphFailed    = "failed"
	graphCancelled = "cancelled"
)

// Message types are the whole vocabulary units and people use to talk to each other.
const (
	messageHandoff            = "handoff"
	messageCollaboration      = "collaboration_request"
	messageFinding            = "finding"
	messageDecisionRequest    = "decision_request"
	messageDecisionResolution = "decision_resolution"
	messageStateUpdate        = "state_update"
)

const (
	// maxGraphStateFileSize bounds the work graph and plan snapshot, like the run state file (#743).
	maxGraphStateFileSize = 64 << 20
	// Message field bounds, enforced once in add so every message, and with them a graph's growth, has a known maximum.
	maxMessageTitle      = 200
	maxMessageBody       = 4000
	maxMessageNotes      = 8
	maxMessageNote       = 500
	maxMessageRecipients = 16
	maxMessageFile       = 500
	// maxGraphGrowthBytes bounds how much one unfinished graph can still add to the snapshot: maxGraphMessages messages
	// at their largest, measured by TestMaximalGraphGrowthFitsItsBound at about 3.9 MB. Unit state still growing (at most
	// maxUnitRuns run ids and a failure text per unit, about 7 KB in all) fits in the remaining margin. Approval and plan proposals reserve it for every
	// graph that can still change (#743).
	maxGraphGrowthBytes = 4 << 20
	// maxStoredPlanBytes bounds one stored plan revision, measured by the same test.
	maxStoredPlanBytes = 128 << 10
	maxGraphMessages   = 400
	// maxUnitRuns bounds how many separate runs a review or integrate unit may start; a produce unit is
	// bounded by the attempts of its one run.
	maxUnitRuns = 6
	// zenchronSender marks messages written by the control plane itself.
	zenchronSender = "zenchron"
)

// workUnit is one responsibility of a WorkGraph and everything admitted about it.
type workUnit struct {
	planUnit
	AgentName string `json:"agent_name,omitempty"`
	State     string `json:"state"`
	// Reason says what a waiting or blocked unit waits for; Failure says why a unit failed.
	Reason  string `json:"reason,omitempty"`
	Failure string `json:"failure,omitempty"`
	// RunIDs are the runs that executed this unit, oldest first; the last one is current.
	RunIDs []string `json:"run_ids"`
	// Candidate is the commit the worker reported for the unit's latest admitted handoff.
	Candidate string `json:"candidate,omitempty"`
	// HandoffAt is the position after the unit's latest handoff in the graph's messages; zero means none.
	HandoffAt int `json:"handoff_at,omitzero"`
	// Seen is how many messages existed when the unit's work was last queued. Later messages addressed
	// to it are still unanswered, and a consumer whose input handed off later is out of date.
	Seen int `json:"seen,omitzero"`
	// Verdict is a review unit's verdict on the candidate it last examined.
	Verdict string `json:"verdict,omitempty"`
	// ReusedReview is the run of an accepted review of an identical tree that this review unit's verdict reuses (#54);
	// a fresh review run clears it.
	ReusedReview string `json:"reused_review,omitempty"`
	// ReusedTree is the integrated tree the reused review covers; publication requires the published tree to equal it.
	ReusedTree string `json:"reused_tree,omitempty"`
	// AdmittedRun and AdmittedAttempt name the last attempt whose result was admitted, so none is admitted twice.
	AdmittedRun     string `json:"admitted_run,omitempty"`
	AdmittedAttempt int    `json:"admitted_attempt,omitzero"`
	// Inputs are the exact candidates the integrate unit last combined.
	Inputs                           []workerapi.MergeInput `json:"inputs,omitempty"`
	PullRequestURL                   string                 `json:"pull_request_url,omitempty"`
	PublicationAuthorizationRequired bool                   `json:"publication_authorization_required,omitempty"`
	// Restart asks for a fresh run after an operator retried a failed unit.
	Restart      bool `json:"restart,omitzero"`
	RecoveryUsed bool `json:"recovery_used,omitzero"`
}

// graphMessage is one immutable typed message. Commit is always what the worker observed for the run
// that produced the message, never something a model claimed.
type graphMessage struct {
	ID   string   `json:"id"`
	Type string   `json:"type"`
	From string   `json:"from"`
	To   []string `json:"to,omitempty"`
	// RunID and Attempt name the execution that produced the message; a person's message has neither.
	RunID                  string    `json:"run_id,omitempty"`
	Attempt                int       `json:"attempt,omitzero"`
	Commit                 string    `json:"commit,omitempty"`
	Title                  string    `json:"title,omitempty"`
	Body                   string    `json:"body,omitempty"`
	Notes                  []string  `json:"notes,omitempty"`
	File                   string    `json:"file,omitempty"`
	Line                   int       `json:"line,omitzero"`
	Severity               string    `json:"severity,omitempty"`
	ReviewCommentRevision  int       `json:"review_comment_revision,omitempty"`
	ReviewCommentUpdatedAt time.Time `json:"review_comment_updated_at,omitempty"`
	ReviewCommentWithdrawn bool      `json:"review_comment_withdrawn,omitempty"`
	// OutputDigest is the SHA-256 of a verification finding's full output, whose Body is truncated for display.
	OutputDigest string `json:"output_digest,omitempty"`
	// Resolves names the decision request a resolution answers; By is the person who answered.
	Resolves string `json:"resolves,omitempty"`
	By       string `json:"by,omitempty"`
	// Lineage is the id of the finding this one carries from a recovered graph (#1025); empty means the finding is its
	// own lineage. Finding evidence cites lineages, so an obligation keeps one identity across recoveries.
	Lineage   string    `json:"lineage,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// lineage is the identity finding evidence cites for the message (#1025).
func (message graphMessage) lineage() string { return cmp.Or(message.Lineage, message.ID) }

// workGraph is the durable operational record of one approved plan.
type workGraph struct {
	ID string `json:"id"`
	// Obligation is the Chronwarden decision held for the integrated candidate (#1087). It is persisted so a restart neither
	// clears an obligation nor forgets a decision; it is bound to its candidate and the lineages it was asked about.
	Obligation     *obligationVerdict `json:"obligation,omitempty"`
	ObjectiveID    string             `json:"objective_id"`
	ObjectiveTitle string             `json:"objective_title"`
	PlanRevision   int                `json:"plan_revision"`
	PlanHash       string             `json:"plan_hash"`
	// VerificationPreference, its reason and the policy revision are frozen when the plan is approved (#873), so a
	// settings change never reaches units of an approved plan, including units that start later.
	VerificationPreference     string `json:"verification_preference,omitempty"`
	VerificationPolicyReason   string `json:"verification_policy_reason,omitempty"`
	VerificationPolicyRevision int    `json:"verification_policy_revision,omitempty"`
	// Revision counts every persisted change to the graph.
	Revision    int    `json:"revision"`
	Status      string `json:"status"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	Repository  string `json:"repository,omitempty"`
	WorkerID    string `json:"worker_id"`
	WorkerName  string `json:"worker_name"`
	BaseBranch  string `json:"base_branch"`
	// BaseCommit is the verified base the first root run started from; every later run on BaseBranch starts there.
	BaseCommit      string `json:"base_commit,omitempty"`
	WorkflowID      string `json:"workflow_id,omitempty"`
	WorkflowVersion int    `json:"workflow_version,omitempty"`
	WorkflowMode    string `json:"workflow_mode,omitempty"`
	MaxParallel     int    `json:"max_parallel"`
	// RecoversGraphID is the failed or cancelled graph this one recovers (#992); its pull request is this graph's
	// delivery until this graph publishes one of its own.
	RecoversGraphID string         `json:"recovers_graph_id,omitempty"`
	Units           []workUnit     `json:"units"`
	Messages        []graphMessage `json:"messages"`
	CreatedBy       string         `json:"created_by,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// workGraphStore owns plans and WorkGraphs. It never executes anything: it creates and requeues runs in
// the agent-run store, which stays the only queue, lease, and attempt implementation.
// Lock order: this store's lock may be held while calling the run store, never the reverse.
type workGraphStore struct {
	mu     sync.Mutex
	plans  map[string][]objectivePlan
	graphs map[string]*workGraph
	path   string
	// persistedBytes is the size of the last saved state; approval stops before it reaches the file limit.
	persistedBytes int64
	// archiveDir holds finished graphs moved out of live state (#744); archived indexes them, and archive holds them
	// in memory when the store has no path.
	archiveDir string
	archived   map[string]archivedGraph
	// archivedByRepository lists archived graph ids by repository, so a claim's context reads only its own (#744).
	archivedByRepository map[string][]string
	// archive holds archived graphs ("<id>.json") and plans ("plans/<objective>-<revision>.json") by file name.
	archive map[string]any
	// indexedPlans holds the stub each archived plan was last indexed with, by planIndexKey (#744).
	indexedPlans map[string]objectivePlan
	// lessonOverrides are operators' append-only decisions about planning lessons (#822), stored beside the state file.
	lessonOverrides []lessonOverride
	runs            *agentRunStore
	objectives      *objectiveStore
	agents          *agentProfileStore
	workflows       *workflowStore
	// decider asks Chronwarden about an integrated candidate's obligations (#1087); nil means none is configured.
	decider obligationDecider
	// receipts validates the admitted execution receipts a carried obligation may clear by (#1023); nil validates none.
	receipts receiptValidator
	// obligationFrame assembles the review frame per candidate (#1087); no production assembly exists yet.
	obligationFrame frameForCandidate
	// knowledgePacks caches compiled engineering-knowledge sections by the digest of their inputs (#819).
	knowledgePacks map[string][]contextSection
	// backlogRefusals keeps why and when the last automatic proposal of an item was refused (#59); it is retried after
	// backlogRetryAfter. ponytail: in memory, so a restart forgets it and the next pass simply tries again.
	backlogRefusals map[string]backlogRefusal
	// backlogPass serializes advanceBacklog, so concurrent worker claims never propose the same item twice.
	backlogPass sync.Mutex
}

type workGraphState struct {
	Version int                        `json:"version"`
	Plans   map[string][]objectivePlan `json:"plans"`
	Graphs  map[string]*workGraph      `json:"graphs"`
	// ArchivedGraphs counts the archived graphs. A binary from before the graph archive refuses this unknown field, so
	// after a rollback it fails to start instead of silently missing every archived graph (#744); it is not read back.
	ArchivedGraphs int `json:"archived_graphs,omitempty"`
	// ArchivedPlans counts the archived plans live state leaves out, for the same reason: a binary that expects every
	// revision in live state refuses it instead of misnumbering plans (#744); it is not read back.
	ArchivedPlans int `json:"archived_plans,omitempty"`
}

func newWorkGraphStore(runs *agentRunStore, objectives *objectiveStore, agents *agentProfileStore, workflows *workflowStore) *workGraphStore {
	return &workGraphStore{plans: map[string][]objectivePlan{}, graphs: map[string]*workGraph{},
		archived: map[string]archivedGraph{}, indexedPlans: map[string]objectivePlan{}, archivedByRepository: map[string][]string{}, runs: runs, objectives: objectives, agents: agents, workflows: workflows}
}

func openWorkGraphStore(
	path string, runs *agentRunStore, objectives *objectiveStore, agents *agentProfileStore, workflows *workflowStore,
) (*workGraphStore, error) {
	store := newWorkGraphStore(runs, objectives, agents, workflows)
	store.path, store.archiveDir = path, path+".archive"
	if err := store.openGraphArchiveLocked(); err != nil {
		return nil, err
	}
	if err := store.openLessonOverridesLocked(); err != nil {
		return nil, err
	}
	var state workGraphState
	exists, err := loadStateFileWithLimit(path, &state, maxGraphStateFileSize)
	if info, statErr := os.Stat(path); statErr == nil {
		store.persistedBytes = info.Size()
	}
	if err != nil {
		return nil, fmt.Errorf("load work graphs: %w", err)
	}
	if !exists {
		return store, store.openPlanArchiveLocked(nil)
	}
	if state.Version != stateFileVersion || state.Plans == nil || state.Graphs == nil {
		return nil, fmt.Errorf("load work graphs: unsupported or invalid state")
	}
	for id, graph := range state.Graphs {
		if graph == nil || id != graph.ID || !validStoredWorkGraph(*graph) {
			return nil, fmt.Errorf("load work graphs: invalid record %q", id)
		}
	}
	if err := store.openPlanArchiveLocked(state.Plans); err != nil {
		return nil, err
	}
	store.graphs = state.Graphs
	return store, nil
}

func validStoredWorkGraph(graph workGraph) bool {
	if !validHexID(graph.ObjectiveID) || !validHexID(graph.ProjectID) || !validHexID(graph.WorkerID) ||
		graph.MaxParallel < 1 || graph.MaxParallel > maxPlanParallel || len(graph.Units) == 0 ||
		len(graph.Units) > maxPlanUnits || graph.CreatedAt.IsZero() || !validCommitSHA(graph.BaseCommit) ||
		graph.RecoversGraphID != "" && (!validHexID(graph.RecoversGraphID) || graph.RecoversGraphID == graph.ID) ||
		!slices.Contains([]string{graphActive, graphBlocked, graphCompleted, graphFailed, graphCancelled}, graph.Status) {
		return false
	}
	plan := make([]planUnit, 0, len(graph.Units))
	for _, unit := range graph.Units {
		plan = append(plan, unit.planUnit)
	}
	if len(dependencyCycle(plan)) > 0 {
		return false
	}
	return !slices.ContainsFunc(graph.Units, func(unit workUnit) bool {
		return !unitKeyPattern.MatchString(unit.Key) || unit.HandoffAt < 0 || unit.HandoffAt > len(graph.Messages) ||
			(unit.Kind == unitReview && len(unit.DependsOn) != 1) ||
			slices.ContainsFunc(unit.DependsOn, func(key string) bool { return graph.unit(key) == nil }) ||
			slices.ContainsFunc(unit.RunIDs, func(id string) bool { return !validHexID(id) })
	})
}

func (store *workGraphStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	if err := writeStateFileWithLimit(store.path, workGraphState{Version: stateFileVersion, Plans: store.livePlansLocked(),
		Graphs: store.graphs, ArchivedGraphs: len(store.archived), ArchivedPlans: len(store.indexedPlans)},
		maxGraphStateFileSize); err != nil {
		return err
	}
	// The state is saved; a failed measurement only leaves the previous size, so it must not fail the save.
	if info, err := os.Stat(store.path); err == nil {
		store.persistedBytes = info.Size()
	} else {
		log.Printf("could not measure the work graph state: %v", err)
	}
	return nil
}

// historyFullLocked says why no further graph or plan may be stored, or returns "": every graph that can still change
// keeps room to grow to its largest, so admitted work can always record how it ended (#743). Completed and cancelled
// graphs no longer grow. The caller holds store.mu.
func (store *workGraphStore) historyFullLocked() string {
	unfinished := 0
	for _, graph := range store.graphs {
		if graph.Status != graphCompleted && graph.Status != graphCancelled {
			unfinished++
		}
	}
	reserved := store.persistedBytes + int64(unfinished+1)*maxGraphGrowthBytes + maxStoredPlanBytes
	if reserved <= maxGraphStateFileSize {
		return ""
	}
	return fmt.Sprintf("%d work graphs can still change and need room to finish; no further graph or plan is stored until "+
		"some complete or are cancelled", unfinished)
}

func (graph *workGraph) unit(key string) *workUnit {
	index := slices.IndexFunc(graph.Units, func(unit workUnit) bool { return unit.Key == key })
	if index < 0 {
		return nil
	}
	return &graph.Units[index]
}

// add appends an immutable message and returns the position after it.
func (graph *workGraph) add(message graphMessage) int {
	message.ID = fmt.Sprintf("%s-%d", graph.ID[:8], len(graph.Messages)+1)
	// Callers validate their inputs well below these bounds; truncation here is the backstop that makes growth finite.
	message.Title, message.Body = truncateUTF8(message.Title, maxMessageTitle), truncateUTF8(message.Body, maxMessageBody)
	message.File = truncateUTF8(message.File, maxMessageFile)
	message.Notes = slices.Clone(message.Notes[:min(len(message.Notes), maxMessageNotes)])
	for index := range message.Notes {
		message.Notes[index] = truncateUTF8(message.Notes[index], maxMessageNote)
	}
	message.To = slices.Clone(message.To[:min(len(message.To), maxMessageRecipients)])
	message.CreatedAt = time.Now().UTC()
	graph.Messages = append(graph.Messages, message)
	return len(graph.Messages)
}

// pending reports whether a finding or a decision resolution addressed to the unit arrived after its
// work was last queued, which means the unit owes another pass.
func (graph *workGraph) pending(unit *workUnit) bool {
	return slices.ContainsFunc(graph.Messages[min(unit.Seen, len(graph.Messages)):], func(message graphMessage) bool {
		return (message.Type == messageDecisionResolution || message.Type == messageFinding && !message.ReviewCommentWithdrawn) &&
			slices.Contains(message.To, unit.Key)
	})
}

// openDecision returns the unit's decision request that nobody has resolved yet.
func (graph *workGraph) openDecision(key string) (graphMessage, bool) {
	for _, request := range graph.Messages {
		if request.Type != messageDecisionRequest || request.From != key {
			continue
		}
		if !slices.ContainsFunc(graph.Messages, func(message graphMessage) bool {
			return message.Type == messageDecisionResolution && message.Resolves == request.ID
		}) {
			return request, true
		}
	}
	return graphMessage{}, false
}

// producers returns the produce units in plan order: the inputs of the integrate unit.
func (graph *workGraph) producers() []*workUnit {
	var producers []*workUnit
	for index := range graph.Units {
		if graph.Units[index].Kind == unitProduce {
			producers = append(producers, &graph.Units[index])
		}
	}
	return producers
}

// reviewersOf returns the review units that judge the candidate of the unit named key.
func (graph *workGraph) reviewersOf(key string) []*workUnit {
	var reviewers []*workUnit
	for index := range graph.Units {
		if unit := &graph.Units[index]; unit.Kind == unitReview && unit.DependsOn[0] == key {
			reviewers = append(reviewers, unit)
		}
	}
	return reviewers
}

// upstreamFailed reports whether a unit can never start because something it depends on failed.
func (graph *workGraph) upstreamFailed(unit *workUnit) bool {
	return slices.ContainsFunc(unit.DependsOn, func(key string) bool {
		dependency := graph.unit(key)
		return dependency.Failure != "" || graph.upstreamFailed(dependency)
	})
}
