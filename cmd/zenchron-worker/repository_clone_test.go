package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const cloneTestWorkerID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

var shopGrant = &workerConfig{Repositories: map[string]repositoryConfig{"github.com/alice/shop": {}}}

// serveFakeGitHub makes https://github.com/alice/<name>.git resolve to the given URL for git in this test.
func serveFakeGitHub(t *testing.T, name, url string, extra ...string) {
	t.Helper()
	pairs := append([]string{"url." + url + ".insteadOf", "https://github.com/alice/" + name + ".git"}, extra...)
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(len(pairs)/2))
	for i := 0; i < len(pairs); i += 2 {
		t.Setenv("GIT_CONFIG_KEY_"+strconv.Itoa(i/2), pairs[i])
		t.Setenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i/2), pairs[i+1])
	}
}

func bareRepository(t *testing.T) string {
	return bareRepositoryOn(t, "main")
}

func bareRepositoryOn(t *testing.T, branch string) string {
	t.Helper()
	source := t.TempDir()
	runGit(t, source, "init", "--quiet", "-b", branch)
	runGit(t, source, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "init")
	bare := filepath.Join(t.TempDir(), "shop.git")
	runGit(t, source, "clone", "--quiet", "--bare", source, bare)
	return bare
}

func shopCommand() workerapi.CloneCommand {
	return workerapi.CloneCommand{RequestID: strings.Repeat("a", 32), AttemptID: strings.Repeat("e", 32), Owner: "alice", Name: "shop"}
}

func TestCloneRepositoryPublishesARequestBoundCheckout(t *testing.T) {
	serveFakeGitHub(t, "shop", "file://"+bareRepository(t))
	root := t.TempDir()
	result := cloneRepository(context.Background(), root, cloneTestWorkerID, shopCommand(), shopGrant)
	if result.Error != "" || len(result.Head) != 40 {
		t.Fatalf("clone result = %#v", result)
	}
	projects, err := discoverProjects(root, cloneTestWorkerID)
	if err != nil || len(projects) != 1 || projects[0].ID != result.ProjectID || projects[0].Remote != "github.com/alice/shop" ||
		projects[0].Head != result.Head {
		t.Fatalf("projects = %#v %v", projects, err)
	}
	// The same command again finds the folder and refuses it rather than adopting it.
	if again := cloneRepository(context.Background(), root, cloneTestWorkerID, shopCommand(), shopGrant); !strings.Contains(again.Error, "nothing was overwritten or adopted") {
		t.Fatalf("repeat = %#v", again)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Fatalf("staging left behind: %v", entries)
	}
}

func TestCloneRepositoryNeedsAnExplicitGrantAndNeverTouchesExistingFolders(t *testing.T) {
	serveFakeGitHub(t, "shop", "file://"+bareRepository(t))
	root := t.TempDir()
	for _, config := range []*workerConfig{nil, {Repositories: map[string]repositoryConfig{"github.com/alice/other": {}}},
		{unlisted: true}, {unlisted: true, account: "bob"}} {
		if result := cloneRepository(context.Background(), root, cloneTestWorkerID, shopCommand(), config); !strings.Contains(result.Error, "worker.json") {
			t.Fatalf("ungranted clone = %#v", result)
		}
	}
	for _, name := range []string{".", "..", ".git", "a/b", "shop.git", ".zenchron-clone-x"} {
		command := shopCommand()
		command.Name = name
		if result := cloneRepository(context.Background(), root, cloneTestWorkerID, command, shopGrant); result.Error != "the clone command is invalid" {
			t.Fatalf("name %q = %#v", name, result)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "shop"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shop", "keep.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An unrelated folder that happens to look like a leftover staging folder is never removed.
	if err := os.Mkdir(filepath.Join(root, cloneStagingPrefix+"unknown"), 0o700); err != nil {
		t.Fatal(err)
	}
	if result := cloneRepository(context.Background(), root, cloneTestWorkerID, shopCommand(), shopGrant); !strings.Contains(result.Error, "nothing was overwritten") {
		t.Fatalf("clone over an existing folder = %#v", result)
	}
	if data, err := os.ReadFile(filepath.Join(root, "shop", "keep.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("existing folder changed: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, cloneStagingPrefix+"unknown")); err != nil {
		t.Fatalf("unknown staging-like folder removed: %v", err)
	}
}

func TestFailedCloneLeavesNothingBehind(t *testing.T) {
	serveFakeGitHub(t, "shop", "file:///nonexistent/shop.git")
	root := t.TempDir()
	result := cloneRepository(context.Background(), root, cloneTestWorkerID, shopCommand(), shopGrant)
	if !strings.HasPrefix(result.Error, "git clone failed") || result.ProjectID != "" {
		t.Fatalf("failed clone result = %#v", result)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("failed clone left files: %v", entries)
	}
}

func TestSlowCloneRunsInTheBackground(t *testing.T) {
	// The remote never answers, so the clone blocks until it is cancelled.
	serveFakeGitHub(t, "shop", "ext::sleep 60", "protocol.ext.allow", "always")
	ctx, cancel := context.WithCancel(context.Background())
	clones := &cloner{root: t.TempDir(), workerID: cloneTestWorkerID, config: shopGrant, receipts: t.TempDir()}
	started := time.Now()
	clones.enqueue(ctx, []workerapi.CloneCommand{shopCommand()})
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("enqueue blocked for %v", elapsed)
	}
	// Wait (bounded) until the clone is running, then confirm it has not reported yet.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if staged, _ := filepath.Glob(filepath.Join(clones.root, cloneStagingPrefix+"*")); len(staged) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("clone did not start")
		}
	}
	if results := clones.takeResults(); len(results) != 0 {
		t.Fatalf("results before the clone finished = %#v", results)
	}
	cancel()
	clones.wait()
	results := clones.takeResults()
	if len(results) != 1 || results[0].Error == "" {
		t.Fatalf("cancelled clone results = %#v", results)
	}
	clones.returnResults(results)
	if again := clones.takeResults(); len(again) != 1 {
		t.Fatalf("returned results = %#v", again)
	}
}

func TestCloneRepositoryAcceptsDotPrefixedNamesAndRefusesNonMainBranches(t *testing.T) {
	serveFakeGitHub(t, ".github", "file://"+bareRepository(t))
	command := shopCommand()
	command.Name = ".github"
	grant := &workerConfig{Repositories: map[string]repositoryConfig{"github.com/alice/.github": {}}}
	if result := cloneRepository(context.Background(), t.TempDir(), cloneTestWorkerID, command, grant); result.Error != "" {
		t.Fatalf(".github clone = %#v", result)
	}

	serveFakeGitHub(t, "shop", "file://"+bareRepositoryOn(t, "master"))
	root := t.TempDir()
	if result := cloneRepository(context.Background(), root, cloneTestWorkerID, shopCommand(), shopGrant); !strings.Contains(result.Error, "not main") {
		t.Fatalf("non-main clone = %#v", result)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("non-main clone left files: %v", entries)
	}
}

func TestPublishedCloneIsReportedAfterAWorkerRestart(t *testing.T) {
	serveFakeGitHub(t, "shop", "file://"+bareRepository(t))
	root, receipts := t.TempDir(), t.TempDir()
	first := &cloner{root: root, workerID: cloneTestWorkerID, config: shopGrant, receipts: receipts}
	first.enqueue(context.Background(), []workerapi.CloneCommand{shopCommand()})
	first.wait()
	published := first.takeResults()
	if len(published) != 1 || published[0].Error != "" || published[0].AttemptID != shopCommand().AttemptID {
		t.Fatalf("published results = %#v", published)
	}
	// The worker stops before a heartbeat delivers the result; the next worker replays it from its receipt.
	restarted := &cloner{root: root, workerID: cloneTestWorkerID, config: shopGrant, receipts: receipts}
	restarted.loadReceipts()
	replayed := restarted.takeResults()
	if len(replayed) != 1 || replayed[0] != published[0] {
		t.Fatalf("replayed results = %#v", replayed)
	}
	restarted.delivered(replayed)
	again := &cloner{root: root, workerID: cloneTestWorkerID, config: shopGrant, receipts: receipts}
	again.loadReceipts()
	if results := again.takeResults(); len(results) != 0 {
		t.Fatalf("delivered receipt replayed: %#v", results)
	}
}

func TestCloneReceiptIsNotReplayedForAChangedCheckout(t *testing.T) {
	serveFakeGitHub(t, "shop", "file://"+bareRepository(t))
	root, receipts := t.TempDir(), t.TempDir()
	first := &cloner{root: root, workerID: cloneTestWorkerID, config: shopGrant, receipts: receipts}
	first.enqueue(context.Background(), []workerapi.CloneCommand{shopCommand()})
	first.wait()
	runGit(t, filepath.Join(root, "shop"), "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "later")
	restarted := &cloner{root: root, workerID: cloneTestWorkerID, config: shopGrant, receipts: receipts}
	restarted.loadReceipts()
	if results := restarted.takeResults(); len(results) != 0 {
		t.Fatalf("receipt replayed for a changed checkout: %#v", results)
	}
}
