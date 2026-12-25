package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// pushedCheckout clones a bare origin into <root>/shop and returns the confirmed deletion command for it.
func pushedCheckout(t *testing.T) (root, path string, command workerapi.DeletionCommand) {
	t.Helper()
	bare := bareRepository(t)
	root = t.TempDir()
	path = filepath.Join(root, "shop")
	runGit(t, root, "clone", "--quiet", bare, path)
	serveRemote(t, path, "origin", "https://github.com/alice/shop.git", bare)
	project := projectAt(path, cloneTestWorkerID)
	return root, path, workerapi.DeletionCommand{DeletionID: strings.Repeat("a", 32), AttemptID: strings.Repeat("e", 32),
		ProjectID: project.ID, Name: "shop", Remote: project.Remote, Head: project.Head}
}

// serveRemote names a remote by url while Git's transport for it is the local bare repository.
func serveRemote(t *testing.T, path, name, url, bare string) {
	t.Helper()
	runGit(t, path, "config", "remote."+name+".url", url)
	runGit(t, path, "config", "url."+bare+".insteadOf", url)
}

func deleteFor(t *testing.T, root string, command workerapi.DeletionCommand, config *workerConfig) string {
	t.Helper()
	return deleteCheckout(context.Background(), root, t.TempDir(), cloneTestWorkerID, command, config)
}

func commitAs(t *testing.T, path string, args ...string) {
	t.Helper()
	runGit(t, path, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
}

func TestDeleteCheckoutRemovesOnlyTheConfirmedCleanCheckout(t *testing.T) {
	root, _, command := pushedCheckout(t)
	if problem := deleteFor(t, root, command, shopGrant); problem != "" {
		t.Fatalf("delete = %q", problem)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("left after deletion: %v", entries)
	}
	// A retry after a lost result confirms the folder is absent and reports it deleted.
	if problem := deleteFor(t, root, command, shopGrant); problem != "" {
		t.Fatalf("repeat = %q", problem)
	}
}

func TestDeleteCheckoutRefusesWhenWorkWouldBeLost(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, path string)
		want    string
	}{
		{"untracked file", func(t *testing.T, path string) {
			if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "untracked"},
		{"unpushed commit", func(t *testing.T, path string) {
			commitAs(t, path, "commit", "--quiet", "--allow-empty", "-m", "local")
		}, "not on any remote"},
		{"detached commit", func(t *testing.T, path string) {
			runGit(t, path, "checkout", "--quiet", "--detach")
			commitAs(t, path, "commit", "--quiet", "--allow-empty", "-m", "detached")
		}, "not on any remote"},
		{"tag-only commit", func(t *testing.T, path string) {
			commitAs(t, path, "commit", "--quiet", "--allow-empty", "-m", "tagged")
			runGit(t, path, "tag", "keep")
			runGit(t, path, "reset", "--quiet", "--hard", "HEAD~1")
		}, "not on any remote"},
		{"reflog-only commit", func(t *testing.T, path string) {
			commitAs(t, path, "commit", "--quiet", "--allow-empty", "-m", "dropped")
			runGit(t, path, "reset", "--quiet", "--hard", "HEAD~1")
		}, "not on any remote"},
		{"stash", func(t *testing.T, path string) {
			if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			runGit(t, path, "add", "notes.txt")
			commitAs(t, path, "stash", "--quiet")
		}, "stashed"},
		{"linked worktree", func(t *testing.T, path string) {
			runGit(t, path, "worktree", "add", "--quiet", "--detach", filepath.Join(t.TempDir(), "wt"))
		}, "linked worktrees"},
		{"submodule", func(t *testing.T, path string) {
			if err := os.MkdirAll(filepath.Join(path, ".git", "modules", "lib"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "submodules"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, path, command := pushedCheckout(t)
			test.prepare(t, path)
			// The refusal is about lost work, not identity, so confirm against the checkout's current commit.
			command.Head = projectAt(path, cloneTestWorkerID).Head
			if problem := deleteFor(t, root, command, shopGrant); !strings.Contains(problem, test.want) || !strings.Contains(problem, "nothing was deleted") {
				t.Fatalf("delete = %q", problem)
			}
			if !isGitCheckout(path) {
				t.Fatal("refused deletion removed the checkout")
			}
		})
	}
}

func TestDeleteCheckoutConfirmsCommitsOnTheLiveRemote(t *testing.T) {
	const backup = "https://github.com/alice/backup.git"
	// copyOfOrigin is a second bare repository holding everything the origin holds now.
	copyOfOrigin := func(t *testing.T, bare string) string {
		copied := filepath.Join(t.TempDir(), "backup.git")
		runGit(t, t.TempDir(), "clone", "--quiet", "--bare", bare, copied)
		return copied
	}
	rewind := func(t *testing.T, _, bare string) { runGit(t, bare, "update-ref", "refs/heads/main", "main~1") }
	for _, test := range []struct {
		name    string
		change  func(t *testing.T, path, bare string)
		deletes bool
	}{
		{"rewritten branch", rewind, false},
		{"deleted branch", func(t *testing.T, _, bare string) { runGit(t, bare, "update-ref", "-d", "refs/heads/main") }, false},
		{"offline remote", func(t *testing.T, _, bare string) {
			if err := os.RemoveAll(bare); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"remote ahead of the last fetch", func(t *testing.T, _, bare string) {
			other := filepath.Join(t.TempDir(), "other")
			runGit(t, t.TempDir(), "clone", "--quiet", bare, other)
			commitAs(t, other, "commit", "--quiet", "--allow-empty", "-m", "theirs")
			runGit(t, other, "push", "--quiet", "origin", "main")
		}, false},
		{"held only by a local-path remote", func(t *testing.T, path, bare string) {
			runGit(t, path, "remote", "add", "local", copyOfOrigin(t, bare))
			rewind(t, path, bare)
		}, false},
		{"held by another live remote", func(t *testing.T, path, bare string) {
			serveRemote(t, path, "backup", backup, copyOfOrigin(t, bare))
			rewind(t, path, bare)
		}, true},
		{"held only by a live tag", func(t *testing.T, path, bare string) {
			runGit(t, bare, "-c", "user.name=t", "-c", "user.email=t@example.com", "tag", "-a", "-m", "v1", "v1", "main")
			rewind(t, path, bare)
		}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, path, command := pushedCheckout(t)
			bare := strings.TrimSpace(runGit(t, path, "remote", "get-url", "origin"))
			commitAs(t, path, "commit", "--quiet", "--allow-empty", "-m", "B")
			runGit(t, path, "push", "--quiet", "origin", "main")
			command.Head = projectAt(path, cloneTestWorkerID).Head
			test.change(t, path, bare)
			problem := deleteFor(t, root, command, shopGrant)
			if test.deletes && (problem != "" || isGitCheckout(path)) {
				t.Fatalf("delete = %q", problem)
			}
			if !test.deletes && (!strings.Contains(problem, "not on any remote") || !isGitCheckout(path)) {
				t.Fatalf("delete = %q", problem)
			}
		})
	}
}

// Work saved while a remote is slow to answer must still be seen: ls-remote runs the uploadpack script mid-check.
func TestDeleteCheckoutChecksTheCheckoutAfterAskingTheRemote(t *testing.T) {
	for _, test := range []struct{ name, during, want string }{
		{"new file", `echo mine > "%s/NOTES.md"`, "uncommitted changes or untracked files"},
		{"changed origin", `git -C "%s" config remote.origin.url https://github.com/alice/other.git`, "not the checkout"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, path, command := pushedCheckout(t)
			script := filepath.Join(t.TempDir(), "uploadpack")
			body := "#!/bin/sh\n" + fmt.Sprintf(test.during, path) + "\nexec git-upload-pack \"$@\"\n"
			if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
			runGit(t, path, "config", "remote.origin.uploadpack", script)
			problem := deleteFor(t, root, command, shopGrant)
			if !strings.Contains(problem, test.want) || !isGitCheckout(path) {
				t.Fatalf("delete = %q", problem)
			}
		})
	}
}

// In a partial clone, naming a commit that was never fetched makes Git fetch it: a second network wait after the checks.
// The script saves a file only during that second call, so the file exists only if Git went back to the network.
func TestDeleteCheckoutNeverLazilyFetchesInAPartialClone(t *testing.T) {
	root, path, command := pushedCheckout(t)
	bare := strings.TrimSpace(runGit(t, path, "remote", "get-url", "origin"))
	other := filepath.Join(t.TempDir(), "other")
	runGit(t, t.TempDir(), "clone", "--quiet", bare, other)
	commitAs(t, other, "commit", "--quiet", "--allow-empty", "-m", "theirs")
	runGit(t, other, "push", "--quiet", "origin", "main")
	runGit(t, bare, "config", "uploadpack.allowFilter", "true")
	runGit(t, path, "config", "core.repositoryformatversion", "1")
	runGit(t, path, "config", "extensions.partialClone", "origin")
	runGit(t, path, "config", "remote.origin.promisor", "true")
	state := t.TempDir()
	script := filepath.Join(state, "uploadpack")
	body := fmt.Sprintf("#!/bin/sh\nif [ -e \"%[1]s/asked\" ]; then echo mine > \"%[2]s/NOTES.md\"; fi\n"+
		": > \"%[1]s/asked\"\nexec git-upload-pack \"$@\"\n", state, path)
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, path, "config", "remote.origin.uploadpack", script)
	problem := deleteFor(t, root, command, shopGrant)
	if !strings.Contains(problem, "not on any remote") || !isGitCheckout(path) {
		t.Fatalf("delete = %q", problem)
	}
	if _, err := os.Stat(filepath.Join(path, "NOTES.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Git fetched from the remote after the checks: %v", err)
	}
}

// The advice in the refusal must clear it: a plain fetch keeps the tracking ref of a branch deleted on the remote.
func TestDeleteCheckoutRefusalAdviceClearsAStaleTrackingRef(t *testing.T) {
	root, path, command := pushedCheckout(t)
	runGit(t, path, "checkout", "--quiet", "-b", "feature")
	commitAs(t, path, "commit", "--quiet", "--allow-empty", "-m", "feature")
	runGit(t, path, "push", "--quiet", "origin", "feature")
	runGit(t, path, "checkout", "--quiet", "main")
	runGit(t, path, "branch", "--quiet", "-D", "feature")
	bare := strings.TrimSpace(runGit(t, path, "remote", "get-url", "origin"))
	runGit(t, bare, "update-ref", "-d", "refs/heads/feature")
	// Leave only the tracking ref holding the commit.
	runGit(t, path, "reflog", "expire", "--expire=now", "--all")
	problem := deleteFor(t, root, command, shopGrant)
	_, advice, found := strings.Cut(problem, "run git fetch ")
	if !found {
		t.Fatalf("delete = %q", problem)
	}
	flag, _, _ := strings.Cut(advice, ",")
	runGit(t, path, "fetch", "--quiet", flag)
	if problem := deleteFor(t, root, command, shopGrant); problem != "" {
		t.Fatalf("delete after following the advice = %q", problem)
	}
}

func TestDeleteCheckoutRefusesACheckoutThatChangedSinceConfirmation(t *testing.T) {
	root, path, command := pushedCheckout(t)
	// Replace the folder with another clean, pushed repository at the same path: same project ID, other origin.
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "clone", "--quiet", bareRepository(t), path)
	// A commit of its own: two fixture repositories created in the same second can share an identical first commit.
	commitAs(t, path, "commit", "--quiet", "--allow-empty", "-m", "replacement")
	runGit(t, path, "remote", "set-url", "origin", "https://github.com/alice/other.git")
	if problem := deleteFor(t, root, command, nil); !strings.Contains(problem, "not the checkout that was confirmed") {
		t.Fatalf("swapped checkout = %q", problem)
	}
	runGit(t, path, "remote", "set-url", "origin", "https://github.com/alice/shop.git")
	if problem := deleteFor(t, root, command, nil); !strings.Contains(problem, "not the checkout that was confirmed") {
		t.Fatalf("same origin, other commit = %q", problem)
	}
	if !isGitCheckout(path) {
		t.Fatal("replacement checkout removed")
	}
}

func TestDeleteCheckoutWaitsForTheProjectWorktreeLock(t *testing.T) {
	root, path, command := pushedCheckout(t)
	worktrees := t.TempDir()
	held, err := lockWorktreeLifecycle(context.Background(), worktrees, command.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if problem := deleteCheckout(ctx, root, worktrees, cloneTestWorkerID, command, shopGrant); !strings.Contains(problem, "could not be locked") {
		t.Fatalf("delete while a run holds the lock = %q", problem)
	}
	if !isGitCheckout(path) {
		t.Fatal("checkout removed while its worktree lock was held")
	}
	held.Close()
	if problem := deleteCheckout(context.Background(), root, worktrees, cloneTestWorkerID, command, shopGrant); problem != "" {
		t.Fatalf("delete after the lock is released = %q", problem)
	}
}

func TestDeleteCheckoutSettlesOnlyConfirmedAbsence(t *testing.T) {
	root, path, command := pushedCheckout(t)
	staging := filepath.Join(root, deletionStagingPrefix+command.DeletionID)
	if problem := deleteFor(t, root, command, &workerConfig{Repositories: map[string]repositoryConfig{}}); !strings.Contains(problem, "no longer serves") {
		t.Fatalf("unserved checkout = %q", problem)
	}
	// An earlier attempt's leftover beside an existing checkout is reported, not removed.
	if err := os.Mkdir(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	if problem := deleteFor(t, root, command, shopGrant); !strings.Contains(problem, "both the checkout") {
		t.Fatalf("checkout and leftover = %q", problem)
	}
	// A partly removed checkout (moved aside, not yet removed) is finished by the retry.
	if err := os.Remove(staging); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, staging); err != nil {
		t.Fatal(err)
	}
	if problem := deleteFor(t, root, command, shopGrant); problem != "" {
		t.Fatalf("finishing a partial deletion = %q", problem)
	}
	if _, err := os.Lstat(staging); !os.IsNotExist(err) {
		t.Fatalf("partial deletion left %s: %v", staging, err)
	}
	if os.Geteuid() == 0 {
		return
	}
	// An uninspectable folder is never reported deleted.
	root, _, command = pushedCheckout(t)
	if err := os.Chmod(root, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(root, 0o700)
	if problem := deleteFor(t, root, command, shopGrant); problem == "" {
		t.Fatal("an unreadable checkout was reported deleted")
	}
}

func TestDeleteCheckoutRefusesTheProjectsRootItself(t *testing.T) {
	_, path, command := pushedCheckout(t)
	if problem := deleteFor(t, path, command, shopGrant); !strings.Contains(problem, "directly inside") {
		t.Fatalf("delete of the root checkout = %q", problem)
	}
	if !isGitCheckout(path) {
		t.Fatal("root checkout removed")
	}
}

func TestDeleteCheckoutEnforcesCommitContract(t *testing.T) {
	for _, tc := range []struct {
		name string
		head string
	}{
		{name: "empty head from older control plane", head: ""},
		{name: "64-hex head from older control plane", head: strings.Repeat("a", 64)},
		{name: "uppercase 40-hex head", head: strings.Repeat("A", 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path, command := pushedCheckout(t)
			command.Head = tc.head
			if problem := deleteFor(t, root, command, shopGrant); problem != "the deletion command is invalid" {
				t.Fatalf("delete with head %q = %q, want invalid command refusal", tc.head, problem)
			}
			if !isGitCheckout(path) {
				t.Fatalf("checkout was removed for unsupported head %q", tc.head)
			}
		})
	}
	root, path, command := pushedCheckout(t)
	if !workerapi.ValidDeletionCommit(command.Head) {
		t.Fatalf("fixture head %q does not satisfy deletion commit contract", command.Head)
	}
	if problem := deleteFor(t, root, command, shopGrant); problem != "" {
		t.Fatalf("delete valid 40-hex head = %q", problem)
	}
	if isGitCheckout(path) {
		t.Fatal("confirmed checkout was not deleted")
	}
}
