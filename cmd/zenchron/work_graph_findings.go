package main

import (
	"cmp"
	"net/http"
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
		case graph.Status != graphActive:
			return http.StatusConflict, "only an active work graph's candidate can be returned for remediation"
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
