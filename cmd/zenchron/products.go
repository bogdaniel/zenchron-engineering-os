package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type product struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	Description           string `json:"description"`
	ConfigurationRevision int    `json:"configuration_revision"`
	DefaultWorkflowID     string `json:"default_workflow_id,omitempty"`
	// WorkflowHistory records every change of DefaultWorkflowID, oldest first; entries are only appended (#626).
	// ponytail: unbounded like objective binding history; defaults change rarely, cap it if a record grows large.
	WorkflowHistory []workflowBindingChange `json:"workflow_history,omitempty"`
	// MonthlyBudgetCents is a reporting-only monthly spending budget in US cents; zero means none. Nothing enforces it.
	MonthlyBudgetCents int64    `json:"monthly_budget_cents,omitempty"`
	RepositoryIDs      []string `json:"repository_ids"`
	// ponytail: history is bounded by maxStateFileSize; add archival only if product edits approach that limit.
	ConfigurationHistory []productConfigurationRevision `json:"configuration_history,omitempty"`
	CreatedAt            time.Time                      `json:"created_at"`
	UpdatedAt            time.Time                      `json:"updated_at"`
	// CreatedBy is the GitHub login that created the product under an access policy.
	CreatedBy string `json:"created_by,omitempty"`
	// AccessRepositories maps each linked project id to its repository, recorded when the project is
	// linked under an access policy. Whoever may touch one of them may see and edit the product. They are
	// stored because a project id resolves to a repository only while its worker is registered, and they
	// are never returned: a viewer may lack access to some of them.
	AccessRepositories map[string]string `json:"access_repositories,omitempty"`
	// ArchivedAt marks a product removed from the catalog. Its record, history and knowledge are kept and its objectives
	// keep their links; local checkouts and GitHub repositories are never touched by archiving.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	ArchivedBy string     `json:"archived_by,omitempty"`
	// RepositoryModels are the latest revision-bound repository models (#57), at most maxRepositoryModels.
	RepositoryModels []repositoryModel `json:"repository_models,omitempty"`
	// DesignReferences point at design documents committed to the product's repositories at exact commits (#558).
	DesignReferences []designReference `json:"design_references,omitempty"`
	// Delegation is the product's plan-approval delegation (#629); nil means every plan is approved by hand.
	Delegation *planDelegation `json:"delegation,omitempty"`
	// DeliveryDelegation is the person's bounded grant of publication (and merge) to a named delegate (#632).
	DeliveryDelegation *deliveryDelegation `json:"delivery_delegation,omitempty"`
	KnowledgeRevision  int                 `json:"knowledge_revision,omitempty"`
	Knowledge          []productKnowledge  `json:"knowledge,omitempty"`
	// KnowledgeWithdrawals correct knowledge without rewriting it (#815): a withdrawn entry stays in Knowledge with its
	// provenance but no longer reaches agent context, nor does any organization copy promoted from it.
	KnowledgeWithdrawals []knowledgeWithdrawal `json:"knowledge_withdrawals,omitempty"`
}

type productConfigurationRevision struct {
	Revision           int               `json:"revision"`
	Name               string            `json:"name"`
	Description        string            `json:"description"`
	RepositoryIDs      []string          `json:"repository_ids"`
	DefaultWorkflowID  string            `json:"default_workflow_id,omitempty"`
	MonthlyBudgetCents int64             `json:"monthly_budget_cents,omitempty"`
	ChangedBy          string            `json:"changed_by,omitempty"`
	ChangedAt          time.Time         `json:"changed_at"`
	AccessRepositories map[string]string `json:"access_repositories,omitempty"`
}

type productStore struct {
	mu                   sync.RWMutex
	items                map[string]product
	organizationSettings *organizationSettings
	// verification is the verification environment policy (#873), stored beside the products.
	verification                  *verificationSettingsStore
	organizationKnowledgeRevision int
	organizationKnowledge         []productKnowledge
	path                          string
	// repositoryOf resolves a project id to its repository; set when the store is wired to the registry.
	repositoryOf func(projectID string) (string, bool)
	// registry reaches GitHub to verify design references (#558); set with repositoryOf.
	registry  *workerRegistry
	workflows *workflowStore
	// repositoryRequests holds requests to create a product's GitHub repository (#540).
	repositoryRequests *repositoryRequestStore
	// checkoutDeletions holds confirmed deletions of removed products' local checkouts (#540).
	checkoutDeletions *checkoutDeletionStore
	// stories holds the product's discovery records (#621).
	stories *storyStore
	// deletionReserved reports whether a checkout deletion holds the project; such a project cannot be linked to,
	// or restored with, an active product until the deletion settles.
	deletionReserved func(projectID string) bool
}

type productStoreState struct {
	Version                       int                `json:"version"`
	Items                         map[string]product `json:"items"`
	OrganizationKnowledgeRevision int                `json:"organization_knowledge_revision,omitempty"`
	OrganizationKnowledge         []productKnowledge `json:"organization_knowledge,omitempty"`
}

// visible reports whether the caller may see and edit a product: an administrator, anyone who may touch
// one of its repositories, and, for a product without repositories, its creator. A creator who lost
// every repository of the product no longer sees it.
func (item product) visible(access requestAccess) bool {
	if !access.enforced || access.admin {
		return true
	}
	if len(item.AccessRepositories) == 0 {
		return access.owns(item.CreatedBy)
	}
	for _, repository := range item.AccessRepositories {
		if access.allows(repository) {
			return true
		}
	}
	return false
}

// public is the product as returned by the API.
func (item product) public() product {
	item.AccessRepositories = nil
	item.ConfigurationHistory = nil
	item.Knowledge = nil
	// Served only by the design-references endpoint, which filters them by repository access (#558).
	item.DesignReferences = nil
	// Served by the repository-model endpoint, which filters by repository access (#57).
	item.RepositoryModels = nil
	item.ConfigurationRevision = item.configurationRevision()
	return item
}

func (item product) configurationRevision() int {
	if item.ConfigurationRevision < 1 {
		return 1
	}
	return item.ConfigurationRevision
}

// accessRepositories returns the repository of every linked project. Under an access policy a product
// may only gain projects the caller can access; projects it already links keep their recorded
// repository, so a product stays editable while a linked project's worker is not registered and by a
// user who may touch only some of its repositories.
func (store *productStore) accessRepositories(access requestAccess, projectIDs []string, linked map[string]string) (map[string]string, bool) {
	repositories := make(map[string]string, len(projectIDs))
	for _, projectID := range projectIDs {
		if repository, kept := linked[projectID]; kept {
			repositories[projectID] = repository
			continue
		}
		if !access.enforced {
			// Without a policy nothing is checked or recorded for a newly linked project.
			continue
		}
		repository, known := "", false
		if store.repositoryOf != nil {
			repository, known = store.repositoryOf(projectID)
		}
		if !known || !access.allows(repository) {
			return nil, false
		}
		repositories[projectID] = repository
	}
	return repositories, true
}

func newProductStore() *productStore {
	return &productStore{items: make(map[string]product),
		verification: &verificationSettingsStore{settings: defaultVerificationSettings()}}
}

func openProductStore(path string) (*productStore, error) {
	store := newProductStore()
	store.path = path
	var state productStoreState
	exists, err := loadStateFile(path, &state)
	if err != nil {
		return nil, fmt.Errorf("load products: %w", err)
	}
	if exists {
		if state.Version != stateFileVersion || state.Items == nil {
			return nil, fmt.Errorf("load products: unsupported or invalid state")
		}
		for id, item := range state.Items {
			if id != item.ID || !validStoredProduct(item) {
				return nil, fmt.Errorf("load products: invalid record %q", id)
			}
		}
		if state.OrganizationKnowledge == nil {
			state.OrganizationKnowledge = []productKnowledge{}
		}
		if !validProductKnowledge(state.OrganizationKnowledge, state.OrganizationKnowledgeRevision, productKnowledgeOrganization) {
			return nil, fmt.Errorf("load products: invalid organization knowledge")
		}
		if !validOrganizationKnowledge(state.OrganizationKnowledge, state.Items) {
			return nil, fmt.Errorf("load products: organization knowledge has no matching product source")
		}
		store.items = state.Items
		store.organizationKnowledgeRevision = state.OrganizationKnowledgeRevision
		store.organizationKnowledge = state.OrganizationKnowledge
	}
	var settingsState organizationSettingsState
	settingsExists, err := loadStateFile(organizationSettingsPath(path), &settingsState)
	if err != nil {
		return nil, fmt.Errorf("load organization settings: %w", err)
	}
	// Earlier versions accepted an empty timezone as UTC. Preserve that meaning on
	// reload without rewriting the snapshot; the next authorized save persists UTC.
	if settingsExists && settingsState.Settings != nil && settingsState.Settings.Timezone == "" {
		settingsState.Settings.Timezone = "UTC"
	}
	if settingsExists && (settingsState.Version != stateFileVersion || settingsState.Settings == nil ||
		!validStoredOrganizationSettings(*settingsState.Settings, store.items)) {
		return nil, fmt.Errorf("load organization settings: unsupported or invalid state")
	}
	store.organizationSettings = settingsState.Settings
	if store.verification, err = openVerificationSettingsStore(path); err != nil {
		return nil, err
	}
	return store, nil
}

func (store *productStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	// ponytail: serialize snapshots under the store lock; move to a transactional writer if write traffic grows.
	return writeStateFile(store.path, productStoreState{Version: stateFileVersion, Items: store.items,
		OrganizationKnowledgeRevision: store.organizationKnowledgeRevision,
		OrganizationKnowledge:         store.organizationKnowledge})
}

func validStoredProduct(item product) bool {
	id, err := hex.DecodeString(item.ID)
	if err != nil || len(id) != 16 || item.ID != strings.ToLower(item.ID) ||
		strings.TrimSpace(item.Name) == "" || len(item.Name) > 100 || len(item.Description) > 2000 ||
		item.RepositoryIDs == nil || item.ConfigurationRevision < 0 || item.CreatedAt.IsZero() || item.UpdatedAt.IsZero() ||
		!validMonthlyBudget(item.MonthlyBudgetCents) || len(item.ArchivedBy) > 100 ||
		item.ArchivedAt != nil && item.ArchivedAt.IsZero() {
		return false
	}
	if item.DefaultWorkflowID != "" {
		if len(item.DefaultWorkflowID) > 100 || strings.TrimSpace(item.DefaultWorkflowID) != item.DefaultWorkflowID {
			return false
		}
	}
	if !validProductKnowledge(item.Knowledge, item.KnowledgeRevision, productKnowledgeProduct) {
		return false
	}
	if slices.ContainsFunc(item.Knowledge, func(entry productKnowledge) bool { return entry.ProductID != item.ID }) {
		return false
	}
	if !validKnowledgeWithdrawals(item.KnowledgeWithdrawals, item.Knowledge) {
		return false
	}
	seen := make(map[string]struct{}, len(item.RepositoryIDs))
	for _, repositoryID := range item.RepositoryIDs {
		decoded, err := hex.DecodeString(repositoryID)
		if err != nil || len(decoded) != 16 || repositoryID != strings.ToLower(repositoryID) {
			return false
		}
		if _, exists := seen[repositoryID]; exists {
			return false
		}
		seen[repositoryID] = struct{}{}
	}
	previousRevision := 0
	for _, revision := range item.ConfigurationHistory {
		if previousRevision > 0 && revision.Revision != previousRevision+1 ||
			revision.Revision < 1 || revision.Revision > item.configurationRevision() ||
			strings.TrimSpace(revision.Name) == "" || len(revision.Name) > 100 || len(revision.Description) > 2000 ||
			len(revision.ChangedBy) > 100 || revision.ChangedAt.IsZero() || !validMonthlyBudget(revision.MonthlyBudgetCents) {
			return false
		}
		if revision.DefaultWorkflowID != "" && (len(revision.DefaultWorkflowID) > 100 ||
			strings.TrimSpace(revision.DefaultWorkflowID) != revision.DefaultWorkflowID) {
			return false
		}
		if !validProductRepositoryIDs(revision.RepositoryIDs) {
			return false
		}
		for id, repository := range revision.AccessRepositories {
			if !slices.Contains(revision.RepositoryIDs, id) || !validGitRemote(repository) {
				return false
			}
		}
		previousRevision = revision.Revision
	}
	if len(item.ConfigurationHistory) > 0 && previousRevision != item.configurationRevision() {
		return false
	}
	if len(item.ConfigurationHistory) > 0 {
		latest := item.ConfigurationHistory[len(item.ConfigurationHistory)-1]
		if latest.Name != item.Name || latest.Description != item.Description ||
			latest.DefaultWorkflowID != item.DefaultWorkflowID || latest.MonthlyBudgetCents != item.MonthlyBudgetCents ||
			!slices.Equal(latest.RepositoryIDs, item.RepositoryIDs) {
			return false
		}
	}
	return true
}

// maxMonthlyBudgetCents bounds a product's reporting budget at US$10 million a month.
const maxMonthlyBudgetCents = 1_000_000_000

const monthlyBudgetProblem = "monthly_budget_cents must be between 0 and 1000000000 (US$10 million)"

func validMonthlyBudget(cents int64) bool { return cents >= 0 && cents <= maxMonthlyBudgetCents }

func validProductRepositoryIDs(ids []string) bool {
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		decoded, err := hex.DecodeString(id)
		if err != nil || len(decoded) != 16 || id != strings.ToLower(id) {
			return false
		}
		if _, exists := seen[id]; exists {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}

func (item product) configurationSnapshot(actor string, changedAt time.Time) productConfigurationRevision {
	return productConfigurationRevision{Revision: item.configurationRevision(), Name: item.Name, Description: item.Description,
		RepositoryIDs: slices.Clone(item.RepositoryIDs), DefaultWorkflowID: item.DefaultWorkflowID,
		MonthlyBudgetCents: item.MonthlyBudgetCents, ChangedBy: actor,
		ChangedAt: changedAt, AccessRepositories: maps.Clone(item.AccessRepositories)}
}

func (item product) configurationHistoryFor(access requestAccess) ([]productConfigurationRevisionView, bool) {
	history := slices.Clone(item.ConfigurationHistory)
	if len(history) == 0 {
		changedAt := item.UpdatedAt
		if item.configurationRevision() == 1 {
			changedAt = item.CreatedAt
		}
		history = []productConfigurationRevision{item.configurationSnapshot("", changedAt)}
	}
	complete := len(history) == item.configurationRevision() && history[0].Revision == 1
	result := make([]productConfigurationRevisionView, 0, len(history))
	showAllRepositories := !access.enforced || access.admin
	for _, revision := range history {
		visibleIDs := make([]string, 0, len(revision.RepositoryIDs))
		redacted := false
		for _, id := range revision.RepositoryIDs {
			repository, known := revision.AccessRepositories[id]
			if showAllRepositories || known && access.allows(repository) {
				visibleIDs = append(visibleIDs, id)
				continue
			}
			redacted = true
		}
		result = append(result, productConfigurationRevisionView{Revision: revision.Revision, Name: revision.Name,
			Description: revision.Description, RepositoryIDs: visibleIDs, DefaultWorkflowID: revision.DefaultWorkflowID,
			MonthlyBudgetCents: revision.MonthlyBudgetCents,
			ChangedBy:          revision.ChangedBy, ChangedAt: revision.ChangedAt, RepositoriesRedacted: redacted})
	}
	return result, complete
}

func (store *productStore) list(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	store.mu.RLock()
	items := make([]product, 0, len(store.items))
	for _, item := range store.items {
		// ?archived=true lists the caller's archived products instead, so they can be restored.
		if item.visible(access) && (item.ArchivedAt != nil) == (r.URL.Query().Get("archived") == "true") {
			items = append(items, item.public())
		}
	}
	store.mu.RUnlock()
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	writeJSON(w, http.StatusOK, items)
}

func (store *productStore) get(id string) (product, bool) {
	store.mu.RLock()
	item, exists := store.items[id]
	store.mu.RUnlock()
	return item, exists
}

func (store *productStore) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name               string   `json:"name"`
		Description        string   `json:"description"`
		RepositoryIDs      []string `json:"repository_ids"`
		DefaultWorkflowID  string   `json:"default_workflow_id"`
		MonthlyBudgetCents int64    `json:"monthly_budget_cents"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	if input.Name == "" || len(input.Name) > 100 || len(input.Description) > 2000 {
		http.Error(w, "product name or description is invalid", http.StatusBadRequest)
		return
	}
	repositoryIDs, ok := normalizeRepositoryIDs(input.RepositoryIDs)
	if !ok {
		http.Error(w, "repository_ids must contain unique 32-character hexadecimal ids", http.StatusBadRequest)
		return
	}
	input.DefaultWorkflowID = strings.TrimSpace(input.DefaultWorkflowID)
	if input.DefaultWorkflowID != "" && !store.validWorkflow(input.DefaultWorkflowID) {
		http.Error(w, "default_workflow_id must identify a saved workflow", http.StatusBadRequest)
		return
	}
	if !validMonthlyBudget(input.MonthlyBudgetCents) {
		http.Error(w, monthlyBudgetProblem, http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	accessRepositories, permitted := store.accessRepositories(access, repositoryIDs, nil)
	if !permitted {
		http.Error(w, "repository_ids include a project you cannot access", http.StatusForbidden)
		return
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		http.Error(w, "could not create product id", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	item := product{
		ID: hex.EncodeToString(idBytes), Name: input.Name, Description: input.Description,
		ConfigurationRevision: 1, RepositoryIDs: repositoryIDs, DefaultWorkflowID: input.DefaultWorkflowID,
		MonthlyBudgetCents: input.MonthlyBudgetCents,
		CreatedAt:          now, UpdatedAt: now,
		CreatedBy: access.user, AccessRepositories: accessRepositories,
	}
	item.ConfigurationHistory = []productConfigurationRevision{item.configurationSnapshot(access.user, now)}
	item.WorkflowHistory = withBindingChange(nil, workflowBindingChange{By: access.user, At: now,
		To: item.DefaultWorkflowID, Version: store.workflowVersion(item.DefaultWorkflowID)})
	store.mu.Lock()
	if store.nameExists(access, item.Name, "") {
		store.mu.Unlock()
		http.Error(w, "product name already exists", http.StatusConflict)
		return
	}
	if store.reservedForDeletion(item.RepositoryIDs) {
		store.mu.Unlock()
		http.Error(w, checkoutDeletionReservedProblem, http.StatusConflict)
		return
	}
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		delete(store.items, item.ID)
		store.mu.Unlock()
		http.Error(w, "could not persist product", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	writeJSON(w, http.StatusCreated, item.public())
}

func (store *productStore) update(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 16 {
		http.Error(w, "product id must be 32 hexadecimal characters", http.StatusBadRequest)
		return
	}
	var input struct {
		Name               string   `json:"name"`
		Description        string   `json:"description"`
		RepositoryIDs      []string `json:"repository_ids"`
		DefaultWorkflowID  *string  `json:"default_workflow_id"`
		MonthlyBudgetCents *int64   `json:"monthly_budget_cents"`
		ExpectedRevision   *int     `json:"expected_revision,omitempty"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	if input.Name == "" || len(input.Name) > 100 || len(input.Description) > 2000 {
		http.Error(w, "product name or description is invalid", http.StatusBadRequest)
		return
	}
	repositoryIDs, ok := normalizeRepositoryIDs(input.RepositoryIDs)
	if !ok {
		http.Error(w, "repository_ids must contain unique 32-character hexadecimal ids", http.StatusBadRequest)
		return
	}
	if input.DefaultWorkflowID != nil {
		*input.DefaultWorkflowID = strings.TrimSpace(*input.DefaultWorkflowID)
		if *input.DefaultWorkflowID != "" && !store.validWorkflow(*input.DefaultWorkflowID) {
			http.Error(w, "default_workflow_id must identify a saved workflow", http.StatusBadRequest)
			return
		}
	}
	if input.MonthlyBudgetCents != nil && !validMonthlyBudget(*input.MonthlyBudgetCents) {
		http.Error(w, monthlyBudgetProblem, http.StatusBadRequest)
		return
	}
	// Read before store.mu so the workflow store's lock is never taken while holding this one.
	defaultWorkflowVersion := 0
	if input.DefaultWorkflowID != nil {
		defaultWorkflowVersion = store.workflowVersion(*input.DefaultWorkflowID)
	}
	access := accessFor(r)
	store.mu.Lock()
	previous, exists := store.items[id]
	// A product the caller may not see, or that was archived, is reported exactly like one that does not exist.
	if !exists || !previous.visible(access) || previous.ArchivedAt != nil {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if input.ExpectedRevision != nil && *input.ExpectedRevision != previous.configurationRevision() {
		store.mu.Unlock()
		http.Error(w, fmt.Sprintf("product configuration changed since revision %d was read (current revision %d); reload and retry",
			*input.ExpectedRevision, previous.configurationRevision()), http.StatusConflict)
		return
	}
	accessRepositories, permitted := store.accessRepositories(access, repositoryIDs, previous.AccessRepositories)
	if !permitted {
		store.mu.Unlock()
		http.Error(w, "repository_ids include a project you cannot access", http.StatusForbidden)
		return
	}
	if store.nameExists(access, input.Name, id) {
		store.mu.Unlock()
		http.Error(w, "product name already exists", http.StatusConflict)
		return
	}
	if store.reservedForDeletion(repositoryIDs) {
		store.mu.Unlock()
		http.Error(w, checkoutDeletionReservedProblem, http.StatusConflict)
		return
	}
	item := previous
	item.Name, item.Description, item.RepositoryIDs = input.Name, input.Description, repositoryIDs
	if input.DefaultWorkflowID != nil {
		item.DefaultWorkflowID = *input.DefaultWorkflowID
	}
	if input.MonthlyBudgetCents != nil {
		item.MonthlyBudgetCents = *input.MonthlyBudgetCents
	}
	item.AccessRepositories = accessRepositories
	item.ConfigurationRevision = previous.configurationRevision()
	configurationChanged := item.Name != previous.Name || item.Description != previous.Description ||
		item.DefaultWorkflowID != previous.DefaultWorkflowID || item.MonthlyBudgetCents != previous.MonthlyBudgetCents ||
		!slices.Equal(item.RepositoryIDs, previous.RepositoryIDs)
	if configurationChanged {
		item.ConfigurationRevision++
	}
	item.UpdatedAt = time.Now().UTC()
	item.WorkflowHistory = withBindingChange(previous.WorkflowHistory, workflowBindingChange{By: access.user,
		At: item.UpdatedAt, From: previous.DefaultWorkflowID, To: item.DefaultWorkflowID, Version: defaultWorkflowVersion})
	item.ConfigurationHistory = slices.Clone(previous.ConfigurationHistory)
	if configurationChanged {
		if len(item.ConfigurationHistory) == 0 {
			changedAt := previous.UpdatedAt
			if previous.configurationRevision() == 1 {
				changedAt = previous.CreatedAt
			}
			item.ConfigurationHistory = append(item.ConfigurationHistory, previous.configurationSnapshot("", changedAt))
		}
		item.ConfigurationHistory = append(item.ConfigurationHistory, item.configurationSnapshot(access.user, item.UpdatedAt))
	}
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		store.items[id] = previous
		store.mu.Unlock()
		http.Error(w, "could not persist product", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	writeJSON(w, http.StatusOK, item.public())
}

// workflowVersion is the saved version of workflow id, or zero when it is empty or not saved.
func (store *productStore) workflowVersion(id string) int {
	if store.workflows == nil || id == "" {
		return 0
	}
	store.workflows.mu.RLock()
	defer store.workflows.mu.RUnlock()
	return store.workflows.items[id].Version
}

func (store *productStore) validWorkflow(id string) bool {
	if store.workflows == nil {
		return false
	}
	store.workflows.mu.RLock()
	defer store.workflows.mu.RUnlock()
	// Product defaults and work-item bindings select plans, so only engineering workflows qualify.
	definition, exists := store.workflows.items[id]
	return exists && definition.engineering()
}

// nameExists compares only with products the caller can see, so the answer does not reveal the name of
// a product in a project the caller has no access to.
func (store *productStore) nameExists(access requestAccess, name, exceptID string) bool {
	// ponytail: linear scan fits small product catalogs; index normalized names if the catalog grows.
	for id, item := range store.items {
		if id != exceptID && item.visible(access) && item.ArchivedAt == nil && strings.EqualFold(item.Name, name) {
			return true
		}
	}
	return false
}

func normalizeRepositoryIDs(ids []string) ([]string, bool) {
	if ids == nil {
		return nil, false
	}
	seen := make(map[string]struct{}, len(ids))
	for i, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		decoded, err := hex.DecodeString(id)
		if err != nil || len(decoded) != 16 {
			return nil, false
		}
		if _, exists := seen[id]; exists {
			return nil, false
		}
		seen[id] = struct{}{}
		ids[i] = id
	}
	return ids, true
}

// active reports whether a product is in the catalog: new objectives and edits may link to it.
func (item product) active() bool { return item.ArchivedAt == nil }

// archive removes a product from the catalog without deleting its record. It returns false when the product is
// missing, hidden from the caller, or already archived.
func (store *productStore) archive(access requestAccess, id string, now time.Time) (bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[id]
	if !exists || !item.visible(access) || item.ArchivedAt != nil {
		return false, nil
	}
	archived := item
	archived.ArchivedAt, archived.ArchivedBy, archived.UpdatedAt = &now, access.user, now
	store.items[id] = archived
	if err := store.persistLocked(); err != nil {
		store.items[id] = item
		return false, err
	}
	return true, nil
}

// restore returns an archived product to the catalog. It reports conflict when an active product already uses its name.
func (store *productStore) restore(access requestAccess, id string, now time.Time) (restored bool, conflict string, err error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	item, exists := store.items[id]
	if !exists || !item.visible(access) || item.ArchivedAt == nil {
		return false, "", nil
	}
	if store.nameExists(access, item.Name, id) {
		return false, "another product already uses this name; rename it before restoring this one", nil
	}
	if store.reservedForDeletion(item.RepositoryIDs) {
		return false, checkoutDeletionReservedProblem, nil
	}
	active := item
	active.ArchivedAt, active.ArchivedBy, active.UpdatedAt = nil, "", now
	store.items[id] = active
	if err := store.persistLocked(); err != nil {
		store.items[id] = item
		return false, "", err
	}
	return true, "", nil
}

// reservedForDeletion reports whether a checkout deletion holds any of the projects. The deletion side reserves a
// project before it checks the project's links, and products check reservations under their own lock before
// linking, so the two cannot both proceed.
func (store *productStore) reservedForDeletion(projectIDs []string) bool {
	return store.deletionReserved != nil && slices.ContainsFunc(projectIDs, store.deletionReserved)
}

func (store *productStore) restoreHandler(w http.ResponseWriter, r *http.Request) {
	restored, conflict, err := store.restore(accessFor(r), strings.ToLower(r.PathValue("id")), time.Now().UTC())
	switch {
	case err != nil:
		log.Printf("could not restore product: %v", err)
		http.Error(w, "could not persist the product", http.StatusInternalServerError)
	case conflict != "":
		http.Error(w, conflict, http.StatusConflict)
	case !restored:
		http.NotFound(w, r)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
