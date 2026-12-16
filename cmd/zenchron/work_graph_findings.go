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
	_, exists := graph.current(integrate, runs)
	if !exists {
		return false
	}
	problem := graph.findingObligationProblem(integrate.Candidate)
	projected := *integrate
	_, reason := graph.unitState(&projected, runs, false)
	return problem != "" && reason == problem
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

// obligationLineages returns the sorted, distinct lineages of the graph's finding obligations (#1025).
func (graph *workGraph) obligationLineages() []string {
	var lineages []string
	for _, message := range graph.Messages {
		if graph.obligationOrigin(message) != "" {
			lineages = append(lineages, message.lineage())
		}
	}
	slices.Sort(lineages)
	return slices.Compact(lineages)
}

// obligationsOpenAtLastCandidate reports whether a finding obligation is open on the graph's integrated candidate; without
// an integrated candidate every obligation is (#1025, #1087).
func (graph *workGraph) obligationsOpenAtLastCandidate() bool {
	candidate := ""
	if integrate := graph.integrateUnit(); integrate != nil {
		candidate = integrate.Candidate
	}
	return graph.findingObligationProblem(candidate) != ""
}

// findingObligationProblem names the finding obligations that keep candidate from publication and merge, or returns "".
// An obligation stays open unless the graph's Chronwarden decision on this exact candidate clears it. A missing, stale or
// refused decision keeps every obligation open, and an obligation raised after the decision makes it stale (#1087). It is
// the one text for the integrate unit's reason and the delegated merge refusal.
func (graph *workGraph) findingObligationProblem(candidate string) string {
	open, why := graph.openObligationLineages(candidate)
	if len(open) == 0 {
		return ""
	}
	return obligationsOpenProblem(open, why)
}

// openObligationLineages lists the finding obligations still open on candidate and says why they are (#1087). An obligation
// is open unless the graph's decision on this exact candidate clears it; a missing, stale or refused decision leaves all open.
func (graph *workGraph) openObligationLineages(candidate string) ([]string, string) {
	lineages := graph.obligationLineages()
	if len(lineages) == 0 {
		return nil, ""
	}
	verdict := graph.Obligation
	if verdict == nil || verdict.Candidate != candidate || !slices.Equal(verdict.Requested, lineages) {
		return lineages, noDecisionReason(candidate, "its decision is missing or stale")
	}
	if verdict.Reason != "" {
		return lineages, verdict.Reason
	}
	open := slices.DeleteFunc(slices.Clone(lineages), func(lineage string) bool {
		return slices.Contains(verdict.Cleared, lineage) && !slices.Contains(verdict.Blocked, lineage)
	})
	return open, "Chronwarden has not cleared them on " + shortCommit(candidate) + "."
}

// maxNamedObligations bounds how many open lineages a refusal names, so a unit's stored reason stays small.
const maxNamedObligations = 10

// obligationsOpenProblem is the refusal that names open finding obligations and why they stay open.
func obligationsOpenProblem(open []string, why string) string {
	named := strings.Join(open[:min(len(open), maxNamedObligations)], ", ")
	if len(open) > maxNamedObligations {
		named += fmt.Sprintf(" and %d more", len(open)-maxNamedObligations)
	}
	return fmt.Sprintf("Finding obligations %s stay open: %s", named, why)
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
	return graph.findingObligationProblem(candidate)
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
			return graph.obligationOrigin(message) != "" && message.lineage() == lineage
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
