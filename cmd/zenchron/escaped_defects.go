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

// escapedDefect is one append-only record about a defect found after a delivered candidate merged (#815). A defect
// links the delivery (run and WorkGraph), the exact candidate, the affected requirement, its severity and when it was
// discovered. Later records name it: a withdrawal (Withdraws, Reason) corrects it, a remediation (Remediates) links
// the fixing candidate and pull request with verification evidence. Earlier records are never changed.
type escapedDefect struct {
	ID           string     `json:"id"`
	RunID        string     `json:"run_id"`
	GraphID      string     `json:"graph_id,omitempty"`
	Repository   string     `json:"repository"`
	CommitSHA    string     `json:"commit_sha"`
	Requirement  string     `json:"requirement,omitempty"`
	Severity     string     `json:"severity,omitempty"`
	Title        string     `json:"title,omitempty"`
	Evidence     string     `json:"evidence,omitempty"`
	DiscoveredAt *time.Time `json:"discovered_at,omitempty"`
	Withdraws    string     `json:"withdraws,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	Remediates   string     `json:"remediates,omitempty"`
	FixCommit    string     `json:"fix_commit,omitempty"`
	FixPullReq   string     `json:"fix_pull_request,omitempty"`
	Verification string     `json:"verification,omitempty"`
	By           string     `json:"by"`
	At           time.Time  `json:"at"`
}

// target names the defect a withdrawal or remediation refers to; empty for a defect.
func (defect escapedDefect) target() string {
	return defect.Withdraws + defect.Remediates
}

// problem validates a record's shape: exactly one of defect, withdrawal or remediation, each with its fields.
func (defect escapedDefect) problem() string {
	reportFields := defect.Requirement + defect.Severity + defect.Title + defect.Evidence
	fixFields := defect.FixCommit + defect.FixPullReq + defect.Verification
	switch {
	case !fullGitSHA(defect.CommitSHA):
		return "commit_sha must be the full merged candidate SHA"
	case defect.Withdraws != "" && defect.Remediates != "":
		return "a record withdraws or remediates, not both"
	case defect.Withdraws != "" && (!validHexID(defect.Withdraws) || defect.Reason == "" ||
		len(defect.Reason) > maxDefectReason || reportFields+fixFields != "" || defect.DiscoveredAt != nil):
		return fmt.Sprintf("a withdrawal names a record id and a reason of at most %d bytes, and nothing else", maxDefectReason)
	case defect.Remediates != "" && (!validHexID(defect.Remediates) || !fullGitSHA(defect.FixCommit) ||
		!validDefectEvidence(defect.FixPullReq) || !validDefectEvidence(defect.Verification) ||
		reportFields+defect.Reason != "" || defect.DiscoveredAt != nil):
		return "a remediation names a record id, the fixing fix_commit (full SHA), fix_pull_request and verification " +
			"evidence (each an https URL or an issue or pull request number), and nothing else"
	case defect.target() == "" && (!slices.Contains(defectSeverities, defect.Severity) || defect.Title == "" ||
		len(defect.Title) > maxDefectTitle || defect.Requirement == "" || len(defect.Requirement) > maxDefectTitle ||
		!validDefectEvidence(defect.Evidence) || defect.DiscoveredAt == nil || defect.Reason+fixFields != ""):
		return fmt.Sprintf("a defect needs severity high, medium or low, a title and a requirement of at most %d bytes "+
			"each, discovered_at, and evidence: an https URL or an issue or pull request number", maxDefectTitle)
	}
	return ""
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
		return !validHexID(defect.ID) || !validHexID(defect.RunID) || defect.By == "" || defect.At.IsZero() ||
			defect.problem() != ""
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

// recordEscapedDefect answers POST /api/v1/agent-runs/{id}/escaped-defects with a defect, a withdrawal or a
// remediation (see escapedDefect). The caller needs the access recording evidence on the run needs, the run may be
// live or archived, and its candidate must have been merged and be the named commit.
func (store *agentRunStore) recordEscapedDefect(w http.ResponseWriter, r *http.Request) {
	var input struct {
		escapedDefect
		AsDelegate string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	record := input.escapedDefect
	record.Requirement, record.Title, record.Evidence, record.Reason = strings.TrimSpace(record.Requirement),
		strings.TrimSpace(record.Title), strings.TrimSpace(record.Evidence), strings.TrimSpace(record.Reason)
	if problem := record.problem(); problem != "" {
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
	now := time.Now().UTC()
	switch {
	case item.MergeAudit == nil:
		http.Error(w, "the run's candidate was not merged; escaped defects are recorded against delivered candidates",
			http.StatusConflict)
		return
	case item.CommitSHA != record.CommitSHA:
		http.Error(w, "the record must name the run's merged candidate "+item.CommitSHA, http.StatusConflict)
		return
	case record.DiscoveredAt != nil && (record.DiscoveredAt.Before(item.MergeAudit.At) || record.DiscoveredAt.After(now)):
		http.Error(w, "discovered_at must lie between the merge and now", http.StatusBadRequest)
		return
	}
	if record.ID, err = newHexID(); err != nil {
		http.Error(w, "could not create a defect id", http.StatusInternalServerError)
		return
	}
	record.RunID, record.GraphID, record.Repository, record.By, record.At = id, item.GraphID, item.Repository, by, now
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

// defectConflictLocked refuses a record past the run's bound, and a withdrawal or remediation of anything but a
// standing defect of the same run that was not already withdrawn or remediated.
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
	target := record.target()
	if target == "" {
		return ""
	}
	if !slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool {
		return defect.ID == target && defect.RunID == record.RunID && defect.target() == ""
	}) {
		return "the run has no such escaped defect"
	}
	if slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool { return defect.Withdraws == target }) {
		return "the escaped defect is withdrawn"
	}
	if record.Remediates != "" && slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool {
		return defect.Remediates == target
	}) {
		return "the escaped defect already has a verified remediation"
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
		if defect.target() == "" && !withdrawn[defect.ID] {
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
