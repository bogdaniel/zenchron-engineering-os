package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// worktreeRoot is where run worktrees live, created private to this user and resolved, because the
// sandbox rules compare resolved paths. The default lies outside the home directory, which is confidential:
// a run must be able to resolve its own path without the sandbox opening any confidential directory.
func worktreeRoot() (string, error) {
	root := strings.TrimSpace(os.Getenv("ZENCHRON_WORKTREES_ROOT"))
	if root == "" {
		root = defaultWorktreeRoot()
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve worktree root: %w", err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("create worktree root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve worktree root: %w", err)
	}
	// The default's parent is in a directory every user can write, so another user could have made it first.
	private := []string{resolved}
	if os.Getenv("ZENCHRON_WORKTREES_ROOT") == "" {
		private = append(private, filepath.Dir(resolved))
	}
	for _, directory := range private {
		if err := requirePrivateDirectory(directory); err != nil {
			return "", err
		}
	}
	return resolved, nil
}

// requirePrivateDirectory refuses a directory another user owns or may enter.
func requirePrivateDirectory(directory string) error {
	info, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", directory, err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(owner.Uid) != os.Getuid() || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must be a directory owned by this user with mode 0700", directory)
	}
	return nil
}

// defaultWorktreeRoot is a persistent directory outside home directories: macOS keeps /Library/Caches across
// restarts and lets administrators write it, other systems keep /var/tmp.
func defaultWorktreeRoot() string {
	parent := "/var/tmp"
	if runtime.GOOS == "darwin" {
		parent = "/Library/Caches"
	}
	return filepath.Join(parent, fmt.Sprintf("zenchron-%d", os.Getuid()), "worktrees")
}

// legacyWorktreeRoot is where worktrees lived before the default moved out of the home directory; a run
// that started there is moved on its next attempt. It is empty when the operator chose the root.
func legacyWorktreeRoot() string {
	if strings.TrimSpace(os.Getenv("ZENCHRON_WORKTREES_ROOT")) != "" {
		return ""
	}
	cacheDirectory, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cacheDirectory, "zenchron", "worktrees")
}

// prepareWorktree creates the worktree of one run at root/<run id>, on a new branch from
// baseBranch. A worktree that already exists on that branch is reused, so a later attempt continues in it.
func prepareWorktree(ctx context.Context, root string, project discoveredProject, runID, branch, baseBranch, startCommit, repository string) error {
	if root == "" || !validID(project.ID) || !validID(runID) || !isGitCheckout(project.Path) {
		return errors.New("invalid worktree target")
	}
	if err := validateGitBranch(ctx, project.Path, branch); err != nil {
		return err
	}
	if err := validateGitBranch(ctx, project.Path, baseBranch); err != nil {
		return err
	}
	// Every path below, including a reused worktree or a retained run branch, belongs to this repository.
	if _, err := verifyOriginIdentity(ctx, project.Path, repository); err != nil {
		return err
	}
	verifiedBase := ""
	if startCommit == "" && !strings.HasPrefix(baseBranch, workerapi.AgentRunBranch("")) {
		base, verifyErr := verifyBaseMatchesOrigin(ctx, project.Path, baseBranch, repository)
		if verifyErr != nil {
			return verifyErr
		}
		verifiedBase = base
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve worktree root: %w", err)
	}
	path := filepath.Join(absoluteRoot, runID)
	if info, err := os.Lstat(path); err == nil {
		if !info.IsDir() {
			return errors.New("worktree destination is not a directory")
		}
		// An earlier attempt's agent may have replaced the .git link; nothing below may read through it.
		if err := restoreWorktreeGitLink(ctx, project.Path, path); err != nil {
			return err
		}
		currentBranch, err := gitOutput(ctx, "-C", path, "branch", "--show-current")
		if err != nil {
			return errors.New("worktree destination belongs to a different branch")
		}
		currentBranch = strings.TrimSpace(currentBranch)
		if currentBranch == "" {
			head, headErr := gitOutput(ctx, "-C", path, "rev-parse", "HEAD")
			branchHead, branchErr := gitOutput(ctx, "-C", project.Path, "rev-parse", "--verify", "refs/heads/"+branch)
			if headErr != nil || branchErr != nil || strings.TrimSpace(head) != strings.TrimSpace(branchHead) {
				return errors.New("detached worktree does not match its run branch")
			}
			if err := gitCommand(ctx, "-C", path, "checkout", branch).Run(); err != nil {
				return fmt.Errorf("restore detached run branch: %w", err)
			}
		} else if currentBranch != branch {
			return errors.New("worktree destination belongs to a different branch")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect worktree destination: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create worktree parent: %w", err)
	}
	existingBranch, err := gitOutput(ctx, "-C", project.Path, "branch", "--list", "--format=%(refname:short)", "--", branch)
	if err != nil {
		return fmt.Errorf("check run branch: %w", err)
	}
	args := []string{"-C", project.Path, "worktree", "add", "-b", branch, path, baseBranch}
	if strings.TrimSpace(existingBranch) == branch {
		args = []string{"-C", project.Path, "worktree", "add", path, branch}
	} else if startCommit != "" {
		// The graph pinned this verified base when its first run started; later runs start from exactly it even if
		// origin has advanced since, so every unit of the graph shares one base.
		if _, err := gitOutput(ctx, "-C", project.Path, "rev-parse", "--verify", "--quiet", startCommit+"^{commit}"); err != nil {
			return baseVerificationError{fmt.Errorf("the pinned graph base %s is not in this checkout", startCommit)}
		}
		args[len(args)-1] = startCommit
	} else if verifiedBase != "" {
		// Branch from the exact verified commit, not the mutable branch name, so the base cannot move in between.
		args[len(args)-1] = verifiedBase
	}
	if _, err := gitOutput(ctx, args...); err != nil {
		return fmt.Errorf("create isolated worktree: %w", err)
	}
	return nil
}

// moveLegacyWorktree moves a run's worktree from where earlier versions kept it, <root>/<project id>/<run id>
// in the old default root inside the home directory or in the current root, to <root>/<run id> on its next
// attempt. Processes an earlier attempt left there are stopped first.
func moveLegacyWorktree(ctx context.Context, legacyRoot, root string, project discoveredProject, runID string, guard []string) error {
	if !validID(project.ID) || !validID(runID) {
		return nil
	}
	target, legacy := filepath.Join(root, runID), ""
	for _, candidateRoot := range []string{root, legacyRoot} {
		candidate := filepath.Join(candidateRoot, project.ID, runID)
		if candidateRoot == "" || candidate == target {
			continue
		}
		if _, err := os.Lstat(candidate); err == nil {
			legacy = candidate
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect the legacy worktree: %w", err)
		}
	}
	if legacy == "" {
		return nil
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("the run has a worktree in both the legacy and the current root")
	}
	owner, err := acquireWorktree(ctx, legacy, guard)
	if err != nil {
		return fmt.Errorf("claim the legacy worktree: %w", err)
	}
	owner.release()
	if err := restoreWorktreeGitLink(ctx, project.Path, legacy); err != nil {
		return err
	}
	// A crashed attempt leaves the worktree locked; the doubled force moves a locked worktree.
	if _, err := gitOutput(ctx, "-C", project.Path, "worktree", "move", "--force", "--force", legacy, target); err != nil {
		return fmt.Errorf("move the legacy worktree: %w", err)
	}
	return removeWorktreeOwnershipFiles(legacy)
}

// staleBaseError refuses a run whose local base is ahead of or diverged from GitHub's default branch: the run would
// build on code other than what the remote holds.
type staleBaseError struct {
	branch, local, remoteBranch, remote string
}

// branchLabelForError caps variable-length branch names before formatting the refusal so neither
// full commit SHA can be pushed past the control plane's bounded error field.
func branchLabelForError(name string) string {
	const maxBytes = 32
	if len(name) <= maxBytes {
		return name
	}
	cut := maxBytes - len("…")
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut] + "…"
}

func (err staleBaseError) Error() string {
	return fmt.Sprintf("local %s %s has commits origin/%s %s does not have; reconcile the checkout, then retry",
		branchLabelForError(err.branch), err.local, branchLabelForError(err.remoteBranch), err.remote)
}

// baseVerificationError reports that the base could not be compared with GitHub, so it is not trusted.
type baseVerificationError struct{ err error }

func (err baseVerificationError) Error() string {
	return "could not verify the base against origin: " + err.err.Error()
}

func (err baseVerificationError) Unwrap() error { return err.err }

// verifyOriginIdentity reports whether origin is configured, and fails closed when a run tied to a GitHub
// repository finds origin missing or pointing at another repository.
func verifyOriginIdentity(ctx context.Context, repository, wantRepository string) (bool, error) {
	configured, err := gitOutput(ctx, "-C", repository, "config", "--get", "remote.origin.url")
	if err != nil {
		if wantRepository != "" {
			return false, baseVerificationError{fmt.Errorf("origin is not configured for %s", wantRepository)}
		}
		return false, nil
	}
	if wantRepository != "" && repositoryLocator(configured) != wantRepository {
		return true, baseVerificationError{fmt.Errorf("origin is not %s", wantRepository)}
	}
	return true, nil
}

// verifyDescendsFromPinnedBase proves a (possibly reused) run worktree's HEAD descends from the graph's pinned base.
func verifyDescendsFromPinnedBase(ctx context.Context, worktree, startCommit string) error {
	if _, err := gitOutput(ctx, "-C", worktree, "merge-base", "--is-ancestor", startCommit, "HEAD"); err != nil {
		return baseVerificationError{fmt.Errorf("the run branch does not descend from the pinned graph base %s", startCommit)}
	}
	return nil
}

// baseVerificationTimeout bounds origin's default-branch lookup and fetch, which run while the checkout is locked.
const baseVerificationTimeout = time.Minute

// verifyBaseMatchesOrigin fetches origin's default branch and requires the local base commit to equal it or be
// strictly behind it (the state a merged pull request leaves, #722), returning origin's commit. No local branch is
// ever moved. A run tied to a GitHub repository fails closed when origin is missing or is another repository. A
// checkout without origin that no repository requires has nothing to compare against and returns no commit.
func verifyBaseMatchesOrigin(ctx context.Context, repository, baseBranch, wantRepository string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, baseVerificationTimeout)
	defer cancel()
	hasOrigin, err := verifyOriginIdentity(ctx, repository, wantRepository)
	if err != nil || !hasOrigin {
		return "", err
	}
	symref, err := gitOutput(ctx, "-C", repository, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", baseVerificationError{fmt.Errorf("read origin's default branch: %w", err)}
	}
	// The first line is "ref: refs/heads/<default>\tHEAD".
	target, _, _ := strings.Cut(strings.SplitN(symref, "\n", 2)[0], "\t")
	remoteBranch, ok := strings.CutPrefix(strings.TrimPrefix(target, "ref: "), "refs/heads/")
	if !ok || remoteBranch == "" {
		return "", baseVerificationError{errors.New("origin did not report a default branch")}
	}
	if _, err := gitOutput(ctx, "-C", repository, "fetch", "--quiet", "--no-tags", "origin",
		"+refs/heads/"+remoteBranch+":refs/remotes/origin/"+remoteBranch); err != nil {
		return "", baseVerificationError{fmt.Errorf("fetch origin/%s: %w", remoteBranch, err)}
	}
	local, err := gitOutput(ctx, "-C", repository, "rev-parse", "--verify", "refs/heads/"+baseBranch+"^{commit}")
	if err != nil {
		return "", baseVerificationError{fmt.Errorf("resolve local %s: %w", baseBranch, err)}
	}
	remote, err := gitOutput(ctx, "-C", repository, "rev-parse", "--verify", "refs/remotes/origin/"+remoteBranch+"^{commit}")
	if err != nil {
		return "", baseVerificationError{fmt.Errorf("resolve origin/%s: %w", remoteBranch, err)}
	}
	local, remote = strings.TrimSpace(local), strings.TrimSpace(remote)
	if _, err := gitOutput(ctx, "-C", repository, "merge-base", local, remote); err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && exitError.ExitCode() == 1 {
			return "", baseVerificationError{fmt.Errorf("local branch %s and origin/%s share no history; check that the product folder is a clone of the configured repository",
				branchLabelForError(baseBranch), branchLabelForError(remoteBranch))}
		}
		return "", baseVerificationError{fmt.Errorf("compare local %s with origin/%s: %w",
			branchLabelForError(baseBranch), branchLabelForError(remoteBranch), err)}
	}
	if local == remote {
		return local, nil
	}
	// #722: a local base strictly behind origin is the state a merged pull request leaves. The run starts from the
	// verified origin commit, never the branch name, so nothing local needs to move and nothing local is touched.
	if _, err := gitOutput(ctx, "-C", repository, "merge-base", "--is-ancestor", local, remote); err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && exitError.ExitCode() == 1 {
			return "", staleBaseError{branch: baseBranch, local: local, remoteBranch: remoteBranch, remote: remote}
		}
		return "", baseVerificationError{fmt.Errorf("compare local %s with origin/%s: %w",
			branchLabelForError(baseBranch), branchLabelForError(remoteBranch), err)}
	}
	return remote, nil
}

func validateGitBranch(ctx context.Context, repository, branch string) error {
	if branch == "" || len(branch) > 255 {
		return errors.New("branch name is invalid")
	}
	if _, err := gitOutput(ctx, "-C", repository, "check-ref-format", "--branch", branch); err != nil {
		return errors.New("branch name is invalid")
	}
	return nil
}

// gitCommand is the only way the worker runs Git. Hooks are disabled: the worker's Git runs outside the
// provider sandbox with the worker's own environment, and a hook can be a script in the worktree
// (husky's core.hooksPath, a pre-commit configuration) that the agent just wrote.
func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...)
}

func gitOutput(ctx context.Context, args ...string) (string, error) {
	output, err := gitCommand(ctx, args...).Output()
	if err != nil {
		return "", err
	}
	return string(output), nil
}

func validID(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 16
}

// lockWorktree marks a worktree as in use with Git's own lock so cleanup never removes the worktree of a
// running attempt. A worker that crashes leaves the lock in place, which keeps that worktree too.
func lockWorktree(repository, worktree string) (unlock func()) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// A crashed earlier attempt leaves the worktree locked; locking again fails harmlessly.
	_, _ = gitOutput(ctx, "-C", repository, "worktree", "lock", "--reason", "zenchron run in progress", worktree)
	return func() {
		unlockCtx, cancelUnlock := context.WithTimeout(context.Background(), time.Minute)
		defer cancelUnlock()
		if _, err := gitOutput(unlockCtx, "-C", repository, "worktree", "unlock", worktree); err != nil {
			log.Printf("unlock worktree for %s: %v", filepath.Base(worktree), err)
		}
	}
}

// ponytail: one lifecycle lock per project serializes setup and cleanup; shard by run if project contention grows.
func lockWorktreeLifecycle(ctx context.Context, root, projectID string) (*os.File, error) {
	if !validID(projectID) {
		return nil, errors.New("invalid worktree project id")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create worktree root: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(root, projectID+".lifecycle.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open worktree lifecycle lock: %w", err)
	}
	ticker := time.NewTicker(ownerPollInterval)
	defer ticker.Stop()
	for {
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return lock, nil
		} else if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return nil, errors.Join(fmt.Errorf("lock worktree lifecycle: %w", err), lock.Close())
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), lock.Close())
		case <-ticker.C:
		}
	}
}

// runWorktrees lists the project's run worktrees in root: <root>/<run id>, and <root>/<project id>/<run id>
// where earlier versions put them.
func runWorktrees(ctx context.Context, root string, project discoveredProject) ([]string, error) {
	listing, err := gitOutput(ctx, "-C", project.Path, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	var worktrees []string
	for _, line := range strings.Split(listing, "\n") {
		path, found := strings.CutPrefix(line, "worktree ")
		if !found || !validID(filepath.Base(path)) {
			continue
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			continue
		}
		if parent == resolvedRoot || parent == filepath.Join(resolvedRoot, project.ID) {
			worktrees = append(worktrees, filepath.Join(parent, filepath.Base(path)))
		}
	}
	return worktrees, nil
}

// cleanupWorktrees removes run worktrees that Git considers safe to remove: not locked by a running or
// crashed attempt and without modified or untracked files. Run branches and their commits are kept.
func cleanupWorktrees(ctx context.Context, root string, projects []discoveredProject) (removed, kept []string, err error) {
	var cleanupErr error
	for _, project := range projects {
		lifecycleLock, lockErr := lockWorktreeLifecycle(ctx, root, project.ID)
		if lockErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("lock worktrees for %s: %w", project.Name, lockErr))
			continue
		}
		worktrees, listErr := runWorktrees(ctx, root, project)
		if listErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("list worktrees for %s: %w", project.Name, listErr))
		}
		for _, path := range worktrees {
			label := project.Name + "/" + filepath.Base(path)
			wasRemoved, removeErr := removeRunWorktree(ctx, project, path)
			if wasRemoved {
				removed = append(removed, label)
			} else {
				kept = append(kept, label)
			}
			if removeErr != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("%s: %w", label, removeErr))
			}
		}
		if closeErr := lifecycleLock.Close(); closeErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close worktree lifecycle lock for %s: %w", project.Name, closeErr))
		}
	}
	if err := removeLeftoverSelfTests(root); err != nil && !errors.Is(err, os.ErrNotExist) {
		cleanupErr = errors.Join(cleanupErr, fmt.Errorf("remove leftover sandbox self-tests: %w", err))
	}
	return removed, kept, cleanupErr
}

// removeRunWorktree removes one worktree unless an attempt holds it or Git refuses because it has changes.
func removeRunWorktree(ctx context.Context, project discoveredProject, path string) (bool, error) {
	ownerLock, err := os.OpenFile(path+".owner", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return false, fmt.Errorf("open ownership lock: %w", err)
	}
	defer ownerLock.Close()
	if err := syscall.Flock(int(ownerLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return false, nil
		}
		return false, fmt.Errorf("lock ownership file: %w", err)
	}
	// The agent could have replaced the .git link; Git must judge the worktree through the checkout's record.
	if err := restoreWorktreeGitLink(ctx, project.Path, path); err != nil {
		return false, err
	}
	if _, err := gitOutput(ctx, "-C", project.Path, "worktree", "remove", path); err != nil {
		return false, nil
	}
	if err := errors.Join(removeWorktreeOwnershipFiles(path), os.RemoveAll(agentGitDirectory(path)),
		os.RemoveAll(runTempDirectory(path))); err != nil {
		return true, fmt.Errorf("remove ownership files: %w", err)
	}
	return true, nil
}

func removeWorktreeOwnershipFiles(worktree string) error {
	var err error
	for _, path := range []string{worktree + ".owner.processes", worktree + ".owner"} {
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove %s: %w", path, removeErr))
		}
	}
	return err
}
