package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// postMergeGitHub serves the required checks of acme/platform's main (a "go" check from rulesets) and the check runs
// that *runs holds for mergeCommit. Any other read, including a check read of another commit, fails the test.
func postMergeGitHub(t *testing.T, harness *graphHarness, mergeCommit string, runs *string) {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/repos/acme/platform"
		switch r.URL.Path {
		case base + "/branches/main":
			_, _ = w.Write([]byte(`{"name":"main","protected":true}`))
		case base + "/rules/branches/main":
			_, _ = w.Write([]byte(`[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"go"}]}}]`))
		case base + "/branches/main/protection":
			http.NotFound(w, r)
		case base + "/commits/" + mergeCommit + "/statuses":
			_, _ = w.Write([]byte(`[]`))
		case base + "/commits/" + mergeCommit + "/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":` + *runs + `}`))
		default:
			t.Errorf("unexpected GitHub request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	registry := harness.store.registry
	registry.github.apiURL, registry.github.client, registry.github.token = provider.URL, provider.Client(), "token"
}

func TestReadRequiredChecksEscapesBranchRefSegments(t *testing.T) {
	const base = "/repos/acme/platform"
	client := updateTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case base + "/branches/feature%2Frelease":
			_, _ = w.Write([]byte(`{"name":"feature/release"}`))
		case base + "/rules/branches/feature%2Frelease":
			_, _ = w.Write([]byte(`[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"go"}]}}]`))
		case base + "/branches/feature%2Frelease/protection":
			http.NotFound(w, r)
		default:
			t.Errorf("branch ref was not encoded as one path segment: %q", r.URL.EscapedPath())
			http.NotFound(w, r)
		}
	}))
	read := readRequiredChecks(t.Context(), client, base, "feature/release")
	if read.err != nil || len(read.checks.Checks) != 1 || read.checks.Checks[0].Context != "go" {
		t.Fatalf("required checks for slash-containing branch = %#v, error %v", read.checks, read.err)
	}
}

// passPostMerge reports the required checks green on mergeCommit and reconciles post-merge verification and delivery.
func passPostMerge(t *testing.T, harness *graphHarness, mergeCommit string) {
	t.Helper()
	runs := `[{"name":"go","status":"completed","conclusion":"success"}]`
	postMergeGitHub(t, harness, mergeCommit, &runs)
	harness.store.reconcilePostMerge(t.Context())
	harness.store.graphs.objectives.reconcileDeliveries()
}

func postMergeRows(harness *graphHarness) []actionRequiredItem {
	var rows []actionRequiredItem
	for _, item := range harness.actionRequired() {
		if item.Kind == actionPostMerge {
			rows = append(rows, item)
		}
	}
	return rows
}

// #1027: a governed merge records T2 on its exact merge commit. Delivery, completion and backlog advancement wait for it;
// a cancelled run is no verdict; a failure is shown with its owner and never delivered; a later green re-run delivers
// and keeps the first failure on record.
func TestPostMergeHoldsDeliveryUntilTheExactMergeCommitPasses(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	if code := operatorMerge(t, harness); code != http.StatusOK {
		t.Fatalf("operator merge = %d", code)
	}
	audited, _ := harness.store.get(run.ID)
	if check := audited.MergeAudit.PostMerge; check == nil || check.Commit != commit(7) || check.Branch != "main" ||
		check.State != postMergePending {
		t.Fatalf("post-merge verification after the merge = %#v", check)
	}
	objectives := harness.store.graphs.objectives
	id := harness.graph().ObjectiveID
	runs := `[{"name":"go","status":"in_progress"}]`
	postMergeGitHub(t, harness, commit(7), &runs)
	step := func(want string) postMergeVerification {
		t.Helper()
		harness.store.reconcilePostMerge(t.Context())
		objectives.reconcileDeliveries()
		current, _ := harness.store.get(run.ID)
		if current.MergeAudit.PostMerge.State != want {
			t.Fatalf("post-merge state = %#v; want %s", current.MergeAudit.PostMerge, want)
		}
		item, _ := objectives.get(id)
		if delivered := item.Delivery != nil || item.Status == "completed"; delivered != (want == postMergePassed) {
			t.Fatalf("with post-merge %s the item is %s with delivery %#v", want, item.Status, item.Delivery)
		}
		return *current.MergeAudit.PostMerge
	}
	step(postMergePending)
	if rows := postMergeRows(harness); len(rows) != 0 {
		t.Fatalf("a young pending verification was shown as needing a person: %#v", rows)
	}
	runs = `[{"name":"go","status":"completed","conclusion":"cancelled"}]`
	step(postMergePending)
	runs = `[{"name":"go","status":"completed","conclusion":"failure"}]`
	failed := step(postMergeFailed)
	if failed.FailedAt.IsZero() || !strings.Contains(failed.FailureReason, `"go"`) {
		t.Fatalf("failure was not recorded: %#v", failed)
	}
	rows := postMergeRows(harness)
	if len(rows) != 1 || rows[0].RunID != run.ID || rows[0].ObjectiveID != id || rows[0].CanAct || len(rows[0].Options) != 0 ||
		!strings.Contains(rows[0].Subject, commit(7)) || !strings.Contains(rows[0].Reason, "Owner: "+localOperator) ||
		!strings.Contains(rows[0].Reason, "previous trusted revision") || rows[0].ActionBlocker == "" {
		t.Fatalf("failed post-merge verification action = %#v", rows)
	}
	runs = `[{"name":"go","status":"completed","conclusion":"success"}]`
	passed := step(postMergePassed)
	if !passed.FailedAt.Equal(failed.FailedAt) || passed.FailureReason != failed.FailureReason {
		t.Fatalf("a passing re-run erased the first failure: %#v", passed)
	}
	item, _ := objectives.get(id)
	if item.Delivery.MergeCommit != commit(7) || item.Delivery.MergedBy != localOperator || item.Acceptance != nil {
		t.Fatalf("delivery after the passing re-run = %#v, acceptance %#v", item.Delivery, item.Acceptance)
	}
	if rows := postMergeRows(harness); len(rows) != 0 {
		t.Fatalf("a passed verification is still shown: %#v", rows)
	}
}

// recordPendingMerge stores a governed merge of run into main as if it happened at mergedAt.
func recordPendingMerge(t *testing.T, store *agentRunStore, runID, mergeCommit string, mergedAt time.Time) {
	t.Helper()
	record := mergeRecord{By: localOperator, MergeCommit: mergeCommit, At: mergedAt,
		PostMerge: newPostMergeVerification(mergeCommit, "main", mergedAt)}
	if err := store.recordMerge(runID, record); err != nil {
		t.Fatal(err)
	}
}

// #1027: a merge whose required checks never report is shown as missing after a bound, then rechecked hourly.
func TestPostMergeMissingIsShownAndRecheckedHourly(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	recordPendingMerge(t, harness.store, run.ID, commit(8), time.Now().UTC().Add(-3*time.Hour))
	runs := `[{"name":"go","status":"queued"}]`
	postMergeGitHub(t, harness, commit(8), &runs)
	harness.store.reconcilePostMerge(t.Context())
	rows := postMergeRows(harness)
	if len(rows) != 1 || !strings.Contains(rows[0].Reason, "have not succeeded") {
		t.Fatalf("missing post-merge verification action = %#v", rows)
	}
	runs = `[{"name":"go","status":"completed","conclusion":"success"}]`
	harness.store.reconcilePostMerge(t.Context())
	if current, _ := harness.store.get(run.ID); current.MergeAudit.PostMerge.State != postMergePending {
		t.Fatalf("an old unverified merge was rechecked within the hour: %#v", current.MergeAudit.PostMerge)
	}
}

// #1027: T2 never passes when GitHub cannot say which checks are required or cannot be read; it stays pending with
// the reason and the item stays undelivered.
func TestPostMergeNeverPassesWithoutReadableRequiredChecks(t *testing.T) {
	for name, test := range map[string]struct {
		protected, rules string
		checkRuns        int
		want             string
	}{
		"no required checks":    {"false", "[]", http.StatusOK, "no required status checks"},
		"unreadable protection": {"true", "[]", http.StatusOK, "Administration: read"},
		"unreadable check runs": {"true", `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"go"}]}}]`, http.StatusBadGateway, "check runs"},
	} {
		harness, run, _ := publishedCandidate(t, false)
		recordPendingMerge(t, harness.store, run.ID, commit(8), time.Now().UTC())
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			base := "/repos/acme/platform"
			switch r.URL.Path {
			case base + "/branches/main":
				_, _ = w.Write([]byte(`{"name":"main","protected":` + test.protected + `}`))
			case base + "/rules/branches/main":
				_, _ = w.Write([]byte(test.rules))
			case base + "/commits/" + commit(8) + "/statuses":
				_, _ = w.Write([]byte(`[]`))
			case base + "/commits/" + commit(8) + "/check-runs":
				w.WriteHeader(test.checkRuns)
				_, _ = w.Write([]byte(`{"check_runs":[]}`))
			default:
				http.NotFound(w, r)
			}
		}))
		registry := harness.store.registry
		registry.github.apiURL, registry.github.client, registry.github.token = provider.URL, provider.Client(), "token"
		harness.store.reconcilePostMerge(t.Context())
		harness.store.graphs.objectives.reconcileDeliveries()
		provider.Close()
		current, _ := harness.store.get(run.ID)
		item, _ := harness.store.graphs.objectives.get(harness.graph().ObjectiveID)
		if check := current.MergeAudit.PostMerge; check.State != postMergePending || !strings.Contains(check.Reason, test.want) ||
			item.Delivery != nil {
			t.Errorf("%s: post-merge %#v, delivery %#v", name, check, item.Delivery)
		}
	}
}

// #1027: a pending verification survives a restart and is finished by the restarted store.
func TestPostMergeVerificationResumesAfterRestart(t *testing.T) {
	harness, run, _ := publishedCandidate(t, false)
	recordPendingMerge(t, harness.store, run.ID, commit(8), time.Now().UTC())
	reopened, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
	if err != nil {
		t.Fatalf("reopen with a pending post-merge verification: %v", err)
	}
	runs := `[{"name":"go","status":"completed","conclusion":"success"}]`
	postMergeGitHub(t, harness, commit(8), &runs)
	reopened.reconcilePostMerge(t.Context())
	again, err := openAgentRunStore(harness.path, harness.store.registry, harness.store.agents)
	if err != nil {
		t.Fatal(err)
	}
	if current, _ := again.get(run.ID); current.MergeAudit.PostMerge.State != postMergePassed ||
		current.MergeAudit.PostMerge.Commit != commit(8) {
		t.Fatalf("post-merge verification after restart = %#v", current.MergeAudit.PostMerge)
	}
}
