package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	subjectHead      = "1111111111111111111111111111111111111111"
	subjectBase      = "2222222222222222222222222222222222222222"
	subjectTree      = "3333333333333333333333333333333333333333"
	subjectMergeBase = "4444444444444444444444444444444444444444"
)

// subjectGitHub serves the commit and compare reads of one head, so a read for any other revision fails.
func subjectGitHub(t *testing.T, tree, mergeBase string) gitHubClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/widget/git/commits/" + subjectHead:
			_ = json.NewEncoder(w).Encode(map[string]any{"sha": subjectHead, "tree": map[string]string{"sha": tree}})
		case "/repos/acme/widget/compare/" + subjectBase + "..." + subjectHead:
			if r.URL.Query().Get("per_page") != "1" {
				t.Errorf("compare must bound its commit list, query = %s", r.URL.RawQuery)
			}
			if mergeBase == "" {
				_, _ = w.Write([]byte("{}"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"merge_base_commit": map[string]string{"sha": mergeBase}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return gitHubClient{apiURL: server.URL, token: "token", client: server.Client()}
}

func subjectPull() gitHubPullRequest {
	var pull gitHubPullRequest
	pull.Number, pull.Head.SHA, pull.Base.Ref, pull.Base.Repo.ID = 7, subjectHead, "main", 42
	return pull
}

func TestStandaloneSubjectHasNoRunFields(t *testing.T) {
	client := subjectGitHub(t, subjectTree, subjectMergeBase)
	subject, err := client.pullRequestSubject(context.Background(), "acme", "widget", subjectPull(), subjectBase, nil)
	if err != nil {
		t.Fatal(err)
	}
	if subject.Mode != subjectModeStandalone || subject.RunID != "" || subject.RunHead != "" ||
		subject.Target != "main" || subject.Head != subjectHead || subject.Base != subjectBase ||
		subject.Tree != subjectTree || subject.MergeBase != subjectMergeBase || subject.ObservedAt.IsZero() {
		t.Fatalf("standalone subject = %#v", subject)
	}
}

func TestDeliverySubjectRecordsTheRunHeadBesideThePullRequestHead(t *testing.T) {
	client := subjectGitHub(t, subjectTree, subjectMergeBase)
	producer := agentRun{ID: "run-1", CommitSHA: strings.Repeat("5", 40)}
	subject, err := client.pullRequestSubject(context.Background(), "acme", "widget", subjectPull(), subjectBase, &producer)
	if err != nil {
		t.Fatal(err)
	}
	// The host records both; deciding that they differ is Chronwarden's producer-mismatch, not the host's.
	if subject.Mode != subjectModeDelivery || subject.RunID != "run-1" || subject.RunHead != producer.CommitSHA ||
		subject.Head != subjectHead {
		t.Fatalf("delivery subject = %#v", subject)
	}
	producer.CommitSHA = ""
	if _, err := client.pullRequestSubject(context.Background(), "acme", "widget", subjectPull(), subjectBase, &producer); err == nil ||
		!strings.Contains(err.Error(), "run") {
		t.Fatalf("a producing run without a full commit was accepted: %v", err)
	}
}

func TestSubjectReadsTreeAndMergeBaseForTheExactHead(t *testing.T) {
	client := subjectGitHub(t, subjectTree, subjectMergeBase)
	moved := subjectPull()
	moved.Head.SHA = strings.Repeat("6", 40)
	if _, err := client.pullRequestSubject(context.Background(), "acme", "widget", moved, subjectBase, nil); err == nil {
		t.Fatal("a head GitHub has no tree or merge base for was resolved")
	}
	if _, err := client.pullRequestSubject(context.Background(), "acme", "widget", subjectPull(), strings.Repeat("7", 40), nil); err == nil {
		t.Fatal("a target tip GitHub has no comparison for was resolved")
	}
}

func TestSubjectRefusesIncompleteGitHubFacts(t *testing.T) {
	for _, test := range []struct {
		name      string
		field     string
		tree      string
		mergeBase string
		change    func(*gitHubPullRequest)
	}{
		{name: "abbreviated head", field: "head", change: func(pull *gitHubPullRequest) { pull.Head.SHA = subjectHead[:12] }},
		{name: "uppercase head", field: "head", change: func(pull *gitHubPullRequest) { pull.Head.SHA = strings.ToUpper("abcdef") + subjectHead[6:] }},
		{name: "empty tree", field: "tree", tree: "-"},
		{name: "missing merge base", field: "merge base", mergeBase: "-"},
		{name: "missing repository id", field: "repository", change: func(pull *gitHubPullRequest) { pull.Base.Repo.ID = 0 }},
		{name: "empty target", field: "target", change: func(pull *gitHubPullRequest) { pull.Base.Ref = "" }},
		{name: "missing number", field: "number", change: func(pull *gitHubPullRequest) { pull.Number = 0 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			tree, mergeBase := subjectTree, subjectMergeBase
			if test.tree == "-" {
				tree = ""
			}
			if test.mergeBase == "-" {
				mergeBase = ""
			}
			pull := subjectPull()
			if test.change != nil {
				test.change(&pull)
			}
			_, err := subjectGitHub(t, tree, mergeBase).pullRequestSubject(context.Background(), "acme", "widget", pull, subjectBase, nil)
			if err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("error = %v, want one naming %q", err, test.field)
			}
		})
	}
}
