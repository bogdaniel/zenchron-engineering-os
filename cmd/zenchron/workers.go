package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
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
	workerOnlineWindow   = 15 * time.Second
	maxJSONRequestBody   = workerapi.MaxJSONRequestBodySize
	maxProjectsPerWorker = 1000
	maxWorkerProviders   = 8
)

type workerRegistry struct {
	mu       sync.RWMutex
	workers  map[string]workerRecord
	projects map[string]projectRecord
	github   gitHubClient
	// githubReview and githubIntegration are the App-only review and integration identities; unconfigured, they
	// authenticate nothing.
	githubReview      gitHubClient
	githubIntegration gitHubClient
	runs              *agentRunStore
	// actionAuditPath is the GitHub action audit; empty in memory-only control planes, which then publish nothing.
	actionAuditPath string
	// actionAuditMu serializes the audit's appends, rollbacks and reads, so a failed write cannot truncate another
	// action's committed record; reviewPublication (capacity 1) serializes review publication and reconciliation, so
	// one intent is never published twice.
	actionAuditMu     sync.Mutex
	reviewPublication chan struct{}
	// repositoryCheckouts advances created repositories for a worker and returns its clone commands (#540).
	repositoryCheckouts func(workerID string, projects []projectRecord, results []workerapi.CloneResult) ([]workerapi.CloneCommand, error)
	// checkoutDeletions records deletion results and returns this worker's checkout deletion commands (#540).
	checkoutDeletions func(workerID string, results []workerapi.DeletionResult) ([]workerapi.DeletionCommand, error)
}

// ponytail: worker presence resets on restart; persist it only if offline history becomes a requirement.

type workerRecord struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	LastSeen time.Time `json:"last_seen"`
	// Providers are the installed coding CLIs the worker detected, with their version and sign-in state.
	Providers       []workerapi.ProviderStatus `json:"providers,omitempty"`
	ProtocolVersion int                        `json:"protocol_version,omitempty"`
	ReleaseRevision string                     `json:"release_revision,omitempty"`
	Features        []string                   `json:"features,omitempty"`
	SkippedProjects []workerapi.SkippedProject `json:"skipped_projects,omitempty"`
}

type projectRecord struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Branch     string    `json:"branch"`
	GitRemote  string    `json:"git_remote,omitempty"`
	Head       string    `json:"head,omitempty"`
	WorkerID   string    `json:"worker_id"`
	WorkerName string    `json:"worker_name"`
	LastSeen   time.Time `json:"last_seen"`
	// Verification is the worker's verify-command setup for this checkout; empty when the worker does not report it.
	Verification string `json:"verification,omitempty"`
	// VerificationEnvironments are the environments the worker reports it can verify this checkout in (#873); nil when
	// it does not report them.
	VerificationEnvironments []string `json:"verification_environments,omitempty"`
	// VerificationRequirements are what the worker's operator-declared verify groups need (#873).
	VerificationRequirements []string `json:"verification_requirements,omitempty"`
}

type workerStatus struct {
	workerRecord
	Status string `json:"status"`
}

type projectStatus struct {
	projectRecord
	WorkerStatus string `json:"worker_status"`
}

func newMux() http.Handler {
	registry := newWorkerRegistry()
	products := newProductStore()
	agents := newAgentProfileStore()
	return newMuxWithStores(
		newObjectiveStore(products), newWorkflowStore(), agents, products, registry,
		newAgentRunStore(registry, agents),
	)
}

func newPersistentMux(dataDir string, oauth *authConfig) (http.Handler, error) {
	absoluteDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	if err := os.MkdirAll(absoluteDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	products, err := openProductStore(filepath.Join(absoluteDir, "products.json"))
	if err != nil {
		return nil, err
	}
	if products.checkoutDeletions, err = openCheckoutDeletionStore(filepath.Join(absoluteDir, "checkout-deletions.json")); err != nil {
		return nil, err
	}
	if products.repositoryRequests, err = openRepositoryRequestStore(filepath.Join(absoluteDir, "repository-requests.json")); err != nil {
		return nil, err
	}
	products.repositoryRequests.oauth = oauth
	if products.stories, err = openStoryStore(filepath.Join(absoluteDir, "stories.json"), products); err != nil {
		return nil, err
	}
	objectives, err := openObjectiveStore(filepath.Join(absoluteDir, "objectives.json"), products)
	if err != nil {
		return nil, err
	}
	workflows, err := openWorkflowStore(filepath.Join(absoluteDir, "workflows.json"))
	if err != nil {
		return nil, err
	}
	agents, err := openAgentProfileStore(filepath.Join(absoluteDir, "agents.json"))
	if err != nil {
		return nil, err
	}
	registry := newWorkerRegistry()
	registry.actionAuditPath = filepath.Join(absoluteDir, gitHubActionAuditFile)
	runs, err := openAgentRunStore(filepath.Join(absoluteDir, "agent-runs.json"), registry, agents)
	if err != nil {
		return nil, err
	}
	if runs.graphs, err = openWorkGraphStore(filepath.Join(absoluteDir, "work-graphs.json"), runs, objectives, agents, workflows); err != nil {
		return nil, err
	}
	if strings.EqualFold(os.Getenv("ZENCHRON_STARTUP_QUIESCED"), "true") {
		runs.quiesced = true
	}
	return controlPlane{Handler: newMuxWithStores(objectives, workflows, agents, products, registry, runs), objectives: objectives}, nil
}

func newWorkerRegistry() *workerRegistry {
	return &workerRegistry{
		workers:           make(map[string]workerRecord),
		projects:          make(map[string]projectRecord),
		github:            newGitHubClient(),
		githubReview:      newGitHubClientFor(gitHubRoleReview),
		githubIntegration: newGitHubClientFor(gitHubRoleIntegration),
		reviewPublication: make(chan struct{}, 1),
	}
}

func newMuxWithStores(
	objectives *objectiveStore, workflows *workflowStore, agents *agentProfileStore, products *productStore,
	registry *workerRegistry, runs *agentRunStore,
) http.Handler {
	registry.runs = runs
	products.repositoryOf, products.registry = registry.repositoryOf, registry
	products.workflows = workflows
	if products.repositoryRequests == nil {
		products.repositoryRequests = &repositoryRequestStore{items: map[string]repositoryRequest{}, pending: map[string]pendingRepositoryAuthorization{}, registering: map[string]bool{}}
	}
	products.repositoryRequests.onlineWorker = registry.onlineWorker
	products.repositoryRequests.registerProduct = products.registerCreatedRepository
	products.repositoryRequests.repositoryID = registry.github.repositoryID
	registry.repositoryCheckouts = products.repositoryRequests.checkouts
	if products.checkoutDeletions == nil {
		products.checkoutDeletions = &checkoutDeletionStore{items: map[string]checkoutDeletion{}}
	}
	products.checkoutDeletions.products, products.checkoutDeletions.onlineProject = products, registry.onlineProject
	products.checkoutDeletions.activeRun = runs.hasActiveRun
	products.deletionReserved = products.checkoutDeletions.isReserved
	registry.checkoutDeletions = products.checkoutDeletions.deletions
	if runs.graphs == nil {
		runs.graphs = newWorkGraphStore(runs, objectives, agents, workflows)
	}
	if products.stories == nil {
		products.stories = &storyStore{items: map[string]story{}, products: products}
	}
	objectives.runs = runs
	mux := http.NewServeMux()
	runs.graphs.routes(mux)
	products.stories.runs, runs.stories, products.stories.objectives = runs, products.stories, objectives
	if cancelled := products.stories.cancelOrphanDiscoveries(); len(cancelled) > 0 {
		log.Printf("cancelled %d orphan discovery runs left by an interrupted request", len(cancelled))
	}
	products.stories.routes(mux)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "revision": os.Getenv("ZENCHRON_RELEASE_REVISION")})
	})
	mux.HandleFunc("GET /api/v1/system/status", func(w http.ResponseWriter, r *http.Request) {
		writeLocalSystemStatus(w, r, registry, runs.graphs)
	})
	mux.HandleFunc("GET /api/v1/system/organization", products.organization)
	mux.HandleFunc("PUT /api/v1/system/organization", products.updateOrganization)
	// The policy is served from the store runs are claimed under, so the API and claims cannot disagree.
	if objectives.products.verification == nil {
		objectives.products.verification = &verificationSettingsStore{settings: defaultVerificationSettings()}
	}
	objectives.products.verification.repositoryOf = registry.repositoryOf
	objectives.products.verification.projects = registry.verificationProjects
	objectives.products.verification.productsOf = objectives.products.productsOfRepositories
	objectives.products.verification.productVisible = func(access requestAccess, productID string) bool {
		item, exists := objectives.products.get(productID)
		return exists && item.visible(access)
	}
	mux.HandleFunc("GET /api/v1/verification-settings", objectives.products.verification.get)
	mux.HandleFunc("PUT /api/v1/verification-settings", objectives.products.verification.put)
	mux.HandleFunc("GET /api/v1/system/update", systemUpdateStatus)
	mux.HandleFunc("GET /api/v1/system/github-capabilities", registry.gitHubCapabilities)
	mux.HandleFunc("GET /api/v1/system/update/active-runs", func(w http.ResponseWriter, r *http.Request) {
		activeSystemRunCount(w, r, runs)
	})
	mux.HandleFunc("GET /api/v1/system/update/worker-compatible", func(w http.ResponseWriter, r *http.Request) {
		activeSystemWorkerCompatibility(w, r, registry)
	})
	mux.HandleFunc("POST /api/v1/system/update/check", requestSystemUpdate)
	mux.HandleFunc("POST /api/v1/system/update/quiesce", func(w http.ResponseWriter, r *http.Request) {
		setRunAdmission(w, r, runs, true)
	})
	mux.HandleFunc("DELETE /api/v1/system/update/quiesce", func(w http.ResponseWriter, r *http.Request) {
		setRunAdmission(w, r, runs, false)
	})
	mux.HandleFunc("GET /api/v1/workers", registry.listWorkers)
	mux.HandleFunc("GET /api/v1/workers/healthz", registry.ready)
	mux.HandleFunc("GET /api/v1/projects", registry.listProjects)
	mux.HandleFunc("GET /api/v1/projects/{id}/pull-requests", registry.listGitHubPullRequests)
	mux.HandleFunc("GET /api/v1/projects/{id}/pull-request-history", registry.listGitHubPullRequestHistory)
	mux.HandleFunc("GET /api/v1/projects/{id}/workflow-run-history", registry.listGitHubWorkflowRunHistory)
	mux.HandleFunc("GET /api/v1/projects/{id}/pull-requests/{number}/diff", registry.getGitHubPullRequestDiff)
	mux.HandleFunc("POST /api/v1/projects/{id}/pull-requests/{number}/reviews", registry.reviewGitHubPullRequest)
	mux.HandleFunc("POST /api/v1/projects/{id}/pull-requests/{number}/merge", registry.mergeGitHubPullRequest)
	mux.HandleFunc("GET /api/v1/projects/{id}/issues", registry.listGitHubIssues)
	mux.HandleFunc("POST /api/v1/projects/{id}/issues/{number}/comments", registry.commentGitHubIssue)
	mux.HandleFunc("PATCH /api/v1/projects/{id}/issues/{number}", registry.updateGitHubIssue)
	mux.HandleFunc("PUT /api/v1/workers/{id}/heartbeat", registry.heartbeat)
	mux.HandleFunc("GET /api/v1/objectives", objectives.list)
	mux.HandleFunc("POST /api/v1/objectives", objectives.create)
	mux.HandleFunc("PATCH /api/v1/objectives/{id}", objectives.update)
	mux.HandleFunc("POST /api/v1/objectives/{id}/decomposition", objectives.requestDecomposition)
	mux.HandleFunc("POST /api/v1/objectives/{id}/decomposition/{run}/approval", objectives.approveDecomposition)
	mux.HandleFunc("POST /api/v1/objectives/{id}/decompositions/{run}/decision", objectives.resolveDecompositionDecision)
	mux.HandleFunc("POST /api/v1/objectives/{id}/github-issue", objectives.linkGitHubIssue)
	mux.HandleFunc("POST /api/v1/objectives/{id}/github-issues/import", objectives.importGitHubIssues)
	mux.HandleFunc("GET /api/v1/products/{id}/regression-obligations", objectives.listObligations)
	mux.HandleFunc("POST /api/v1/regression-obligations/{id}/retire", objectives.retireObligation)
	mux.HandleFunc("POST /api/v1/objectives/{id}/github-issue/refresh", objectives.refreshGitHubIssue)
	mux.HandleFunc("POST /api/v1/objectives/{id}/github-issue/resolve", objectives.resolveGitHubIssueText)
	mux.HandleFunc("POST /api/v1/objectives/{id}/accept", objectives.accept)
	mux.HandleFunc("PUT /api/v1/objectives/{id}/delegation", objectives.setObjectiveDelegation)
	mux.HandleFunc("DELETE /api/v1/objectives/{id}/delegation", objectives.setObjectiveDelegation)
	mux.HandleFunc("PUT /api/v1/products/{id}/delegation", objectives.setProductDelegation)
	mux.HandleFunc("PUT /api/v1/products/{id}/delivery-delegation", objectives.setDeliveryDelegation)
	mux.HandleFunc("DELETE /api/v1/products/{id}/delivery-delegation", objectives.setDeliveryDelegation)
	mux.HandleFunc("POST /api/v1/products/{id}/repository-model", objectives.requestRepositoryModel)
	mux.HandleFunc("GET /api/v1/products/{id}/repository-model", objectives.repositoryModels)
	mux.HandleFunc("GET /api/v1/products/{id}/repository-intelligence", objectives.repositoryIntelligence)
	mux.HandleFunc("DELETE /api/v1/products/{id}/delegation", objectives.setProductDelegation)
	mux.HandleFunc("POST /api/v1/objectives/{id}/acceptance-check", objectives.requestAcceptanceCheck)
	mux.HandleFunc("POST /api/v1/objectives/{id}/specification", objectives.publishSpecification)
	mux.HandleFunc("GET /api/v1/workflows", workflows.list)
	mux.HandleFunc("POST /api/v1/workflows", workflows.create)
	mux.HandleFunc("PUT /api/v1/workflows/{id}", workflows.save)
	mux.HandleFunc("POST /api/v1/workflows/{id}/validate", runs.graphs.validateWorkflow)
	mux.HandleFunc("GET /api/v1/agents", agents.list)
	mux.HandleFunc("POST /api/v1/agents", agents.create)
	mux.HandleFunc("PUT /api/v1/agents/{id}", agents.update)
	mux.HandleFunc("GET /api/v1/context-policies", agents.listContextPolicies)
	mux.HandleFunc("POST /api/v1/context-policies", agents.createContextPolicy)
	mux.HandleFunc("PUT /api/v1/context-policies/{id}", agents.updateContextPolicy)
	mux.HandleFunc("GET /api/v1/instruction-packs", agents.listInstructionPacks)
	mux.HandleFunc("POST /api/v1/instruction-packs", agents.createInstructionPack)
	mux.HandleFunc("PUT /api/v1/instruction-packs/{id}", agents.updateInstructionPack)
	mux.HandleFunc("GET /api/v1/personas", agents.listPersonas)
	mux.HandleFunc("POST /api/v1/personas", agents.createPersona)
	mux.HandleFunc("PUT /api/v1/personas/{id}", agents.updatePersona)
	mux.HandleFunc("GET /api/v1/products", products.list)
	mux.HandleFunc("POST /api/v1/products", products.create)
	mux.HandleFunc("PUT /api/v1/products/{id}", products.update)
	mux.HandleFunc("POST /api/v1/products/{id}/restore", products.restoreHandler)
	mux.HandleFunc("GET /api/v1/repository-requests", products.repositoryRequests.list)
	mux.HandleFunc("POST /api/v1/repository-requests", products.repositoryRequests.create)
	mux.HandleFunc("POST /api/v1/repository-requests/{id}/authorize", products.repositoryRequests.authorize)
	mux.HandleFunc("GET "+repositoryCreateCallback, products.repositoryRequests.callback)
	mux.HandleFunc("POST /api/v1/repository-requests/{id}/retry", products.repositoryRequests.retry)
	mux.HandleFunc("GET /api/v1/checkout-deletions", products.checkoutDeletions.list)
	mux.HandleFunc("POST /api/v1/checkout-deletions", products.checkoutDeletions.create)
	mux.HandleFunc("POST /api/v1/checkout-deletions/{id}/retry", products.checkoutDeletions.retry)
	mux.HandleFunc("GET /api/v1/agent-runs", runs.list)
	mux.HandleFunc("GET /api/v1/agent-runs/{id}", runs.showRun)
	mux.HandleFunc("GET /api/v1/agent-evaluations", runs.agentEvaluations)
	mux.HandleFunc("GET /api/v1/agent-runs/{id}/diff", runs.authorized(runs.diff))
	mux.HandleFunc("POST /api/v1/agent-runs/{id}/cancel", runs.authorized(runs.cancel))
	mux.HandleFunc("POST /api/v1/agent-runs/{id}/comments", runs.authorized(runs.addComment))
	mux.HandleFunc("POST /api/v1/agent-runs/{id}/request-changes", runs.authorized(runs.requestChanges))
	mux.HandleFunc("POST /api/v1/agent-runs", runs.create)
	mux.HandleFunc("POST /api/v1/issue-batches", runs.createIssueBatch)
	mux.HandleFunc("GET /api/v1/issue-batches/{id}", runs.issueBatch)
	mux.HandleFunc("POST /api/v1/issue-batches/{id}/admit", runs.admitIssueBatch)
	mux.HandleFunc("POST /api/v1/workers/{id}/agent-runs/claim", runs.claim)
	mux.HandleFunc("POST /api/v1/workers/{id}/agent-runs/{requestID}/progress", runs.progress)
	mux.HandleFunc("GET /api/v1/agent-runs/{id}/events", runs.authorized(runs.listEvents))
	mux.HandleFunc("GET /api/v1/agent-runs/{id}/pull-request", runs.authorized(runs.pullRequestStatus))
	mux.HandleFunc("POST /api/v1/agent-runs/{id}/publish", runs.authorized(runs.publish))
	mux.HandleFunc("POST /api/v1/agent-runs/{id}/evidence", runs.authorized(runs.recordEvidence))
	// Not wrapped in runs.authorized, which sees only live runs: defects are mostly found after a delivered run is
	// archived, so the handler checks repository access on the live or archived run itself.
	mux.HandleFunc("POST /api/v1/agent-runs/{id}/escaped-defects", runs.recordEscapedDefect)
	mux.HandleFunc("POST /api/v1/agent-runs/{id}/sync-reviews", runs.authorized(runs.syncReviews))
	mux.HandleFunc("POST "+gitHubWebhookPath, runs.gitHubWebhook)
	mux.HandleFunc("POST /api/v1/projects/{id}/issues", registry.createGitHubIssue)
	mux.HandleFunc("PUT /api/v1/workers/{id}/agent-runs/{requestID}", runs.finish)
	registerDashboard(mux, os.Getenv("ZENCHRON_DASHBOARD_DIR"))
	return mux
}

func registerDashboard(mux *http.ServeMux, directory string) {
	if strings.TrimSpace(directory) == "" {
		return
	}
	mux.HandleFunc("GET /{path...}", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		if !fs.ValidPath(name) {
			http.NotFound(w, r)
			return
		}
		path := filepath.Join(directory, filepath.FromSlash(name))
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			if filepath.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
			path = filepath.Join(directory, "index.html")
			if !dashboardIndexAvailable(directory) {
				http.Error(w, "dashboard assets are unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		if filepath.Base(path) == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		w.Header().Set("Content-Security-Policy", dashboardContentSecurityPolicy)
		http.ServeFile(w, r, path)
	})
}

func dashboardIndexAvailable(directory string) bool {
	if strings.TrimSpace(directory) == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(directory, "index.html"))
	return err == nil && info.Mode().IsRegular()
}

// Mantine emits inline style elements and style attributes for global classes and component values.
const dashboardContentSecurityPolicy = "default-src 'self'; base-uri 'none'; connect-src 'self'; font-src 'self' data:; " +
	"form-action 'self'; frame-ancestors 'none'; img-src 'self' data: https://avatars.githubusercontent.com; " +
	"object-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; worker-src 'self' blob:"

func (registry *workerRegistry) ready(w http.ResponseWriter, _ *http.Request) {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	for _, worker := range registry.workers {
		if time.Since(worker.LastSeen) <= workerOnlineWindow {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
	}
	http.Error(w, "no workers online", http.StatusServiceUnavailable)
}

func (registry *workerRegistry) listWorkers(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	registry.mu.RLock()
	visible := make(map[string]bool, len(registry.workers))
	for _, project := range registry.projects {
		visible[project.WorkerID] = visible[project.WorkerID] || access.allows(project.GitRemote)
	}
	workers := make([]workerStatus, 0, len(registry.workers))
	for _, worker := range registry.workers {
		// Under an access policy a user sees only workers serving a repository they may touch.
		if access.enforced && !visible[worker.ID] {
			continue
		}
		status := "offline"
		if time.Since(worker.LastSeen) <= workerOnlineWindow {
			status = "online"
		}
		workers = append(workers, workerStatus{workerRecord: worker, Status: status})
	}
	registry.mu.RUnlock()
	sort.Slice(workers, func(i, j int) bool {
		return workers[i].Name < workers[j].Name
	})
	writeJSON(w, http.StatusOK, workers)
}

func (registry *workerRegistry) listProjects(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	registry.mu.RLock()
	projects := make([]projectStatus, 0, len(registry.projects))
	for _, project := range registry.projects {
		if !access.allows(project.GitRemote) {
			continue
		}
		status := "offline"
		if time.Since(project.LastSeen) <= workerOnlineWindow {
			status = "online"
		}
		projects = append(projects, projectStatus{projectRecord: project, WorkerStatus: status})
	}
	registry.mu.RUnlock()
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].Name == projects[j].Name {
			return projects[i].WorkerID < projects[j].WorkerID
		}
		return projects[i].Name < projects[j].Name
	})
	writeJSON(w, http.StatusOK, projects)
}

func (registry *workerRegistry) heartbeat(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	decodedID, err := hex.DecodeString(id)
	if err != nil || len(decodedID) != 16 {
		http.Error(w, "worker id must be 32 hexadecimal characters", http.StatusBadRequest)
		return
	}

	var request workerapi.Heartbeat
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, "invalid heartbeat body", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		http.Error(w, "heartbeat body must contain one JSON object", http.StatusBadRequest)
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if request.Name == "" || len(request.Name) > 128 {
		http.Error(w, "worker name must be between 1 and 128 bytes", http.StatusBadRequest)
		return
	}
	if len(request.Projects) > maxProjectsPerWorker {
		http.Error(w, "too many projects in heartbeat", http.StatusBadRequest)
		return
	}
	if len(request.DeletionResults) > workerapi.MaxCloneResults {
		http.Error(w, "too many deletion results in heartbeat", http.StatusBadRequest)
		return
	}
	for i := range request.DeletionResults {
		result := &request.DeletionResults[i]
		result.DeletionID, result.AttemptID = strings.ToLower(result.DeletionID), strings.ToLower(result.AttemptID)
		if !validHexID(result.DeletionID) || !validHexID(result.AttemptID) || len(result.Error) > workerapi.MaxRunErrorSize {
			http.Error(w, "deletion results are invalid", http.StatusBadRequest)
			return
		}
	}
	if len(request.CloneResults) > workerapi.MaxCloneResults {
		http.Error(w, "too many clone results in heartbeat", http.StatusBadRequest)
		return
	}
	for i := range request.CloneResults {
		result := &request.CloneResults[i]
		result.RequestID = strings.ToLower(result.RequestID)
		result.Error = strings.TrimSpace(result.Error)
		result.ProjectID, result.Head = strings.ToLower(result.ProjectID), strings.ToLower(result.Head)
		succeeded := result.Error == "" && validHexID(result.ProjectID) && validCommitSHA(result.Head)
		failed := result.Error != "" && len(result.Error) <= workerapi.MaxRunErrorSize && result.ProjectID == "" && result.Head == ""
		result.AttemptID = strings.ToLower(result.AttemptID)
		if !validHexID(result.RequestID) || !validHexID(result.AttemptID) || succeeded == failed {
			http.Error(w, "clone results are invalid", http.StatusBadRequest)
			return
		}
	}
	if !validProviderStatuses(request.Providers) {
		http.Error(w, "worker providers are invalid", http.StatusBadRequest)
		return
	}
	if expected := os.Getenv("ZENCHRON_RELEASE_REVISION"); expected != "" &&
		(request.ProtocolVersion != workerapi.ProtocolVersion || request.ReleaseRevision != expected) {
		http.Error(w, "worker release does not match the active control plane", http.StatusConflict)
		return
	}

	seen := make(map[string]struct{}, len(request.Projects))
	for i := range request.Projects {
		project := &request.Projects[i]
		project.ID = strings.ToLower(project.ID)
		decodedProjectID, err := hex.DecodeString(project.ID)
		if err != nil || len(decodedProjectID) != 16 {
			http.Error(w, "project id must be 32 hexadecimal characters", http.StatusBadRequest)
			return
		}
		project.Name = strings.TrimSpace(project.Name)
		if project.Name == "" || len(project.Name) > 255 {
			http.Error(w, "project name must be between 1 and 255 bytes", http.StatusBadRequest)
			return
		}
		if len(project.Branch) > 255 || strings.ContainsAny(project.Branch, "\r\n") {
			http.Error(w, "project branch is invalid", http.StatusBadRequest)
			return
		}
		project.Branch = strings.TrimSpace(project.Branch)
		if project.Branch == "" {
			project.Branch = "Unknown"
		}
		if !validGitRemote(project.Remote) {
			http.Error(w, "project Git remote is invalid", http.StatusBadRequest)
			return
		}
		if _, exists := seen[project.ID]; exists {
			http.Error(w, "project ids must be unique per worker", http.StatusBadRequest)
			return
		}
		seen[project.ID] = struct{}{}
	}

	now := time.Now().UTC()
	worker := workerRecord{
		ID: id, Name: request.Name, LastSeen: now, Providers: request.Providers,
		ProtocolVersion: request.ProtocolVersion, ReleaseRevision: request.ReleaseRevision, Features: request.Features,
	}
	registry.mu.Lock()
	registry.workers[id] = worker
	for key, project := range registry.projects {
		if project.WorkerID == id {
			delete(registry.projects, key)
		}
	}
	access := accessFor(r)
	claimed := make(map[string]bool, len(registry.projects))
	for _, project := range registry.projects {
		if time.Since(project.LastSeen) <= workerOnlineWindow {
			claimed[project.ID] = true
		}
	}
	for _, project := range request.Projects {
		// An enrolled worker registers only the repositories it was approved for, and never a project id
		// another worker already registered: lookups by project id must name exactly one checkout.
		if !access.allows(project.Remote) {
			worker.SkippedProjects = append(worker.SkippedProjects, workerapi.SkippedProject{
				ID: project.ID, Reason: workerapi.SkippedProjectRepositoryNotGranted,
			})
			continue
		}
		if claimed[project.ID] {
			worker.SkippedProjects = append(worker.SkippedProjects, workerapi.SkippedProject{
				ID: project.ID, Reason: workerapi.SkippedProjectRegisteredElsewhere,
			})
			continue
		}
		key := id + ":" + project.ID
		registry.projects[key] = projectRecord{
			ID: project.ID, Name: project.Name, Branch: project.Branch, GitRemote: project.Remote,
			Head: reportedHead(project.Head), WorkerID: id, WorkerName: request.Name, LastSeen: now,
			Verification:             reportedVerification(project.Verification),
			VerificationEnvironments: reportedVerificationEnvironments(project.VerificationEnvironments),
			VerificationRequirements: reportedVerificationRequirements(project.VerificationRequirements),
		}
	}
	registered := make([]projectRecord, 0, len(request.Projects))
	for _, project := range registry.projects {
		if project.WorkerID == id {
			registered = append(registered, project)
		}
	}
	registry.mu.Unlock()
	reply := struct {
		workerRecord
		Clones    []workerapi.CloneCommand    `json:"clones,omitempty"`
		Deletions []workerapi.DeletionCommand `json:"deletions,omitempty"`
	}{workerRecord: worker}
	// Deletion results are recorded first: a failed save answers 503 before any clone state changes, and the
	// worker resends the results with its next heartbeat.
	if registry.checkoutDeletions != nil {
		commands, err := registry.checkoutDeletions(id, request.DeletionResults)
		if err != nil {
			http.Error(w, "checkout deletion state could not be saved; retry heartbeat", http.StatusServiceUnavailable)
			return
		}
		reply.Deletions = commands
	}
	if registry.repositoryCheckouts != nil {
		commands, err := registry.repositoryCheckouts(id, registered, request.CloneResults)
		if err != nil {
			// A non-2xx response makes the worker retain/replay clone results and their receipts.
			// Never acknowledge receipt of a clone before the request transition is durable.
			http.Error(w, "repository checkout state could not be saved; retry heartbeat", http.StatusServiceUnavailable)
			return
		}
		reply.Clones = commands
	}
	writeJSON(w, http.StatusOK, reply)
}

func validProviderStatuses(providers []workerapi.ProviderStatus) bool {
	if len(providers) > maxWorkerProviders {
		return false
	}
	for _, provider := range providers {
		// The trust boundary: a worker reports only provider ids a worker kind can execute, never arbitrary names.
		if !workerapi.ExecutableProvider(provider.ID) || len(provider.Version) > 100 || len(provider.Reason) > workerapi.MaxProviderReasonSize ||
			strings.ContainsAny(provider.Version+provider.Reason, "\r\n") {
			return false
		}
	}
	return true
}

func (registry *workerRegistry) onlineWorker(id string) (workerRecord, bool) {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	worker, exists := registry.workers[id]
	return worker, exists && time.Since(worker.LastSeen) <= workerOnlineWindow
}

func (registry *workerRegistry) onlineProject(id string) (projectRecord, bool) {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	for _, project := range registry.projects {
		if project.ID == id && time.Since(project.LastSeen) <= workerOnlineWindow {
			return project, true
		}
	}
	return projectRecord{}, false
}

func validGitRemote(remote string) bool {
	if remote == "" {
		return true
	}
	if len(remote) > 512 || strings.ContainsAny(remote, "@?#\\\r\n\t ") {
		return false
	}
	host, path, ok := strings.Cut(remote, "/")
	parsed, err := url.Parse("https://" + host)
	if !ok || err != nil || parsed.Hostname() == "" || parsed.Path != "" || path == "" {
		return false
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func sameRepository(left, right string) bool {
	if left == right {
		return true
	}
	leftHost, leftPath, leftHasPath := strings.Cut(left, "/")
	rightHost, rightPath, rightHasPath := strings.Cut(right, "/")
	return leftHasPath && rightHasPath && strings.EqualFold(leftHost, "github.com") &&
		strings.EqualFold(rightHost, "github.com") && strings.EqualFold(leftPath, rightPath)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// reportedHead keeps a worker-reported checkout commit only when it is a well-formed SHA.
func reportedHead(head string) string {
	if head == "" || !validCommitSHA(head) {
		return ""
	}
	return head
}

// reportedVerification keeps only the two values a worker may report; anything else is treated as not reported.
// reportedVerificationEnvironments keeps the known environments a worker reports, nil when it reports none at all.
func reportedVerificationEnvironments(values []string) []string {
	if values == nil {
		return nil
	}
	known := []string{}
	for _, value := range values {
		if (value == workerapi.VerificationEnvironmentHostConfined || value == workerapi.VerificationEnvironmentVM) &&
			!slices.Contains(known, value) {
			known = append(known, value)
		}
	}
	return known
}

// reportedVerificationRequirements keeps the known requirements a worker reports. An unknown one is dropped: the
// worker enforces its own declarations at verification regardless.
func reportedVerificationRequirements(values []string) []string {
	var known []string
	for _, requirement := range []string{workerapi.VerificationRequirementGuestToolchain,
		workerapi.VerificationRequirementLoopbackListener} {
		if slices.Contains(values, requirement) {
			known = append(known, requirement)
		}
	}
	return known
}

func reportedVerification(value string) string {
	if value == workerapi.VerificationSetupConfigured || value == workerapi.VerificationSetupMissing {
		return value
	}
	return ""
}
