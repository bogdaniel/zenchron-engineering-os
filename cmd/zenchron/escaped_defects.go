package main

import (
	"cmp"
	"errors"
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

// escapedDefect is one append-only record about a delivered candidate after it merged (#815). Every record names
// the delivering run, its WorkGraph and the merged candidate, who recorded it and when. Four kinds:
//   - a defect: the resolved objective (and requirement) it breaks, severity, title, evidence and discovery time;
//   - an attestation (ObservedUntil): a person or delegate found no defect up to that time, with evidence;
//   - a withdrawal (Withdraws, Reason) of a defect or attestation;
//   - a remediation (Remediates) of a defect: the fixing candidate, which must itself have been merged (FixRunID),
//     its pull request and verification evidence.
//
// Earlier records are never changed.
type escapedDefect struct {
	ID            string     `json:"id"`
	RunID         string     `json:"run_id"`
	GraphID       string     `json:"graph_id,omitempty"`
	Repository    string     `json:"repository"`
	CommitSHA     string     `json:"commit_sha"`
	Requirement   string     `json:"requirement,omitempty"`
	ObjectiveID   string     `json:"objective_id,omitempty"`
	RequirementID string     `json:"requirement_id,omitempty"`
	Severity      string     `json:"severity,omitempty"`
	Title         string     `json:"title,omitempty"`
	Evidence      string     `json:"evidence,omitempty"`
	DiscoveredAt  *time.Time `json:"discovered_at,omitempty"`
	ObservedUntil *time.Time `json:"observed_until,omitempty"`
	Withdraws     string     `json:"withdraws,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	Remediates    string     `json:"remediates,omitempty"`
	FixCommit     string     `json:"fix_commit,omitempty"`
	FixRunID      string     `json:"fix_run_id,omitempty"`
	FixPullReq    string     `json:"fix_pull_request,omitempty"`
	Verification  string     `json:"verification,omitempty"`
	By            string     `json:"by"`
	At            time.Time  `json:"at"`
	// fixMergedAt is when the fixing run merged; checked against the defect's discovery, never stored.
	fixMergedAt time.Time
}

// target names the record a withdrawal or remediation refers to; empty for a defect or an attestation.
func (defect escapedDefect) target() string {
	return defect.Withdraws + defect.Remediates
}

func (defect escapedDefect) isDefect() bool {
	return defect.target() == "" && defect.ObservedUntil == nil
}

// problem validates a record's shape as a request: exactly one kind, each with its fields. Server-filled fields
// (resolved objective and requirement, fix run) are checked by the handler and, when loaded, by storedProblem.
func (defect escapedDefect) problem() string {
	reportFields := defect.Requirement + defect.Severity + defect.Title
	fixFields := defect.FixCommit + defect.FixPullReq + defect.Verification
	switch {
	case !fullGitSHA(defect.CommitSHA):
		return "commit_sha must be the full merged candidate SHA"
	case defect.Withdraws != "" && defect.Remediates != "":
		return "a record withdraws or remediates, not both"
	case defect.Withdraws != "" && (!validHexID(defect.Withdraws) || defect.Reason == "" ||
		len(defect.Reason) > maxDefectReason || reportFields+defect.Evidence+fixFields != "" ||
		defect.DiscoveredAt != nil || defect.ObservedUntil != nil):
		return fmt.Sprintf("a withdrawal names a record id and a reason of at most %d bytes, and nothing else", maxDefectReason)
	case defect.Remediates != "" && (!validHexID(defect.Remediates) || !fullGitSHA(defect.FixCommit) ||
		!validDefectEvidence(defect.FixPullReq) || !validDefectEvidence(defect.Verification) ||
		reportFields+defect.Evidence+defect.Reason != "" || defect.DiscoveredAt != nil || defect.ObservedUntil != nil):
		return "a remediation names a record id, the fixing fix_commit (full SHA), fix_pull_request and verification " +
			"evidence (each an https URL or an issue or pull request number), and nothing else"
	case defect.target() == "" && defect.ObservedUntil != nil && (!validDefectEvidence(defect.Evidence) ||
		reportFields+defect.Reason+fixFields != "" || defect.DiscoveredAt != nil):
		return "an attestation of no defects needs observed_until and evidence (an https URL or an issue or pull " +
			"request number), and nothing else"
	case defect.isDefect() && (!slices.Contains(defectSeverities, defect.Severity) || defect.Title == "" ||
		len(defect.Title) > maxDefectTitle || defect.Requirement == "" || len(defect.Requirement) > maxDefectTitle ||
		!validDefectEvidence(defect.Evidence) || defect.DiscoveredAt == nil || defect.Reason+fixFields != ""):
		return fmt.Sprintf("a defect needs severity high, medium or low, a title and a requirement of at most %d bytes "+
			"each, discovered_at, and evidence: an https URL or an issue or pull request number", maxDefectTitle)
	}
	return ""
}

// storedProblem adds to problem what the handler fills in, so a loaded record is as complete as a recorded one.
func (defect escapedDefect) storedProblem() string {
	switch {
	case !validHexID(defect.ID) || !validHexID(defect.RunID) || defect.By == "" || defect.At.IsZero():
		return "identity"
	case defect.isDefect() && !validHexID(defect.ObjectiveID):
		return "objective"
	case defect.Remediates != "" && !validHexID(defect.FixRunID):
		return "fix run"
	}
	return defect.problem()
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
		return defect.storedProblem() != ""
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

// runForDefectLocked returns a live or archived run.
func (store *agentRunStore) runForDefectLocked(id string) (agentRun, bool, error) {
	if item, exists := store.items[id]; exists {
		return item, true, nil
	}
	return store.archivedLocked(id)
}

// recordEscapedDefect answers POST /api/v1/agent-runs/{id}/escaped-defects with one record (see escapedDefect). The
// caller needs the access recording evidence on the run needs; the run, live or archived, must have been merged and
// commit_sha must be the candidate its merge audit names.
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
	record.ObjectiveID, record.RequirementID, record.FixRunID = "", "", ""
	if problem := record.problem(); problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	store.mu.Lock()
	item, exists, err := store.runForDefectLocked(id)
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
	if status, problem := store.defectRunProblem(access, item, &record, now); problem != "" {
		http.Error(w, problem, status)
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
	if status, problem := store.correctionProblemLocked(access, record); problem != "" {
		http.Error(w, problem, status)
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

// defectRunProblem checks the record against its run and resolves what the server fills in: the defect's objective
// and requirement, and the remediation's fixing run. It takes the graph and run locks itself, so callers hold none.
func (store *agentRunStore) defectRunProblem(access requestAccess, item agentRun, record *escapedDefect, now time.Time) (int, string) {
	switch {
	case item.MergeAudit == nil:
		return http.StatusConflict, "the run's candidate was not merged; escaped defects are recorded against delivered candidates"
	case item.MergeAudit.CandidateSHA != record.CommitSHA:
		return http.StatusConflict, "the record must name the run's merged candidate " + item.MergeAudit.CandidateSHA
	case record.DiscoveredAt != nil && (record.DiscoveredAt.Before(item.MergeAudit.At) || record.DiscoveredAt.After(now)):
		return http.StatusBadRequest, "discovered_at must lie between the merge and now"
	case record.ObservedUntil != nil && (record.ObservedUntil.Before(item.MergeAudit.At) || record.ObservedUntil.After(now)):
		return http.StatusBadRequest, "observed_until must lie between the merge and now"
	}
	if record.isDefect() {
		objectiveID, requirementID, resolved := store.defectRequirement(access, item, record.Requirement)
		if !resolved {
			return http.StatusBadRequest, "requirement must be the objective of the run's approved plan, or one of the " +
				"requirements that plan was frozen at, visible to you"
		}
		record.ObjectiveID, record.RequirementID = objectiveID, requirementID
	}
	if record.Remediates == "" {
		return 0, ""
	}
	if record.FixCommit == item.MergeAudit.CandidateSHA {
		return http.StatusConflict, "fix_commit is the defective candidate itself, not a fix"
	}
	fixRun, mergedAt, found, err := store.mergedRunOf(item.Repository, record.FixCommit)
	switch {
	case err != nil:
		return http.StatusInternalServerError, "could not read the fixing run"
	case !found:
		return http.StatusConflict, "fix_commit must be the merged candidate of a delivered run in this repository"
	}
	record.FixRunID, record.fixMergedAt = fixRun, mergedAt
	return 0, ""
}

// defectRequirement resolves a reference against the run's approved plan: its objective, or a requirement the plan
// was frozen at. The objective must be visible to access, as objective endpoints require.
func (store *agentRunStore) defectRequirement(access requestAccess, item agentRun, reference string) (string, string, bool) {
	if store.graphs == nil || item.GraphID == "" {
		return "", "", false
	}
	plan, _, exists := store.graphs.planOf(item)
	if !exists {
		return "", "", false
	}
	objective, found := store.graphs.objectives.get(plan.ObjectiveID)
	if !found || !store.graphs.objectives.visible(access, objective) {
		return "", "", false
	}
	if reference == plan.ObjectiveID {
		return plan.ObjectiveID, "", true
	}
	for _, ref := range plan.RequirementRefs {
		if ref.RequirementID == reference {
			return plan.ObjectiveID, ref.RequirementID, true
		}
	}
	return "", "", false
}

// mergedRunOf finds a live or archived run of repository whose merged candidate is commit, with its merge time.
// ponytail: scans live runs and the archive index; index merged candidates if runs reach the hundreds of thousands.
func (store *agentRunStore) mergedRunOf(repository, commit string) (string, time.Time, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for id, item := range store.items {
		if item.MergeAudit != nil && item.MergeAudit.CandidateSHA == commit && sameRepository(item.Repository, repository) {
			return id, item.MergeAudit.At, true, nil
		}
	}
	for id, entry := range store.archived {
		if outcome := entry.Outcome; outcome == nil || outcome.MergedCandidate != commit ||
			!sameRepository(outcome.Repository, repository) {
			continue
		}
		archived, _, err := store.archivedLocked(id)
		if err != nil || archived.MergeAudit == nil {
			return "", time.Time{}, false, fmt.Errorf("archived fixing run %s: %w", id, cmp.Or(err, errors.New("no merge audit")))
		}
		return id, archived.MergeAudit.At, true, nil
	}
	return "", time.Time{}, false, nil
}

// defectConflictLocked refuses a record past the run's bound; a withdrawal of anything but a standing defect or
// attestation of the same run; a remediation of anything but a standing, unremediated defect; and an attestation
// while a defect stands against the run.
func (store *agentRunStore) defectConflictLocked(record escapedDefect) string {
	held, withdrawn := 0, map[string]bool{}
	for _, defect := range store.escapedDefects {
		withdrawn[defect.Withdraws] = true
		if defect.RunID == record.RunID {
			held++
		}
	}
	standing := func(defect escapedDefect) bool {
		return defect.RunID == record.RunID && defect.target() == "" && !withdrawn[defect.ID]
	}
	switch {
	case held >= maxEscapedDefectsRun:
		return "this run holds the maximum number of escaped defect records"
	case record.ObservedUntil != nil && slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool {
		return standing(defect) && defect.isDefect()
	}):
		return "a defect stands against this candidate; it cannot be attested free of defects"
	case record.Withdraws != "" && !slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool {
		return defect.ID == record.Withdraws && standing(defect)
	}):
		return "the run has no such standing record to withdraw"
	case record.Remediates != "" && !slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool {
		return defect.ID == record.Remediates && standing(defect) && defect.isDefect()
	}):
		return "the run has no such standing escaped defect"
	case record.Remediates != "" && slices.ContainsFunc(store.escapedDefects, func(defect escapedDefect) bool {
		return defect.Remediates == record.Remediates
	}):
		return "the escaped defect already has a verified remediation"
	}
	return ""
}

// correctionProblemLocked checks a withdrawal's or remediation's target, which defectConflictLocked found standing:
// only its recorder (the same person or delegate) or an administrator may withdraw it, and a fix must have merged
// after the defect was discovered.
func (store *agentRunStore) correctionProblemLocked(access requestAccess, record escapedDefect) (int, string) {
	index := slices.IndexFunc(store.escapedDefects, func(defect escapedDefect) bool { return defect.ID == record.target() })
	if index < 0 {
		return 0, ""
	}
	target := store.escapedDefects[index]
	switch {
	case record.Withdraws != "" && target.By != record.By && !access.owns(target.By):
		return http.StatusForbidden, "only " + target.By + " or an administrator may withdraw this record"
	case record.Remediates != "" && !record.fixMergedAt.After(*target.DiscoveredAt):
		return http.StatusConflict, "the fixing candidate merged before the defect was discovered, so it cannot verify the fix"
	}
	return 0, ""
}
