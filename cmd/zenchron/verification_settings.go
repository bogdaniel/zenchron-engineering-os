package main

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Verification preferences (#873). A preference is a request within the worker's own ceiling: the workstation's
// worker.json decides which environments exist, and a run that needs one its worker lacks fails before verification
// instead of falling back.
const (
	verificationAuto = "auto"
	verificationHost = workerapi.VerificationEnvironmentHostConfined
	verificationVM   = workerapi.VerificationEnvironmentVM
	// verificationInherit is a repository without its own preference.
	verificationInherit = "inherit"

	verificationSettingsFileName = "verification-settings.json"
	maxVerificationHistory       = 50
)

// verificationSettings is the revisioned, audited verification policy: whether isolated VMs may be used at all, the
// default preference, and per-repository (project id) overrides.
type verificationSettings struct {
	Revision          int               `json:"revision"`
	VMEnabled         bool              `json:"vm_enabled"`
	DefaultPreference string            `json:"default_preference"`
	Repositories      map[string]string `json:"repositories,omitempty"`
	// Products are product defaults between the organization default and repository overrides (#873).
	Products map[string]string `json:"products,omitempty"`
	// MutationGuard is off, advisory or required (#1024); empty, as in policies saved before it existed, is off.
	MutationGuard string                       `json:"mutation_guard,omitempty"`
	UpdatedBy     string                       `json:"updated_by,omitempty"`
	UpdatedAt     time.Time                    `json:"updated_at,omitzero"`
	History       []verificationSettingsChange `json:"history,omitempty"`
}

// verificationSettingsChange is one audited revision.
type verificationSettingsChange struct {
	Revision int       `json:"revision"`
	By       string    `json:"by"`
	At       time.Time `json:"at"`
	Summary  string    `json:"summary"`
}

// defaultVerificationSettings keeps today's behaviour until someone saves a policy: VMs allowed where a worker
// configured one, chosen automatically.
func defaultVerificationSettings() verificationSettings {
	return verificationSettings{VMEnabled: true, DefaultPreference: verificationAuto}
}

func validVerificationPreference(preference string, repository bool) bool {
	return preference == verificationAuto || preference == verificationHost || preference == verificationVM ||
		repository && preference == verificationInherit
}

// effective resolves a repository's preference and says why: its own override, else its products' defaults, else
// the organization default. When the repository belongs to several products with different defaults, the most
// isolated one applies, so belonging to a second product never lowers isolation.
func (settings verificationSettings) effective(projectID string, productIDs []string) (string, string) {
	preference, source := settings.Repositories[projectID], "repository"
	if preference == "" || preference == verificationInherit {
		preference, source = "", ""
		for _, productID := range productIDs {
			if candidate := settings.Products[productID]; candidate != "" &&
				verificationIsolation(candidate) > verificationIsolation(preference) {
				preference, source = candidate, "product default"
			}
		}
	}
	if preference == "" {
		preference, source = cmp.Or(settings.DefaultPreference, verificationAuto), "organization default"
	}
	if !settings.VMEnabled && preference == verificationAuto {
		return verificationHost, source + " auto, with isolated VMs disabled"
	}
	return preference, source + " " + preference
}

type verificationSettingsStore struct {
	mu       sync.RWMutex
	path     string
	settings verificationSettings
	// repositoryOf resolves a project id to its repository, so readers see only repositories they may access;
	// productVisible says whether a reader may see a product.
	repositoryOf   func(projectID string) (string, bool)
	productVisible func(access requestAccess, productID string) bool
	// projects lists the checkouts a reader may see, and productsOf maps repositories to products, so a reader sees
	// each repository's effective preference and whether its worker could meet it before any run (#873).
	projects   func(access requestAccess) []projectRecord
	productsOf func() map[string][]string
}

// effectiveVerification is what a new run for a checkout would be verified under now, and the refusal it would get
// before dispatch, if any. Refusal is computed by the same rule the claim applies.
type effectiveVerification struct {
	ProjectID  string `json:"project_id"`
	WorkerName string `json:"worker_name"`
	Preference string `json:"preference"`
	Reason     string `json:"reason"`
	Refusal    string `json:"refusal,omitempty"`
}

// effectiveFor resolves the effective preference of every checkout the reader may see, from the unfiltered policy:
// what applies does not depend on who asks. Reasons name only sources, never product or repository ids.
func (store *verificationSettingsStore) effectiveFor(settings verificationSettings,
	access requestAccess) []effectiveVerification {
	if store.projects == nil || store.productsOf == nil {
		return []effectiveVerification{}
	}
	productsOf, effective := store.productsOf(), []effectiveVerification{}
	for _, project := range store.projects(access) {
		preference, reason := settings.effective(project.ID, productsOf[project.ID])
		run := agentRun{ProjectID: project.ID, VerificationPreference: preference, VerificationPolicyReason: reason}
		effective = append(effective, effectiveVerification{ProjectID: project.ID, WorkerName: project.WorkerName,
			Preference: preference, Reason: reason, Refusal: verificationRefusal(run, project.WorkerName, project)})
	}
	return effective
}

// verificationProjects lists the checkouts a reader may see, in a stable order.
func (registry *workerRegistry) verificationProjects(access requestAccess) []projectRecord {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	projects := []projectRecord{}
	for _, project := range registry.projects {
		if access.allows(project.GitRemote) {
			projects = append(projects, project)
		}
	}
	slices.SortFunc(projects, func(a, b projectRecord) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.WorkerName, b.WorkerName))
	})
	return projects
}

func openVerificationSettingsStore(productsPath string) (*verificationSettingsStore, error) {
	store := &verificationSettingsStore{settings: defaultVerificationSettings()}
	if productsPath == "" {
		return store, nil
	}
	store.path = filepath.Join(filepath.Dir(productsPath), verificationSettingsFileName)
	var saved verificationSettings
	exists, err := loadStateFile(store.path, &saved)
	if err != nil {
		return nil, fmt.Errorf("load verification settings: %w", err)
	}
	if exists {
		problem := saved.problem()
		if saved.Revision < 1 {
			problem = "revision must be at least 1"
		}
		if problem != "" {
			return nil, fmt.Errorf("load verification settings: invalid state: %s", problem)
		}
		store.settings = saved
	}
	return store, nil
}

// verificationIsolation orders preferences by how much isolation they ask for.
func verificationIsolation(preference string) int {
	return map[string]int{verificationAuto: 1, verificationHost: 2, verificationVM: 3}[preference]
}

func (settings verificationSettings) problem() string {
	if !validVerificationPreference(settings.DefaultPreference, false) {
		return "default_preference must be auto, host_confined or isolated_vm"
	}
	if !settings.VMEnabled && settings.DefaultPreference == verificationVM {
		return "the default cannot be isolated_vm while isolated VMs are disabled"
	}
	if settings.MutationGuard != "" && !workerapi.ValidMutationGuardMode(settings.MutationGuard) {
		return "mutation_guard must be off, advisory or required"
	}
	if len(settings.Repositories) > 500 || len(settings.Products) > 500 {
		return "at most 500 repository and 500 product preferences"
	}
	for id, preference := range settings.Products {
		if !validHexID(id) || !validVerificationPreference(preference, false) {
			return "product defaults need a product id and auto, host_confined or isolated_vm"
		}
		if !settings.VMEnabled && preference == verificationVM {
			return "a product cannot default to isolated_vm while isolated VMs are disabled"
		}
	}
	for id, preference := range settings.Repositories {
		if !validHexID(id) || !validVerificationPreference(preference, true) {
			return "repository preferences need a project id and inherit, auto, host_confined or isolated_vm"
		}
		if !settings.VMEnabled && preference == verificationVM {
			return "a repository cannot require isolated_vm while isolated VMs are disabled"
		}
	}
	return ""
}

func (store *verificationSettingsStore) current() verificationSettings {
	store.mu.RLock()
	defer store.mu.RUnlock()
	settings := store.settings
	settings.Repositories = maps.Clone(settings.Repositories)
	settings.Products = maps.Clone(settings.Products)
	settings.History = slices.Clone(settings.History)
	return settings
}

// get answers GET /api/v1/verification-settings with the policy and whether the caller may change it. Under an
// access policy a reader who is not an administrator sees only the repositories they may access; a repository that
// cannot be resolved is withheld.
func (store *verificationSettingsStore) get(w http.ResponseWriter, r *http.Request) {
	settings, access := store.current(), accessFor(r)
	effective := store.effectiveFor(settings, access)
	if access.enforced && !access.admin {
		for id := range settings.Repositories {
			repository, known := "", false
			if store.repositoryOf != nil {
				repository, known = store.repositoryOf(id)
			}
			if !known || !access.allows(repository) {
				delete(settings.Repositories, id)
			}
		}
		for id := range settings.Products {
			if store.productVisible == nil || !store.productVisible(access, id) {
				delete(settings.Products, id)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings, "can_edit": mayChangeVerificationPolicy(r),
		"effective": effective})
}

// mayChangeVerificationPolicy allows the local operator, or a configured administrator under an access policy.
func mayChangeVerificationPolicy(r *http.Request) bool {
	access := accessFor(r)
	if access.enforced {
		return access.policy != nil && access.admin
	}
	return localOrAuthorizedClient(r)
}

// put answers PUT /api/v1/verification-settings: a whole new policy against the expected revision. Changes apply to
// runs that have not started verification; a run keeps the preference it was first claimed with.
func (store *verificationSettingsStore) put(w http.ResponseWriter, r *http.Request) {
	if !mayChangeVerificationPolicy(r) {
		http.Error(w, "only the local operator or a configured administrator may change the verification policy",
			http.StatusForbidden)
		return
	}
	var input struct {
		ExpectedRevision  int               `json:"expected_revision"`
		VMEnabled         bool              `json:"vm_enabled"`
		DefaultPreference string            `json:"default_preference"`
		Repositories      map[string]string `json:"repositories"`
		Products          map[string]string `json:"products"`
		// MutationGuard absent, as from a client older than the field, keeps the saved mode rather than relaxing it.
		MutationGuard *string `json:"mutation_guard"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	next := verificationSettings{VMEnabled: input.VMEnabled, DefaultPreference: input.DefaultPreference,
		Repositories: map[string]string{}, Products: map[string]string{}}
	if input.MutationGuard != nil {
		next.MutationGuard = *input.MutationGuard
	}
	for id, preference := range input.Products {
		if preference != verificationInherit {
			next.Products[id] = preference
		} else if !validHexID(id) {
			next.Products[id] = preference // reported invalid below
		}
	}
	for id, preference := range input.Repositories {
		if preference != verificationInherit {
			next.Repositories[id] = preference
		} else if !validHexID(id) {
			next.Repositories[id] = preference // reported invalid below
		}
	}
	if problem := next.problem(); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if input.ExpectedRevision != store.settings.Revision {
		http.Error(w, fmt.Sprintf("the verification policy changed; reload revision %d", store.settings.Revision),
			http.StatusConflict)
		return
	}
	if input.MutationGuard == nil {
		next.MutationGuard = store.settings.MutationGuard
	}
	by := cmp.Or(accessFor(r).user, localOperator)
	next.Revision, next.UpdatedBy, next.UpdatedAt = store.settings.Revision+1, by, time.Now().UTC()
	summary := fmt.Sprintf("VMs %s; default %s; %d product and %d repository preferences; mutation guard %s",
		map[bool]string{true: "enabled", false: "disabled"}[next.VMEnabled], next.DefaultPreference, len(next.Products),
		len(next.Repositories), cmp.Or(next.MutationGuard, workerapi.MutationGuardOff))
	next.History = append(slices.Clone(store.settings.History),
		verificationSettingsChange{Revision: next.Revision, By: by, At: next.UpdatedAt, Summary: summary})
	if len(next.History) > maxVerificationHistory {
		next.History = next.History[len(next.History)-maxVerificationHistory:]
	}
	if store.path != "" {
		if err := writeStateFile(store.path, next); err != nil {
			http.Error(w, "could not persist the verification policy", http.StatusInternalServerError)
			return
		}
	}
	store.settings = next
	writeJSON(w, http.StatusOK, next)
}

// verificationPolicy is the policy runs are claimed under, or nil in stores wired without products.
func (store *agentRunStore) verificationPolicy() *verificationSettingsStore {
	if store.graphs == nil || store.graphs.objectives == nil || store.graphs.objectives.products == nil {
		return nil
	}
	return store.graphs.objectives.products.verification
}

// freezeVerificationPolicy records the policy a run is verified under, once (#873).
func (store *agentRunStore) freezeVerificationPolicy(item *agentRun, productsOf map[string][]string) {
	policy := store.verificationPolicy()
	if item.VerificationPreference != "" || policy == nil {
		return
	}
	settings := policy.current()
	item.VerificationPreference, item.VerificationPolicyReason = settings.effective(item.ProjectID,
		productsOf[item.ProjectID])
	item.VerificationPolicyRevision = settings.Revision
	item.VerificationMutationGuard = cmp.Or(settings.MutationGuard, workerapi.MutationGuardOff)
}

// productsOfRepositories maps repositories to their products, or nil in stores wired without products.
func (store *agentRunStore) productsOfRepositories() map[string][]string {
	if store.verificationPolicy() == nil {
		return nil
	}
	return store.graphs.objectives.products.productsOfRepositories()
}

// verificationRefusal says why a run cannot be verified on its worker under its frozen preference, or "" (#873).
// A repository the worker reports without verify commands is refused for an explicit environment (#997); otherwise
// only a worker that reports its environments for a repository with verify commands is judged, and an older worker
// that reports nothing still refuses an unmet preference itself, at verification.
func verificationRefusal(run agentRun, workerName string, project projectRecord) string {
	preference := run.VerificationPreference
	if refusal := requirementRefusal(run, workerName, project); refusal != "" {
		return refusal
	}
	// #997: an explicit environment is a demand to verify there. A repository whose worker has no verify commands would
	// verify nothing in any environment, which is a different gap from a missing capability, so it is named as such.
	if (preference == verificationHost || preference == verificationVM) &&
		project.Verification == workerapi.VerificationSetupMissing {
		return fmt.Sprintf("Refused before dispatch: the verification policy requires %s (%s), but worker %s has no "+
			"verify commands for this repository, so nothing would be verified in any environment; add verify commands "+
			"for it in that worker's worker.json or remove the preference.", preference, run.VerificationPolicyReason,
			workerName)
	}
	if preference != verificationHost && preference != verificationVM || project.VerificationEnvironments == nil ||
		project.Verification != workerapi.VerificationSetupConfigured ||
		slices.Contains(project.VerificationEnvironments, preference) {
		return ""
	}
	offered := "none"
	if len(project.VerificationEnvironments) > 0 {
		offered = strings.Join(project.VerificationEnvironments, ", ")
	}
	return fmt.Sprintf("Refused before dispatch: the verification policy requires %s (%s), but worker %s can verify "+
		"this repository only in: %s.", preference, run.VerificationPolicyReason, workerName, offered)
}

// requirementRefusal refuses a policy the repository's declared verify groups cannot be verified under (#873): a
// loopback listener or a guest toolchain needs the isolated VM, so host-confined, or Auto on a worker with no VM for
// the repository, would fail only after the producer ran.
func requirementRefusal(run agentRun, workerName string, project projectRecord) string {
	if len(project.VerificationRequirements) == 0 || project.Verification != workerapi.VerificationSetupConfigured {
		return ""
	}
	switch run.VerificationPreference {
	case verificationHost:
	case verificationVM:
		return ""
	default:
		if project.VerificationEnvironments == nil || slices.Contains(project.VerificationEnvironments, verificationVM) {
			return ""
		}
	}
	return fmt.Sprintf("Refused before dispatch: worker %s declares that this repository's verification needs %s, "+
		"which only an isolated VM provides, but the verification policy (%s) cannot use one there.", workerName,
		strings.Join(project.VerificationRequirements, " and "), run.VerificationPolicyReason)
}

// workerProjects returns the checkouts a worker registered, by project id.
func (registry *workerRegistry) workerProjects(workerID string) map[string]projectRecord {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	projects := map[string]projectRecord{}
	for _, project := range registry.projects {
		if project.WorkerID == workerID {
			projects[project.ID] = project
		}
	}
	return projects
}

// productsOfRepositories maps each project id to the active products that include it.
func (store *productStore) productsOfRepositories() map[string][]string {
	store.mu.RLock()
	defer store.mu.RUnlock()
	products := map[string][]string{}
	for _, item := range store.items {
		if item.ArchivedAt != nil {
			continue
		}
		for _, repository := range item.RepositoryIDs {
			products[repository] = append(products[repository], item.ID)
		}
	}
	return products
}
