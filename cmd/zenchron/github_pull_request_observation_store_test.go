package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestObservationResumesAfterRestart(t *testing.T) {
	harness := newObservationHarness(t)
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"})
	harness.tick()
	before := harness.mustItem(1)
	commits, compares, pins := harness.calls("commit"), harness.calls("compare"), harness.calls("repository")
	harness.reopen()
	harness.tick()
	after := harness.mustItem(1)
	if harness.calls("commit") != commits || harness.calls("compare") != compares || harness.calls("repository") != pins ||
		len(after.History) != 1 || !after.Current.ObservedAt.Equal(before.Current.ObservedAt) || after.Current.Head != sha("b") {
		t.Fatalf("restart re-resolved or duplicated: %#v (commits %d->%d, compares %d->%d, pins %d->%d)", after,
			commits, harness.calls("commit"), compares, harness.calls("compare"), pins, harness.calls("repository"))
	}
}

func TestObservationStoreRefusesCorruptState(t *testing.T) {
	for name, content := range map[string]string{
		"unknown field": `{"version":1,"repositories":{},"items":{},"wake":true}`,
		"wrong version": `{"version":99,"repositories":{},"items":{}}`,
		"bad item key":  `{"version":1,"repositories":{},"items":{"x":{"number":1,"state":"open","current":{}}}}`,
		"bad state":     `{"version":1,"repositories":{},"items":{"42/1":{"number":1,"state":"gone","current":{}}}}`,
		"bad remote":    `{"version":1,"repositories":{"github.com/Acme/Widget":{"github_id":42,"project_ids":["p"]}},"items":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			harness := newObservationHarness(t)
			if err := os.WriteFile(harness.path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := openPullRequestObservationStore(harness.path, harness.products, harness.runs); err == nil {
				t.Fatal("corrupt observation state was loaded")
			}
		})
	}
}

func TestObservationRefusesPullRequestsBeyondTheCap(t *testing.T) {
	harness := newObservationHarness(t)
	old := time.Now().UTC().Add(-time.Hour)
	harness.store.mu.Lock()
	// Records of another repository fill the store; one of them is merged and may be evicted.
	for number := 1; number < maxObservedPullRequests; number++ {
		harness.store.items[observationKey(99, number)] = pullRequestObservation{Number: number, State: "open"}
	}
	harness.store.items[observationKey(99, maxObservedPullRequests)] = pullRequestObservation{Number: maxObservedPullRequests,
		State: "merged", History: []observedChange{{Kind: "merged", At: old}}}
	harness.store.mu.Unlock()
	harness.setPulls(fakeObservedPull{number: 1, head: sha("b"), target: "main"},
		fakeObservedPull{number: 2, head: sha("c"), target: "main"})
	harness.tick()
	_, admitted := harness.item(1)
	_, refused := harness.item(2)
	repository, _ := harness.repository()
	harness.store.mu.Lock()
	_, evictedKept := harness.store.items[observationKey(99, maxObservedPullRequests)]
	count := len(harness.store.items)
	harness.store.mu.Unlock()
	if !admitted || refused || evictedKept || count != maxObservedPullRequests ||
		!strings.Contains(repository.LastError, "limit") {
		t.Fatalf("cap: admitted %v refused-kept %v evicted-kept %v count %d error %q",
			admitted, refused, evictedKept, count, repository.LastError)
	}
}

// TestObservationStateStaysFarBelowTheFileLimit fills every cap with the largest values the store accepts, so the
// state file can never wedge at maxStateFileSize.
func TestObservationStateStaysFarBelowTheFileLimit(t *testing.T) {
	subject := reviewSubject{Target: strings.Repeat("t", maxSubjectTargetSize), Mode: subjectModeDelivery,
		RunID: strings.Repeat("r", 64), RunHead: sha("a"), Head: sha("b"), Base: sha("c"), MergeBase: sha("d"),
		Tree: sha("e"), ObservedAt: time.Now().UTC()}
	history := make([]observedChange, maxObservationHistory)
	for index := range history {
		history[index] = observedChange{Kind: "converted_to_draft", At: time.Now().UTC(), Previous: &subject}
	}
	state := pullRequestObservationState{Version: stateFileVersion, Repositories: map[string]observedRepository{},
		Items: map[string]pullRequestObservation{}}
	for index := range maxObservedRepositories {
		state.Repositories["github.com/acme/"+strings.Repeat("n", 90)+string(rune('a'+index))] = observedRepository{
			GitHubID: int64(index + 1), ProjectIDs: []string{observedProject}, LastError: strings.Repeat("x", maxObservationErrorSize)}
	}
	for number := range maxObservedPullRequests {
		state.Items[observationKey(1<<40, number+1)] = pullRequestObservation{Number: number + 1, State: "open",
			Current: subject, History: history, LastError: strings.Repeat("x", maxObservationErrorSize)}
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > maxStateFileSize/2 {
		t.Fatalf("a full observation state is %d bytes, more than half of the %d-byte limit", len(data), maxStateFileSize)
	}
}
