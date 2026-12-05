package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackgroundReconcileLinksAnUnconfirmedCreationWithoutCreating(t *testing.T) {
	fake := &fakeIssues{}
	github := httptest.NewServer(fake)
	t.Cleanup(github.Close)
	registry := newWorkerRegistry()
	registry.github.apiURL, registry.github.token = github.URL, "control-plane-token"
	agents := newAgentProfileStore()
	runs, err := openAgentRunStore(filepath.Join(t.TempDir(), "runs.json"), registry, agents)
	if err != nil {
		t.Fatal(err)
	}
	objectives := newObjectiveStore(newProductStore())
	objectives.runs = runs
	now := time.Now().UTC()
	created, orphan := strings.Repeat("1", 32), strings.Repeat("2", 32)
	for _, id := range []string{created, orphan} {
		objectives.items[id] = objective{ID: id, Title: "Item " + id[:1], Status: "in_progress", Kind: kindTask, Revision: 3,
			CreatedAt: now, UpdatedAt: now, GitHubIssue: &gitHubIssueLink{Repository: "acme/shop", Pending: true}}
	}
	// GitHub created the issue for the first item but the answer was lost; nothing exists for the second.
	fake.issues = []gitHubIssue{{Number: 41, Title: "Item 1", State: "open", HTMLURL: "https://github.com/acme/shop/issues/41",
		Body: "Body\n<!-- " + workItemMarker(created) + " -->"}}

	objectives.reconcilePendingIssues(context.Background())
	linked, _ := objectives.get(created)
	if linked.GitHubIssue.Pending || linked.GitHubIssue.Number != 41 || linked.GitHubIssue.PublishedRevision != 3 {
		t.Fatalf("lost creation was not linked: %#v", linked.GitHubIssue)
	}
	if still, _ := objectives.get(orphan); !still.GitHubIssue.Pending || fake.creates != 0 {
		t.Fatalf("background reconciliation must only link, never create: %#v creates %d", still.GitHubIssue, fake.creates)
	}
	objectives.issueInFlight = map[string]bool{orphan: true}
	objectives.reconcilePendingIssues(context.Background())
	if objectives.issueInFlight[orphan] != true {
		t.Fatal("reconciliation released a creation that a request owns")
	}
}
