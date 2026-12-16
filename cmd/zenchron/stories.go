package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Story entry kinds. Entries are append-only: original client material is never edited or replaced, and a
// correction is a new entry (#621).
var storyEntryKinds = map[string]bool{
	"conversation": true, "note": true, "question": true, "answer": true, "decision": true,
	"assumption": true, "attachment_ref": true, "attachment": true, "change_request": true,
}

// Outcomes of a person's decision on a change request (#630).
const (
	changeApproved = "approved"
	changeRejected = "rejected"
)

const (
	maxStoryTitle   = 200
	maxStoryEntry   = 20000
	maxStoryEntries = 1000
)

type storyEntry struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	// RepliesTo links an answer to the question it answers.
	RepliesTo string    `json:"replies_to,omitempty"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	// Attachment describes an uploaded document; it is set exactly for entries of kind attachment.
	Attachment *storyAttachment `json:"attachment,omitempty"`
	// Affects names the requirements a change_request asks to change; Outcome is a person's decision on one, recorded
	// as a decision entry replying to it (#630).
	Affects []string `json:"affects,omitempty"`
	Outcome string   `json:"outcome,omitempty"`
}

// story is a product-scoped discovery record: client conversations, questions, answers, decisions and references.
type story struct {
	ID        string `json:"id"`
	ProductID string `json:"product_id"`
	Title     string `json:"title"`
	CreatedBy string `json:"created_by"`
	// Revision counts title edits; a title change names the revision it read (#621).
	Revision  int          `json:"revision"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
	Entries   []storyEntry `json:"entries"`
	// Requirements are structured, sourced statements; Discoveries are the AI passes that proposed some (#622).
	Requirements []requirement    `json:"requirements,omitempty"`
	Discoveries  []storyDiscovery `json:"discoveries,omitempty"`
	// Proposals are suggested Objectives and Tasks for confirmed requirements (#623).
	Proposals []objectiveProposal `json:"proposals,omitempty"`
}

type storyStore struct {
	mu       sync.Mutex
	items    map[string]story
	path     string
	products *productStore
	// runs queues and reports discovery runs; nil in stores that never dispatch.
	runs *agentRunStore
	// objectives receives approved proposals and lists the product's existing work for discovery.
	objectives *objectiveStore
}

func openStoryStore(path string, products *productStore) (*storyStore, error) {
	store := &storyStore{items: map[string]story{}, path: path, products: products}
	var state struct {
		Version int              `json:"version"`
		Items   map[string]story `json:"items"`
	}
	exists, err := loadStateFile(path, &state)
	if err != nil {
		return nil, fmt.Errorf("load stories: %w", err)
	}
	if !exists {
		return store, nil
	}
	if state.Version != stateFileVersion || state.Items == nil {
		return nil, fmt.Errorf("load stories: unsupported or invalid state")
	}
	for id, item := range state.Items {
		if item.Revision == 0 {
			// Stories recorded before revisions existed start at revision 1.
			item.Revision = 1
			state.Items[id] = item
		}
		if _, known := products.get(item.ProductID); id != item.ID || !known || validStory(item) != nil {
			return nil, fmt.Errorf("load stories: invalid record %q", id)
		}
	}
	store.items = state.Items
	return store, nil
}

func validStory(item story) error {
	if !validProductID(item.ID) || !validProductID(item.ProductID) || item.CreatedAt.IsZero() || item.Revision < 1 {
		return fmt.Errorf("invalid story identity")
	}
	if title := strings.TrimSpace(item.Title); title == "" || len(title) > maxStoryTitle {
		return fmt.Errorf("title must be between 1 and %d bytes", maxStoryTitle)
	}
	if len(item.Entries) > maxStoryEntries+discoveryDecisionEntryOverflow(item) {
		return fmt.Errorf("a story holds at most %d entries", maxStoryEntries)
	}
	kinds := map[string]string{}
	for _, entry := range item.Entries {
		if err := validStoryEntry(entry, kinds); err != nil {
			return err
		}
		kinds[entry.ID] = entry.Kind
	}
	if len(item.Requirements) > maxStoryRequirements {
		return fmt.Errorf("a story holds at most %d requirements", maxStoryRequirements)
	}
	for _, requirement := range item.Requirements {
		if err := validRequirement(requirement, kinds); err != nil {
			return err
		}
	}
	for _, proposal := range item.Proposals {
		if !validProductID(proposal.ID) || proposal.Revision < 1 || !slices.Contains([]string{proposalProposed,
			proposalApproved, proposalRejected, proposalMerged}, proposal.Status) {
			return fmt.Errorf("invalid proposal")
		}
	}
	for _, pass := range item.Discoveries {
		deciding := pass.Status == decisionWaiting || pass.Status == decisionDecided
		if !validProductID(pass.RunID) || !slices.Contains([]string{"running", "admitted", "failed", decisionWaiting,
			decisionDecided}, pass.Status) || deciding != (pass.Decision != nil) {
			return fmt.Errorf("invalid discovery pass")
		}
	}
	return nil
}

// validStoryEntry checks one entry against the kinds of the entries before it.
func validStoryEntry(entry storyEntry, earlier map[string]string) error {
	if !storyEntryKinds[entry.Kind] {
		return fmt.Errorf("kind must be one of conversation, note, question, answer, decision, assumption, attachment_ref, change_request")
	}
	if (entry.Kind == "attachment") != (entry.Attachment != nil) || entry.Attachment != nil &&
		(entry.Attachment.Size < 1 || entry.Attachment.Size > maxStoryAttachment || len(entry.Attachment.SHA256) != 64 ||
			!slices.Contains(storyAttachmentTypes, entry.Attachment.ContentType)) {
		return fmt.Errorf("attachments are recorded only by uploading them")
	}
	if text := strings.TrimSpace(entry.Text); text == "" || len(entry.Text) > maxStoryEntry {
		return fmt.Errorf("text must be between 1 and %d bytes", maxStoryEntry)
	}
	if _, duplicate := earlier[entry.ID]; duplicate || !validProductID(entry.ID) {
		return fmt.Errorf("invalid entry id")
	}
	if entry.Kind == "answer" && earlier[entry.RepliesTo] != "question" {
		return fmt.Errorf("an answer must reply to a question in this story")
	}
	decidesChange := entry.Kind == "decision" && entry.RepliesTo != ""
	if decidesChange && (earlier[entry.RepliesTo] != "change_request" || (entry.Outcome != changeApproved && entry.Outcome != changeRejected)) {
		return fmt.Errorf("a decision may reply only to a change request, with outcome approved or rejected")
	}
	if entry.Kind != "answer" && !decidesChange && entry.RepliesTo != "" {
		return fmt.Errorf("only an answer, or a decision on a change request, may set replies_to")
	}
	if entry.Outcome != "" && !decidesChange {
		return fmt.Errorf("only a decision replying to a change request carries an outcome")
	}
	if (entry.Kind == "change_request") != (len(entry.Affects) > 0) || len(entry.Affects) > 50 {
		return fmt.Errorf("a change request names 1 to 50 affected requirements, and only a change request names any")
	}
	return nil
}

func (store *storyStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	return writeStateFile(store.path, struct {
		Version int              `json:"version"`
		Items   map[string]story `json:"items"`
	}{stateFileVersion, store.items})
}

func newStoryID() (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	return hex.EncodeToString(id), nil
}

// productFor returns the product a request may reach, or writes 404 for a missing or invisible one.
func (store *storyStore) productFor(w http.ResponseWriter, r *http.Request, productID string, writing bool) bool {
	item, exists := store.products.get(productID)
	if !exists || !item.visible(accessFor(r)) {
		http.NotFound(w, r)
		return false
	}
	if writing && !item.active() {
		http.Error(w, "archived products do not accept new discovery records", http.StatusConflict)
		return false
	}
	return true
}

func (store *storyStore) list(w http.ResponseWriter, r *http.Request) {
	productID := strings.ToLower(r.PathValue("id"))
	query, ok := storySearchQuery(w, r)
	if !ok || !store.productFor(w, r, productID, false) {
		return
	}
	store.mu.Lock()
	items := []story{}
	for _, item := range store.items {
		if item.ProductID == productID && item.matches(query) {
			items = append(items, store.admittedLocked(item))
		}
	}
	store.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	writeJSON(w, http.StatusOK, items)
}

func (store *storyStore) create(w http.ResponseWriter, r *http.Request) {
	productID := strings.ToLower(r.PathValue("id"))
	var input struct {
		Title string `json:"title"`
	}
	if !decodeJSONBody(w, r, &input) || !store.productFor(w, r, productID, true) {
		return
	}
	id, err := newStoryID()
	if err != nil {
		http.Error(w, "could not create story id", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	item := story{ID: id, ProductID: productID, Title: strings.TrimSpace(input.Title), CreatedBy: accessFor(r).user,
		Revision: 1, CreatedAt: now, UpdatedAt: now, Entries: []storyEntry{}}
	if err := validStory(item); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if !store.writableLocked(w, r, productID) {
		return
	}
	store.items[id] = item
	if err := store.persistLocked(); err != nil {
		delete(store.items, id)
		http.Error(w, "could not persist story", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

// writableLocked rechecks, under store.mu, that the caller may still write to the product. Product archiving takes
// store.mu around its commit, so a write either finishes before an archive or sees the archived product; a grant
// removed since the first check is seen here too. The caller holds store.mu.
func (store *storyStore) writableLocked(w http.ResponseWriter, r *http.Request, productID string) bool {
	item, exists := store.products.get(productID)
	if !exists || !item.visible(accessFor(r)) {
		http.NotFound(w, r)
		return false
	}
	if !item.active() {
		http.Error(w, "archived products do not accept new discovery records", http.StatusConflict)
		return false
	}
	return true
}

// visibleStory returns the story by path id, or writes 404 when it is missing or its product is not visible.
func (store *storyStore) visibleStory(w http.ResponseWriter, r *http.Request, writing bool) (story, bool) {
	store.mu.Lock()
	item, exists := store.items[strings.ToLower(r.PathValue("id"))]
	store.mu.Unlock()
	if !exists {
		http.NotFound(w, r)
		return story{}, false
	}
	return item, store.productFor(w, r, item.ProductID, writing)
}

func (store *storyStore) get(w http.ResponseWriter, r *http.Request) {
	if _, ok := store.visibleStory(w, r, false); !ok {
		return
	}
	store.mu.Lock()
	item := store.admittedLocked(store.items[strings.ToLower(r.PathValue("id"))])
	store.mu.Unlock()
	writeJSON(w, http.StatusOK, item)
}

// admittedLocked admits ended discovery runs into the story and persists them. A failed write leaves the
// stored story unchanged, so admission is retried on the next read. The caller holds store.mu.
func (store *storyStore) admittedLocked(item story) story {
	updated := item
	updated.Discoveries = slices.Clone(item.Discoveries)
	updated.Requirements = slices.Clone(item.Requirements)
	updated.Entries = slices.Clone(item.Entries)
	updated.Proposals = slices.Clone(item.Proposals)
	admitted := store.admitDiscoveriesLocked(&updated)
	if recovered := store.recoverApprovalsLocked(&updated); !admitted && !recovered {
		return item
	}
	store.items[item.ID] = updated
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = item
		return item
	}
	return updated
}

func (store *storyStore) appendEntry(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Kind      string   `json:"kind"`
		Text      string   `json:"text"`
		RepliesTo string   `json:"replies_to"`
		Affects   []string `json:"affects"`
		Outcome   string   `json:"outcome"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if _, ok := store.visibleStory(w, r, true); !ok {
		return
	}
	id, err := newStoryID()
	if err != nil {
		http.Error(w, "could not create entry id", http.StatusInternalServerError)
		return
	}
	author := accessFor(r).user
	if author == "" {
		author = "local"
	}
	entry := storyEntry{ID: id, Kind: input.Kind, Text: input.Text, RepliesTo: strings.ToLower(input.RepliesTo),
		Author: author, CreatedAt: time.Now().UTC(), Affects: normalizedIDs(input.Affects), Outcome: input.Outcome}
	// Deciding a change request is a person's act (#630). Workers and agents call other endpoints with worker
	// credentials, which this check refuses; a local process using the operator's own loopback access is the operator.
	if entry.Outcome != "" && !localOrAuthorizedClient(r) {
		http.Error(w, "a change request is decided only by a local or signed-in person", http.StatusForbidden)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	// Reread under the lock so concurrent appends both land in order.
	item := store.items[strings.ToLower(r.PathValue("id"))]
	if !store.writableLocked(w, r, item.ProductID) {
		return
	}
	if len(item.Entries) >= maxStoryEntries {
		http.Error(w, fmt.Sprintf("a story holds at most %d entries", maxStoryEntries), http.StatusConflict)
		return
	}
	earlier := map[string]string{}
	for _, existing := range item.Entries {
		earlier[existing.ID] = existing.Kind
	}
	if err := validStoryEntry(entry, earlier); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if problem, status := changeRequestProblem(item, entry); problem != "" {
		http.Error(w, problem, status)
		return
	}
	previous := item
	item.Entries = append(append([]storyEntry{}, item.Entries...), entry)
	item.UpdatedAt = entry.CreatedAt
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = previous
		http.Error(w, "could not persist story entry", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (store *storyStore) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/products/{id}/stories", store.list)
	mux.HandleFunc("POST /api/v1/products/{id}/stories", store.create)
	mux.HandleFunc("GET /api/v1/stories/{id}", store.get)
	mux.HandleFunc("PATCH /api/v1/stories/{id}", store.rename)
	mux.HandleFunc("POST /api/v1/stories/{id}/entries", store.appendEntry)
	mux.HandleFunc("POST /api/v1/stories/{id}/discovery", store.requestDiscovery)
	mux.HandleFunc("POST /api/v1/stories/{id}/discoveries/{run}/decision", store.resolveDiscoveryDecision)
	mux.HandleFunc("POST /api/v1/stories/{id}/requirements", store.saveRequirement)
	mux.HandleFunc("PATCH /api/v1/stories/{id}/requirements/{requirement}", store.saveRequirement)
	mux.HandleFunc("GET /api/v1/stories/{id}/requirements/{requirement}/impact", store.requirementImpact)
	mux.HandleFunc("POST /api/v1/stories/{id}/proposals", store.saveProposal)
	mux.HandleFunc("PATCH /api/v1/stories/{id}/proposals/{proposal}", store.saveProposal)
	mux.HandleFunc("POST /api/v1/stories/{id}/proposals/{proposal}/approve", store.approveProposal)
	mux.HandleFunc("GET /api/v1/products/{id}/coverage", store.coverage)
	mux.HandleFunc("GET /api/v1/products/{id}/team", store.products.team)
	mux.HandleFunc("GET /api/v1/products/{id}/design-references", store.products.designReferences)
	mux.HandleFunc("POST /api/v1/products/{id}/design-references", store.addDesignReference)
	mux.HandleFunc("POST /api/v1/products/{id}/design-references/{reference}/check", store.products.checkDesignReference)
	mux.HandleFunc("POST /api/v1/stories/{id}/attachments", store.uploadAttachment)
	mux.HandleFunc("GET /api/v1/stories/{id}/attachments/{entry}", store.downloadAttachment)
}

// addDesignReference checks an optional decision association against the product's own stories, then records the
// reference (#558). A product the caller cannot see is refused before the association is examined, and an association
// that is not a decision of this product gets one answer whatever the reason, so nothing about other stories leaks.
func (store *storyStore) addDesignReference(w http.ResponseWriter, r *http.Request) {
	var input designReferenceInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	productID := strings.ToLower(r.PathValue("id"))
	input.DecisionStoryID, input.DecisionEntryID = strings.ToLower(input.DecisionStoryID), strings.ToLower(input.DecisionEntryID)
	if (input.DecisionStoryID == "") != (input.DecisionEntryID == "") {
		http.Error(w, "a decision association needs both decision_story_id and decision_entry_id", http.StatusBadRequest)
		return
	}
	if input.DecisionEntryID != "" {
		if item, exists := store.products.get(productID); !exists || !item.visible(accessFor(r)) {
			http.NotFound(w, r)
			return
		}
		store.mu.Lock()
		item, exists := store.items[input.DecisionStoryID]
		recorded := exists && item.ProductID == productID && slices.ContainsFunc(item.Entries, func(entry storyEntry) bool {
			return entry.ID == input.DecisionEntryID && entry.Kind == "decision"
		})
		store.mu.Unlock()
		if !recorded {
			http.Error(w, "the association must name a decision recorded in one of this product's stories", http.StatusConflict)
			return
		}
	}
	store.products.addDesignReference(w, r, input)
}

// changeRequestProblem checks a change request against the story: it names existing requirements, and a decision
// answers a change request nobody has decided yet.
func changeRequestProblem(item story, entry storyEntry) (string, int) {
	for _, id := range entry.Affects {
		if !slices.ContainsFunc(item.Requirements, func(requirement requirement) bool { return requirement.ID == id }) {
			return "a change request may name only requirements of this story", http.StatusBadRequest
		}
	}
	if entry.Outcome != "" && slices.ContainsFunc(item.Entries, func(other storyEntry) bool {
		return other.Kind == "decision" && other.RepliesTo == entry.RepliesTo && other.Outcome != ""
	}) {
		return "this change request is already decided", http.StatusConflict
	}
	return "", 0
}

// normalizedIDs lower-cases and de-duplicates ids, keeping their order.
func normalizedIDs(ids []string) []string {
	var normalized []string
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if !slices.Contains(normalized, id) {
			normalized = append(normalized, id)
		}
	}
	return normalized
}

// changeRequestsOf returns the story's change requests that name a requirement, with their decision status.
func changeRequestsOf(item story, requirementID string) []coverageChange {
	changes := []coverageChange{}
	for _, entry := range item.Entries {
		if entry.Kind != "change_request" || !slices.Contains(entry.Affects, requirementID) {
			continue
		}
		change := coverageChange{EntryID: entry.ID, Text: truncateUTF8(entry.Text, 500), Status: "open", RequestedAt: entry.CreatedAt}
		for _, decision := range item.Entries {
			if decision.Kind == "decision" && decision.RepliesTo == entry.ID && decision.Outcome != "" {
				change.Status, change.DecidedBy = decision.Outcome, decision.Author
			}
		}
		changes = append(changes, change)
	}
	return changes
}

type coverageChange struct {
	EntryID     string    `json:"entry_id"`
	Text        string    `json:"text"`
	Status      string    `json:"status"`
	DecidedBy   string    `json:"decided_by,omitempty"`
	RequestedAt time.Time `json:"requested_at"`
}
