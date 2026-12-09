package main

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Escaped-defect limits: a record stays short, and a run holds a bounded number of records.
const (
	maxDefectTitle       = 200
	maxDefectReason      = 500
	maxDefectEvidence    = 2048
	maxEscapedDefectsRun = 50
)

var defectSeverities = []string{"high", "medium", "low"}

// defectIssueReference is an issue or pull request number, optionally written with its leading #.
var defectIssueReference = regexp.MustCompile(`^#?[1-9][0-9]{0,9}$`)

// escapedDefect is a defect found after a delivered candidate merged (#815), recorded against the run whose candidate
// was merged, with who recorded it and when. Records are append-only: a withdrawal names an earlier record and says
// why, and the earlier record is kept unchanged.
type escapedDefect struct {
	ID         string    `json:"id"`
	RunID      string    `json:"run_id"`
	Repository string    `json:"repository"`
	CommitSHA  string    `json:"commit_sha"`
	Severity   string    `json:"severity,omitempty"`
	Title      string    `json:"title,omitempty"`
	Evidence   string    `json:"evidence,omitempty"`
	Withdraws  string    `json:"withdraws,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	By         string    `json:"by"`
	At         time.Time `json:"at"`
}

type escapedDefectState struct {
	Version int             `json:"version"`
	Defects []escapedDefect `json:"defects"`
}

func (store *agentRunStore) escapedDefectsPath() string {
	return store.path + ".defects.json"
}

// openEscapedDefectsLocked loads the records; an invalid file stops startup rather than silently dropping a defect.
func (store *agentRunStore) openEscapedDefectsLocked() error {
	var state escapedDefectState
	exists, err := loadStateFileWithLimit(store.escapedDefectsPath(), &state, maxAgentRunStateFileSize)
	if err != nil {
		return fmt.Errorf("load escaped defects: %w", err)
	}
	if !exists {
		return nil
	}
	if state.Version != stateFileVersion || slices.ContainsFunc(state.Defects, func(defect escapedDefect) bool {
		return !validHexID(defect.ID) || !validHexID(defect.RunID) || !fullGitSHA(defect.CommitSHA) || defect.By == "" ||
			defect.At.IsZero() || (defect.Withdraws == "") == (defect.Reason != "")
	}) {
		return fmt.Errorf("load escaped defects: unsupported or invalid state")
	}
	store.escapedDefects = state.Defects
	return nil
}

// validDefectEvidence accepts an https URL or an issue or pull request number.
func validDefectEvidence(reference string) bool {
	if defectIssueReference.MatchString(reference) {
		return true
	}
	parsed, err := url.Parse(reference)
	return err == nil && len(reference) <= maxDefectEvidence && parsed.Scheme == "https" && parsed.Host != ""
}

// recordEscapedDefect answers POST /api/v1/agent-runs/{id}/escaped-defects. A defect is recorded with severity,
// title and evidence; a withdrawal names a record by "withdraws" with a reason. The caller needs the access recording
// evidence on the run needs, the run may be live or archived, and its candidate must have been merged and be the
// named commit.
func (store *agentRunStore) recordEscapedDefect(w http.ResponseWriter, r *http.Request) {
	var input struct {
		CommitSHA  string `json:"commit_sha"`
		Severity   string `json:"severity"`
		Title      string `json:"title"`
		Evidence   string `json:"evidence"`
		AsDelegate string `json:"as_delegate"`
		Withdraws  string `json:"withdraws"`
		Reason     string `json:"reason"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Title, input.Evidence, input.Reason = strings.TrimSpace(input.Title), strings.TrimSpace(input.Evidence),
		strings.TrimSpace(input.Reason)
	if problem := defectInputProblem(input.CommitSHA, input.Severity, input.Title, input.Evidence, input.Withdraws,
		input.Reason); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	item, exists := store.items[id]
	var err error
	if !exists {
		item, exists, err = store.archivedLocked(id)
	}
	store.mu.Unlock()
	if err != nil {
		http.Error(w, "could not read the agent run", http.StatusInternalServerError)
		return
	}
	if !exists || !access.allows(item.Repository) {
		http.NotFound(w, r)
		return
	}
	by, problem := store.recorderFor(access, input.AsDelegate, item.ProjectID)
	if problem != "" {
		http.Error(w, problem, http.StatusForbidden)
		return
	}
	switch {
	case item.MergeAudit == nil:
		http.Error(w, "the run's candidate was not merged; escaped defects are recorded against delivered candidates",
			http.StatusConflict)
		return
	case item.CommitSHA != input.CommitSHA:
		http.Error(w, "the defect must name the run's merged candidate "+item.CommitSHA, http.StatusConflict)
		return
	}
	recordID, err := newHexID()
	if err != nil {
		http.Error(w, "could not create a defect id", http.StatusInternalServerError)
		return
	}
	record := escapedDefect{ID: recordID, RunID: id, Repository: item.Repository, CommitSHA: input.CommitSHA,
		Severity: input.Severity, Title: input.Title, Evidence: input.Evidence, Withdraws: input.Withdraws,
		Reason: input.Reason, By: by, At: time.Now().UTC()}
	store.mu.Lock()
	defer store.mu.Unlock()
	if problem := store.defectConflictLocked(record); problem != "" {
		http.Error(w, problem, http.StatusConflict)
		return
	}
	store.escapedDefects = append(store.escapedDefects, record)
	if store.path != "" {
		if err := writeStateFileWithLimit(store.escapedDefectsPath(), escapedDefectState{Version: stateFileVersion,
			Defects: store.escapedDefects}, maxAgentRunStateFileSize); err != nil {
			store.escapedDefects = store.escapedDefects[:len(store.escapedDefects)-1]
			http.Error(w, "could not persist the escaped defect", http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, http.StatusCreated, record)
}

// defectInputProblem validates a request: a defect carries severity, title and evidence and no reason; a withdrawal
// carries a reason and nothing else.
func defectInputProblem(commitSHA, severity, title, evidence, withdraws, reason string) string {
	switch {
	case !fullGitSHA(commitSHA):
		return "commit_sha must be the full merged candidate SHA"
	case withdraws != "" && (!validHexID(withdraws) || reason == "" || len(reason) > maxDefectReason ||
		severity+title+evidence != ""):
		return fmt.Sprintf("a withdrawal names a record id and a reason of at most %d bytes, and nothing else", maxDefectReason)
	case withdraws == "" && (!slices.Contains(defectSeverities, severity) || title == "" || len(title) > maxDefectTitle ||
		!validDefectEvidence(evidence) || reason != ""):
		return fmt.Sprintf("a defect needs severity high, medium or low, a title of at most %d bytes and evidence: an "+
			"https URL or an issue or pull request number", maxDefectTitle)
	}
	return ""
}

// defectConflictLocked refuses a record past the run's bound, and a withdrawal of anything but a standing defect of
// the same run.
func (store *agentRunStore) defectConflictLocked(record escapedDefect) string {
	held := 0
	for _, defect := range store.escapedDefects {
		if defect.RunID == record.RunID {
			held++
		}
	}
	if held >= maxEscapedDefectsRun {
		return "this run holds the maximum number of escaped defect records"
	}
	if record.Withdraws == "" {
		return ""
	}
	if !slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool {
		return defect.ID == record.Withdraws && defect.RunID == record.RunID && defect.Withdraws == ""
	}) {
		return "the run has no such escaped defect"
	}
	if slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool { return defect.Withdraws == record.Withdraws }) {
		return "the escaped defect is already withdrawn"
	}
	return ""
}

// standingDefectsLocked counts each run's escaped defects that were not withdrawn.
func (store *agentRunStore) standingDefectsLocked() map[string]int {
	withdrawn := map[string]bool{}
	for _, defect := range store.escapedDefects {
		withdrawn[defect.Withdraws] = true
	}
	counts := map[string]int{}
	for _, defect := range store.escapedDefects {
		if defect.Withdraws == "" && !withdrawn[defect.ID] {
			counts[defect.RunID]++
		}
	}
	return counts
}

// evaluatedRun is a settled run's outcome with what attribution of escaped defects needs.
type evaluatedRun struct {
	id, graphID string
	outcome     runOutcome
}

// attributeEscapedDefects credits each delivered candidate, with its standing defects, to the run that delivered it
// and, in a WorkGraph, to its produce units and the reviewers that accepted, as their recorded unit evidence says.
// Pure, so the API and tests share it.
func attributeEscapedDefects(runs []evaluatedRun, defects map[string]int) []runOutcome {
	byGraph := map[string][]int{}
	for index, run := range runs {
		if run.graphID != "" {
			byGraph[run.graphID] = append(byGraph[run.graphID], index)
		}
	}
	credit := func(index, count int) {
		runs[index].outcome.deliveredCandidates++
		runs[index].outcome.escapedDefects += count
	}
	for index, run := range runs {
		if !run.outcome.Delivered {
			continue
		}
		count := defects[run.id]
		credit(index, count)
		for _, member := range byGraph[run.graphID] {
			if review := runs[member].outcome.Review; member != index && review != nil &&
				(review.Kind == unitProduce || review.Kind == unitReview && review.Verdict == "accept") {
				credit(member, count)
			}
		}
	}
	outcomes := make([]runOutcome, len(runs))
	for index, run := range runs {
		outcomes[index] = run.outcome
	}
	return outcomes
}
