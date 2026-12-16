package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// addOperatorFinding answers POST /api/v1/work-graphs/{id}/findings (#712). A person, or a delegate under the product's
// delivery delegation, returns the current integrated candidate with a finding, for example a failed browser or
// requirement check. The finding is addressed to the producing units, which therefore get a remediation pass through
// the ordinary finding path; until they hand off again the old candidate is neither settled nor publishable, and the
// corrected work is reviewed, integrated and verified afresh. Nothing is cancelled: the rejected candidate stays named
// in the finding, and its runs and reviews stay in the graph's history.
func (store *workGraphStore) addOperatorFinding(w http.ResponseWriter, r *http.Request) {
	var input struct {
		CandidateSHA string `json:"candidate_sha"`
		Title        string `json:"title"`
		Body         string `json:"body"`
		AsDelegate   string `json:"as_delegate"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Title, input.Body = strings.TrimSpace(input.Title), strings.TrimSpace(input.Body)
	if !fullGitSHA(input.CandidateSHA) || input.Title == "" || len(input.Title) > 200 || input.Body == "" || len(input.Body) > 4000 {
		http.Error(w, "a finding needs the full candidate SHA, a title of at most 200 bytes and a body of at most 4000", http.StatusBadRequest)
		return
	}
	by, ok := store.actor(w, r, input.AsDelegate)
	if !ok {
		return
	}
	store.change(w, r, func(graph *workGraph) (int, string) {
		integrate := graph.integrateUnit()
		switch {
		case graph.Status != graphActive && !store.heldByFindingsLocked(graph):
			return http.StatusConflict, "only an active work graph's candidate, or one held by open finding obligations, " +
				"can be returned for remediation"
		case integrate == nil || integrate.Candidate != input.CandidateSHA:
			return http.StatusConflict, "the finding must name the current integrated candidate"
		}
		var producers []string
		for _, producer := range graph.producers() {
			producers = append(producers, producer.Key)
		}
		graph.add(graphMessage{Type: messageFinding, From: "operator", To: producers, By: by, Commit: input.CandidateSHA,
			Title: input.Title, Body: input.Body, Severity: "high"})
		return 0, ""
	})
}

// heldByFindingsLocked reports whether graph is blocked because its integrated candidate has open finding obligations
// (#1025). A person who observes one still unresolved there returns the candidate as on an active graph, which keeps
// the remediation loop and its attempt bounds reachable. It takes the run lock, so the caller holds the graph lock.
func (store *workGraphStore) heldByFindingsLocked(graph *workGraph) bool {
	integrate := graph.integrateUnit()
	if graph.Status != graphBlocked || integrate == nil || store.runs == nil {
		return false
	}
	runs := store.runs.unitRuns(graph.ID)
	run, exists := graph.current(integrate, runs)
	if !exists {
		return false
	}
	problem := graph.findingObligationProblem(run, integrate.Candidate)
	projected := *integrate
	_, reason := graph.unitState(&projected, runs, false)
	return problem != "" && reason == problem
}

// obligationsOpenAtLastCandidateLocked reports whether a finding obligation of graph is open on its last integrated
// candidate (#1025); without an integration run every obligation is. It takes the run lock under the graph lock.
func (store *workGraphStore) obligationsOpenAtLastCandidateLocked(graph *workGraph) bool {
	var evidence []runEvidence
	candidate := ""
	if integrate := graph.integrateUnit(); integrate != nil && store.runs != nil {
		if run, exists := graph.current(integrate, store.runs.unitRuns(graph.ID)); exists {
			evidence, candidate = run.Evidence, integrate.Candidate
		}
	}
	return len(graph.openObligations(evidence, candidate)) > 0
}

// integrateUnit returns the graph's integrate unit, if any.
func (graph *workGraph) integrateUnit() *workUnit {
	for index := range graph.Units {
		if graph.Units[index].Kind == unitIntegrate {
			return &graph.Units[index]
		}
	}
	return nil
}

// actor names who performs a consequential change of the graph at r's {id} (#747): the signed-in or local person, or
// "delegate:<name>" when the caller acts under the product's delivery delegation. A delegate is named by asDelegate or
// the as_delegate query parameter and must hold an active grant for the graph's repository; otherwise the request is
// refused with 403 and false is returned. An agent must declare itself here: with no declaration the change is recorded
// as the session's person.
func (store *workGraphStore) actor(w http.ResponseWriter, r *http.Request, asDelegate string) (string, bool) {
	access := accessFor(r)
	delegate := strings.TrimSpace(cmp.Or(asDelegate, r.URL.Query().Get("as_delegate")))
	if delegate == "" {
		return cmp.Or(access.user, localOperator), true
	}
	store.mu.Lock()
	projectID := ""
	if graph := store.findGraphLocked(strings.ToLower(r.PathValue("id"))); graph != nil {
		projectID = graph.ProjectID
	}
	store.mu.Unlock()
	grant, granted := store.objectives.products.deliveryGrant(access, delegate, projectID, false)
	if !granted {
		http.Error(w, "no active delivery delegation lets "+delegate+" act on this work graph", http.StatusForbidden)
		return "", false
	}
	return "delegate:" + grant.Delegate, true
}

// isObligation reports whether a finding binds every later candidate until evidence resolves it (#1025): one a review
// unit, a person (#712) or a GitHub reviewer (#272) raised, or one carried with its lineage from a recovered graph. A
// withdrawn GitHub comment stays one: closing a comment is not evidence. Zenchron's own verification and merge-conflict
// findings are not, because the gates that raised them run again on every candidate.
func (graph *workGraph) isObligation(message graphMessage) bool {
	if message.Type != messageFinding {
		return false
	}
	if message.Lineage != "" || message.From == "operator" || strings.HasPrefix(message.From, "github:") {
		return true
	}
	unit := graph.unit(message.From)
	return unit != nil && unit.Kind == unitReview
}

// openObligations returns the lineages of the graph's finding obligations that evidence does not resolve on candidate.
// Only effective passed finding evidence on that exact candidate citing the lineage resolves it, and only while no
// effective failed finding evidence there cites it too; no verdict, handoff or missing repeat of the finding does.
func (graph *workGraph) openObligations(evidence []runEvidence, candidate string) []string {
	effective := effectiveEvidence(evidence)
	cited := func(lineage, result string) bool {
		return slices.ContainsFunc(effective, func(record runEvidence) bool {
			return record.Kind == evidenceFinding && record.CommitSHA == candidate && record.Result == result &&
				slices.Contains(record.Findings, lineage)
		})
	}
	var open []string
	for _, message := range graph.Messages {
		lineage := message.lineage()
		// A carried finding repeats its lineage on every graph message: it is one obligation, and one slot of the bound.
		if graph.isObligation(message) && !slices.Contains(open, lineage) && (!cited(lineage, "passed") || cited(lineage, "failed")) {
			open = append(open, lineage)
		}
	}
	return open
}

// maxNamedObligations bounds how many open lineages a refusal names, so a unit's stored reason stays small.
const maxNamedObligations = 10

// findingObligationProblem names the finding obligations that keep run's candidate from publication and merge, or
// returns "". It is the one text for the integrate unit's reason and the delegated merge refusal.
func (graph *workGraph) findingObligationProblem(run agentRun, candidate string) string {
	open := graph.openObligations(run.Evidence, candidate)
	if len(open) == 0 {
		return ""
	}
	named := strings.Join(open[:min(len(open), maxNamedObligations)], ", ")
	if len(open) > maxNamedObligations {
		named += fmt.Sprintf(" and %d more", len(open)-maxNamedObligations)
	}
	return fmt.Sprintf("Finding obligations %s need a person's passed finding evidence on %s that cites them.", named,
		shortCommit(candidate))
}

// findingObligationProblem is the graph's findingObligationProblem for run, under the graph lock. A run outside any graph
// has none; a run whose graph cannot be loaded, live or archived, is refused rather than shown as free of obligations.
func (store *workGraphStore) findingObligationProblem(run agentRun, candidate string) string {
	if run.GraphID == "" {
		return ""
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	graph, _, err := store.graphLocked(run.GraphID)
	if err != nil || graph == nil {
		return "The work graph of this candidate cannot be loaded, so its finding obligations cannot be checked."
	}
	return graph.findingObligationProblem(run, candidate)
}

// findingCitationProblem refuses finding evidence on run unless run is the current integration run of a live graph and
// every cited lineage is a finding obligation of that graph (#1025). It takes the graph lock.
func (store *workGraphStore) findingCitationProblem(run agentRun, commit string, cited []string) string {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.findingCitationProblemLocked(run, commit, cited)
}

// findingCitationProblemLocked is findingCitationProblem for a caller that already holds store.mu.
func (store *workGraphStore) findingCitationProblemLocked(run agentRun, commit string, cited []string) string {
	graph := store.graphs[run.GraphID]
	if graph == nil {
		return "finding evidence belongs on the current integration run of a live work graph"
	}
	integrate := graph.integrateUnit()
	if integrate == nil || len(integrate.RunIDs) == 0 || integrate.RunIDs[len(integrate.RunIDs)-1] != run.ID {
		return "finding evidence belongs on the current integration run of a live work graph"
	}
	// The candidate the graph admitted, not only the run's own commit: evidence recorded before admission, or on a
	// commit the graph never admitted, would otherwise be accepted and then silently never count (#1025).
	if integrate.Candidate == "" || integrate.Candidate != commit {
		return "finding evidence must name the integration candidate admitted by the work graph"
	}
	for _, lineage := range cited {
		if !slices.ContainsFunc(graph.Messages, func(message graphMessage) bool {
			return graph.isObligation(message) && message.lineage() == lineage
		}) {
			return "finding " + lineage + " is not a finding obligation of this work graph"
		}
	}
	return ""
}

// citedFindings normalizes the finding lineages a finding record cites (#1025), under the same bound as obligations.
func citedFindings(several []string) ([]string, string) {
	if len(several) > maxEvidenceObligations {
		return nil, fmt.Sprintf("one record may cite at most %d findings", maxEvidenceObligations)
	}
	cited := make([]string, 0, len(several))
	for _, id := range several {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > maxFindingLineage {
			return nil, fmt.Sprintf("every finding must be a finding id of 1 to %d bytes", maxFindingLineage)
		}
		cited = append(cited, id)
	}
	slices.Sort(cited)
	return slices.Compact(cited), ""
}

// maxFindingLineage bounds one cited finding id; ids are "<graph prefix>-<position>".
const maxFindingLineage = 64
