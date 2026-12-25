package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// agentRunner owns the local half of a run: worktree, provider process, verification, commit and push.
type agentRunner struct {
	client    *http.Client
	baseURL   *url.URL
	workerID  string
	token     string
	providers map[string]agentProvider
	limits    runLimits
	config    *workerConfig
	// guard is the command prefix that stops provider and verification processes when this worker dies:
	// this binary's own `guard` command. Empty runs them unguarded.
	guard []string
	// push publishes the run branch; nil uses pushAgentBranch. Tests replace this network boundary.
	push func(ctx context.Context, worktree, remote, branch, commitSHA string) error
	// finishRetryDelay overrides the pause between result deliveries; zero uses the default.
	finishRetryDelay time.Duration
	// results is the directory that keeps each finished attempt's result until the control plane settles it (#938).
	results string
	// delivering is shared by runs delivering their own result and exclusive to the redelivery of saved ones.
	delivering sync.RWMutex
	// slots bounds how many runs execute at once; running tracks them so the worker can wait for them.
	slots   chan struct{}
	running sync.WaitGroup
	// checkout serializes the Git commands that change a shared checkout's list of worktrees, which
	// concurrent runs of the same repository would otherwise race on.
	checkout sync.Mutex
}

func (runner *agentRunner) providerStatuses(ctx context.Context) []workerapi.ProviderStatus {
	providers := make([]agentProvider, 0, len(runner.providers))
	for _, provider := range runner.providers {
		// A CLI that is not installed on this worker is not reported at all.
		if cli, isCLI := provider.(*cliProvider); isCLI && cli.path == "" {
			continue
		}
		providers = append(providers, provider)
	}
	statuses := make([]workerapi.ProviderStatus, len(providers))
	var checks sync.WaitGroup
	for i, provider := range providers {
		checks.Add(1)
		go func(index int, provider agentProvider) {
			defer checks.Done()
			statuses[index] = provider.status(ctx)
		}(i, provider)
	}
	checks.Wait()
	slices.SortFunc(statuses, func(a, b workerapi.ProviderStatus) int { return strings.Compare(a.ID, b.ID) })
	return statuses
}

func (runner *agentRunner) canExecute() bool {
	for _, provider := range runner.providers {
		if provider.readyForRuns() {
			return true
		}
	}
	return false
}

// Run claiming is provider-aware on the control plane. Source verification and integration runs
// need no coding provider, so workers must poll even when all local providers are unavailable.
// process claims one run and executes it before returning.
func (runner *agentRunner) process(ctx context.Context, projects []discoveredProject) error {
	command, found, err := runner.claim(ctx)
	if err != nil || !found {
		return err
	}
	return runner.execute(ctx, command, projects)
}

// dispatch claims runs for as long as a slot is free and executes each in its own goroutine, in its own
// worktree. It returns as soon as nothing more can start; wait blocks until the started runs are done.
func (runner *agentRunner) dispatch(ctx context.Context, projects []discoveredProject) error {
	for {
		select {
		case runner.slots <- struct{}{}:
		default:
			return nil
		}
		command, found, err := runner.claim(ctx)
		if err != nil || !found {
			<-runner.slots
			return err
		}
		runner.running.Go(func() {
			defer func() { <-runner.slots }()
			if err := runner.execute(ctx, command, projects); err != nil {
				log.Printf("worker command failed: %v", err)
			}
		})
	}
}

// execute runs one claimed attempt and delivers its result.
func (runner *agentRunner) execute(ctx context.Context, command workerapi.AgentRunCommand, projects []discoveredProject) error {
	result, report := runner.run(ctx, command, projects)
	if !report {
		return fmt.Errorf("agent run %s attempt %d was interrupted; its worktree is kept for the next attempt",
			command.ID, command.Attempts)
	}
	result.Attempts = command.Attempts
	return runner.finish(ctx, command.ID, result)
}

func failedRun(reason, message string) workerapi.AgentRunResult {
	return failed(workerapi.AgentRunResult{}, reason, message)
}

// verifySource checks the project's base branch against origin for plan approval and reports the verified commit.
func (runner *agentRunner) verifySource(ctx context.Context, command workerapi.AgentRunCommand, project discoveredProject) workerapi.AgentRunResult {
	runner.checkout.Lock()
	commit, err := verifyBaseMatchesOrigin(ctx, project.Path, command.BaseBranch, command.Repository)
	runner.checkout.Unlock()
	if err != nil {
		return failedRun(workerapi.TerminationWorkerError, "Source check failed: "+err.Error()+".")
	}
	if commit == "" {
		return failedRun(workerapi.TerminationWorkerError, "Source check failed: the checkout has no origin to verify against.")
	}
	return workerapi.AgentRunResult{Status: "succeeded", BaseCommit: commit, Verification: workerapi.VerificationNotConfigured,
		Output: "Verified " + command.BaseBranch + " at " + commit + " against origin."}
}

// fitRunError keeps a failure message within the control plane's error limit, cutting at a rune boundary, so a
// long message can never make the control plane reject the result and leave the run to expire as a lost lease.
func fitRunError(message string) string {
	if len(message) <= workerapi.MaxRunErrorSize {
		return message
	}
	cut := workerapi.MaxRunErrorSize - len("…")
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut] + "…"
}

// failed marks a result as failed while keeping the evidence already collected in it.
func failed(result workerapi.AgentRunResult, reason, message string) workerapi.AgentRunResult {
	result.Status, result.Error, result.TerminationReason = "failed", fitRunError(message), reason
	return result
}

// run executes one claimed attempt. It reports false when the attempt has nothing to deliver: it was cut short, because
// the worker is stopping or the control plane no longer recognizes the lease, before a provider reported any usage.
func (runner *agentRunner) run(
	ctx context.Context, command workerapi.AgentRunCommand, projects []discoveredProject,
) (workerapi.AgentRunResult, bool) {
	index := slices.IndexFunc(projects, func(project discoveredProject) bool { return project.ID == command.ProjectID })
	if index < 0 {
		return failedRun(workerapi.TerminationWorkerError, "Project checkout is unavailable."), true
	}
	project := projects[index]
	if command.VerifySource {
		return runner.verifySource(ctx, command, project), true
	}
	if command.PublishPullRequest && command.PublishCommit == "" {
		return failedRun(workerapi.TerminationWorkerError, "Pull request publication has no authorized candidate commit."), true
	}
	if command.PublishOnly && !command.PublishPullRequest {
		return failedRun(workerapi.TerminationWorkerError, "A publish-only run must carry an authorized publication request."), true
	}
	if command.PublishBranch != "" && (!command.PublishOnly || !workerapi.IsAgentRunBranch(command.PublishBranch)) {
		return failedRun(workerapi.TerminationWorkerError, "The delivery branch is not a run branch a publication may update."), true
	}
	if command.Branch != workerapi.AgentRunBranch(command.ID) {
		return failedRun(workerapi.TerminationWorkerError, "Run branch is not the branch authorized for this run."), true
	}
	// An integration run combines branches with Git and starts no provider.
	var provider agentProvider
	if len(command.Merge) == 0 {
		if !command.PublishOnly && !modelPattern.MatchString(command.Profile.Model) {
			return failedRun(workerapi.TerminationWorkerError, "The agent profile's model name is not valid for a CLI provider."), true
		}
		if !command.PublishOnly {
			provider = runner.providers[command.Profile.Provider]
			if provider == nil || !provider.readyForRuns() {
				return failedRun(workerapi.TerminationWorkerError, "The agent provider is not ready on this worker."), true
			}
		}
	}
	root, err := worktreeRoot()
	if err != nil {
		return failedRun(workerapi.TerminationWorkerError, "Could not prepare an isolated branch."), true
	}
	worktree := filepath.Join(root, command.ID)
	activeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	reporter := &progressReporter{
		client: runner.client, attempts: command.Attempts, redactor: newRedactor(worktree, runner.token),
		endpoint: agentRunEndpoint(runner.baseURL, runner.workerID, command.ID, "/progress"),
		clock:    attemptClock{now: time.Now},
	}
	stopReporting := reporter.start(ctx, cancel)
	workspace := runWorkspace{path: worktree, environment: runner.config.processEnvironment(project.Remote),
		repositoryEnvironment: runner.config.repositoryEnvironment(project.Remote),
		readPaths:             runner.config.readPaths(project.Remote), denyPaths: confidentialRoots(projects)}
	if provider != nil {
		patterns, err := runIsolationPatterns(root, project.ID, command.ID)
		if err == nil {
			err = validateRunRoot(root, workspace.denyPaths)
		}
		if err != nil {
			stopReporting()
			return failedRun(workerapi.TerminationWorkerError, "Refused to start: "+err.Error()+"."), true
		}
		workspace.denyPatterns = patterns
	}
	result := runner.attempt(activeCtx, command, project, root, workspace, provider, reporter)
	result.Phases = reporter.clock.finish()
	// Read before the last report: a lease found lost only then did not affect the finished attempt.
	interrupted := activeCtx.Err() != nil
	stopReporting()
	cancelled, _ := reporter.state()
	cutShort := result.Status == "" || interrupted && !cancelled && result.Status != "succeeded"
	if !cutShort {
		return result, true
	}
	if result.Usage == nil {
		return result, false
	}
	// #938: a failure caused by the interruption must not settle the run, but the provider was paid. The control plane
	// refuses a cancellation nobody requested and records only its usage.
	log.Printf("agent run %s attempt %d was interrupted; only its usage is reported", command.ID, command.Attempts)
	return cancelledRun(result), true
}

func (runner *agentRunner) attempt(
	ctx context.Context, command workerapi.AgentRunCommand, project discoveredProject, root string,
	workspace runWorkspace, provider agentProvider, reporter *progressReporter,
) workerapi.AgentRunResult {
	reporter.clock.enter(workerapi.PhaseRepositoryPreparation)
	result := workerapi.AgentRunResult{}
	if provider != nil {
		result.ProviderVersion = provider.versionLabel()
	} else if len(command.Merge) > 0 {
		result.ProviderVersion = "git merge"
	}
	worktree := workspace.path
	lifecycleLock, err := lockWorktreeLifecycle(ctx, root, project.ID)
	if cancelled, _ := reporter.state(); cancelled && err != nil {
		return cancelledRun(result)
	}
	if err != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "Could not lock the run worktree lifecycle.")
	}
	runner.checkout.Lock()
	err = moveLegacyWorktree(ctx, legacyWorktreeRoot(), root, project, command.ID, runner.guard)
	if err == nil {
		err = prepareWorktree(ctx, root, project, command.ID, command.Branch, command.BaseBranch, command.StartCommit, command.Repository)
	}
	runner.checkout.Unlock()
	if cancelled, _ := reporter.state(); cancelled && err != nil {
		if closeErr := lifecycleLock.Close(); closeErr != nil {
			log.Printf("agent run %s attempt %d: close worktree lifecycle lock: %v", command.ID, command.Attempts, closeErr)
		}
		return cancelledRun(result)
	}
	if err != nil {
		err = errors.Join(err, lifecycleLock.Close())
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		if stale := (staleBaseError{}); errors.As(err, &stale) {
			return failed(result, workerapi.TerminationWorkerError, "Refused to start: "+stale.Error()+".")
		}
		if unverified := (baseVerificationError{}); errors.As(err, &unverified) {
			return failed(result, workerapi.TerminationWorkerError, "Refused to start: "+unverified.Error()+".")
		}
		return failed(result, workerapi.TerminationWorkerError, "Could not prepare an isolated branch.")
	}
	// No process of this attempt starts before every process of an earlier attempt is gone.
	owner, err := acquireWorktree(ctx, worktree, runner.guard)
	if cancelled, _ := reporter.state(); cancelled && err != nil {
		if closeErr := lifecycleLock.Close(); closeErr != nil {
			log.Printf("agent run %s attempt %d: close worktree lifecycle lock: %v", command.ID, command.Attempts, closeErr)
		}
		return cancelledRun(result)
	}
	if err != nil {
		err = errors.Join(err, lifecycleLock.Close())
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "The run worktree is still in use by an earlier attempt's processes.")
	}
	if err := lifecycleLock.Close(); err != nil {
		owner.release()
		log.Printf("agent run %s attempt %d: close worktree lifecycle lock: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "Could not release the run worktree lifecycle lock.")
	}
	defer owner.release()
	runner.checkout.Lock()
	unlock := lockWorktree(project.Path, worktree)
	runner.checkout.Unlock()
	defer func() {
		runner.checkout.Lock()
		defer runner.checkout.Unlock()
		unlock()
	}()
	if command.PublishPullRequest && command.Attempts > 1 {
		reconcileCtx, cancelReconcile := context.WithTimeout(ctx, runner.limits.gitStage)
		defer cancelReconcile()
		if err := validateAgentRunRemote(reconcileCtx, worktree, project.Remote, command.Branch); err != nil {
			return failed(result, workerapi.TerminationWorkerError, "Could not validate the run branch's GitHub remote.")
		}
		if !command.PublishOnly {
			if err := reconcileRunBranch(reconcileCtx, worktree, command.Branch, command.ID, command.Attempts); err != nil {
				return failed(result, workerapi.TerminationWorkerError, "Could not reconcile the run branch with its published commit.")
			}
		}
	}
	workspace.owner = owner
	// The run's own temporary directory, for the provider's sandbox and for verification alike.
	workspace.tempDir = runTempDirectory(worktree)
	if err := errors.Join(os.RemoveAll(workspace.tempDir), os.Mkdir(workspace.tempDir, 0o700)); err != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "Could not prepare the run's temporary directory.")
	}
	defer os.RemoveAll(workspace.tempDir)
	if owner.tookOver {
		reporter.emit("status", "Stopped processes left in the worktree by an earlier attempt.")
	}
	if command.StartCommit != "" {
		// A reused worktree (a retry) must still descend from the pinned base before it may report it.
		if err := verifyDescendsFromPinnedBase(ctx, worktree, command.StartCommit); err != nil {
			return failed(result, workerapi.TerminationWorkerError, "Refused to start: the run branch does not descend from the graph's pinned base "+command.StartCommit+".")
		}
		result.BaseCommit = command.StartCommit
	} else if base, err := runBaseCommit(ctx, worktree, command.BaseBranch); err == nil {
		result.BaseCommit = base
	}
	reporter.emit("status", fmt.Sprintf("Isolated worktree ready on %s from %s", command.Branch, command.BaseBranch))
	// Integration and publication verify too: a VM verification installs from this offline cache, so every run kind
	// prepares it, not only a producer (#887).
	npmCache := filepath.Join(npmCacheRoot(root), project.ID)
	// The cache root sits beside the worktrees root, which may be in a directory other users can write.
	for _, directory := range []string{npmCacheRoot(root), npmCache} {
		if err := ensurePrivateDirectory(directory); err != nil {
			log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
			return failed(result, workerapi.TerminationWorkerError, "Refused to start: "+reporter.redactor.clean(err.Error())+".")
		}
	}
	if err := prepareOfflineNpmCache(ctx, project.Path, cmp.Or(result.BaseCommit, command.BaseBranch), npmCache,
		runner.config.hasVerificationVM(project.Remote)); err != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "Refused to start: "+reporter.redactor.clean(err.Error())+".")
	}
	workspace.agentEnvironment = agentEnvironment(worktree, npmCache)
	if command.PublishOnly {
		gitCtx, cancelGit := context.WithTimeout(context.WithoutCancel(ctx), runner.limits.gitStage)
		defer cancelGit()
		reporter.clock.enter(workerapi.PhasePublication)
		return runner.publishCandidate(ctx, gitCtx, command, project, workspace, result, reporter)
	}
	if len(command.Merge) > 0 {
		reporter.clock.enter(workerapi.PhaseIntegration)
		return runner.integrate(ctx, command, project, workspace, result, reporter)
	}
	if len(command.BuildOn) > 0 && !runner.buildOnUpstream(ctx, worktree, command.BuildOn, &result, reporter) {
		return result
	}
	if command.AdmitCommit != "" {
		conflicts, applied, err := admitCandidate(ctx, worktree, result.BaseCommit, command.AdmitCommit, command.Attempts == 1)
		switch {
		case errors.Is(err, errCandidateMissing):
			return failed(result, workerapi.TerminationWorkerError, "The admitted candidate "+command.AdmitCommit+
				" is not in this worker's checkout; it was made elsewhere or its branch was removed.")
		case err != nil:
			log.Printf("agent run %s attempt %d: admit %s: %v", command.ID, command.Attempts, command.AdmitCommit, err)
			return failed(result, workerapi.TerminationWorkerError, "Could not apply the admitted candidate "+command.AdmitCommit+".")
		case !applied:
			reporter.emit("status", "The admitted candidate is already in this worktree from an earlier attempt")
		case len(conflicts) > 0:
			reporter.emit("status", "Applied the admitted candidate; conflicts to resolve in "+strings.Join(conflicts, ", "))
		default:
			reporter.emit("status", "Applied the admitted candidate "+command.AdmitCommit)
		}
	}

	// The sandbox does not let the agent read the operator's checkout, where the worktree's Git metadata lives.
	if err := prepareAgentGitDirectory(ctx, project.Path, worktree, command.Branch, command.BaseBranch); err != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "Could not prepare the agent's Git directory.")
	}
	defer os.RemoveAll(agentGitDirectory(worktree))
	workspace.readPaths = append(workspace.readPaths, agentGitDirectory(worktree), npmCache)
	if cached, _ := filepath.Glob(filepath.Join(npmCache, ".zenchron-cached-*")); len(cached) > 0 && nodeInsideConfidentialLocation(workspace.denyPaths) {
		reporter.emit("status", "Node.js is installed inside a confidential location such as the home directory; "+
			"sandboxed commands cannot run npm until it is installed elsewhere.")
	}
	runCtx, cancelRun := context.WithTimeout(ctx, runner.limits.wallClock)
	reporter.clock.enter(workerapi.PhaseProviderExecution)
	execution, runErr := provider.execute(runCtx, command, workspace, runner.limits, reporter.emit)
	cancelRun()
	reporter.clock.enter(workerapi.PhaseCandidateCommit)
	result.Usage, result.TerminationReason = execution.usage, execution.reason

	// Git bookkeeping must still run after cancellation or a timeout, so it gets its own deadline that
	// starts only once the provider has stopped.
	gitCtx, cancelGit := context.WithTimeout(context.WithoutCancel(ctx), runner.limits.gitStage)
	defer cancelGit()
	if err := restoreWorktreeGitLink(gitCtx, project.Path, worktree); err != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "Could not restore the worktree's Git link after the provider.")
	}
	// The verified base, not the base branch name: a local base left behind origin (#722) would otherwise put every
	// commit merged since into this run's diff.
	diff, truncated, diffErr := collectAgentRunDiff(gitCtx, worktree, cmp.Or(result.BaseCommit, command.BaseBranch))
	if diffErr == nil {
		result.Diff, result.DiffTruncated = &diff, truncated
	}
	if cancelled, _ := reporter.state(); cancelled {
		return cancelledRun(result)
	}
	if diffErr != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not collect the isolated branch diff.")
	}
	if runErr != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, reporter.redactor.clean(runErr.Error()))
		reporter.emit("error", runErr.Error())
		if reported := (providerFailure{}); errors.As(runErr, &reported) {
			if !reported.unavailableUntil.IsZero() {
				provider.holdUnavailable(reported.unavailableUntil, reporter.redactor.clean(reported.message))
			}
			return failed(result, execution.reason, "The provider reported: "+reporter.redactor.clean(reported.message))
		}
		return failed(result, execution.reason, executionFailureMessage(execution.reason))
	}
	result.Output = truncateText(reporter.redactor.clean(execution.output), maxAgentRunOutputSize)
	result.Result = typedResult(reporter.redactor.clean(execution.output))
	// #54: a provider run whose profile may not write code (planners, reviewers, modelers) must leave the workspace
	// unchanged. The provider sandbox is the first line; this is the runtime's own check, so a provider that ignores its
	// non-mutating mode yields a failed run instead of a candidate that could be verified or pushed.
	if !canWrite(command) {
		dirty, err := gitOutput(gitCtx, "-C", workspace.path, "status", "--porcelain", "--untracked-files=all")
		if err != nil || dirty != "" {
			return failed(result, workerapi.TerminationWorkerError,
				"This run may not change files, but the workspace changed; its changes were not accepted.")
		}
	}
	return runner.deliver(ctx, gitCtx, command, project, workspace, result, reporter)
}

func (runner *agentRunner) publishCandidate(
	ctx, gitCtx context.Context, command workerapi.AgentRunCommand, project discoveredProject,
	workspace runWorkspace, result workerapi.AgentRunResult, reporter *progressReporter,
) (output workerapi.AgentRunResult) {
	output = result
	result.CommitSHA = command.PublishCommit
	candidateCheckout := false
	defer func() {
		if !candidateCheckout {
			return
		}
		// Verification may have run and redirected the .git link; the checkout must go through the checkout's record.
		if restoreWorktreeGitLink(gitCtx, project.Path, workspace.path) != nil ||
			gitCommand(gitCtx, "-C", workspace.path, "checkout", command.Branch).Run() != nil {
			output = failed(output, workerapi.TerminationWorkerError,
				"Could not restore the run branch after checking the authorized candidate.")
		}
	}()
	head, err := gitOutput(gitCtx, "-C", workspace.path, "rev-parse", "HEAD")
	if err != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not read the authorized candidate checkout.")
	}
	dirty, statusErr := gitOutput(gitCtx, "-C", workspace.path, "status", "--porcelain")
	if statusErr != nil || dirty != "" {
		return failed(result, workerapi.TerminationWorkerError, "The worktree is not clean for the exact authorized candidate.")
	}
	if strings.TrimSpace(head) != command.PublishCommit {
		if gitCommand(gitCtx, "-C", workspace.path, "checkout", "--detach", command.PublishCommit).Run() != nil {
			return failed(result, workerapi.TerminationWorkerError, "The worktree cannot safely check out the exact authorized candidate.")
		}
		candidateCheckout = true
		head, err = gitOutput(gitCtx, "-C", workspace.path, "rev-parse", "HEAD")
		if err != nil || strings.TrimSpace(head) != command.PublishCommit {
			return failed(result, workerapi.TerminationWorkerError, "The worktree does not match the exact authorized candidate.")
		}
	}
	tree, err := gitOutput(gitCtx, "-C", workspace.path, "rev-parse", "--verify", result.CommitSHA+"^{tree}")
	if err != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not read the authorized candidate tree.")
	}
	result.CommitTreeSHA = strings.TrimSpace(tree)
	reporter.clock.enter(workerapi.PhaseVerification)
	// Only verification that ran has an environment to report (#873).
	result.Verification, result.VerificationEnvironment, err = runner.verify(ctx, project.Path, project.Remote,
		result.CommitSHA, command, workspace, runner.limits.verification, reporter.emit)
	if err != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "The isolated verification environment is unavailable or could not be prepared.")
	}
	if result.Verification == workerapi.VerificationFailed {
		return failed(result, workerapi.TerminationVerification, "Verification failed; the authorized candidate was not pushed.")
	}
	reporter.clock.enter(workerapi.PhasePublication)
	if _, leaseLost := reporter.state(); leaseLost || ctx.Err() != nil {
		return result
	}
	checkCtx, cancelCheck := context.WithTimeout(ctx, runner.limits.gitStage)
	defer cancelCheck()
	// Verification ran repository code outside the sandbox; the checks and the push must read the checkout's configuration.
	if err := restoreWorktreeGitLink(checkCtx, project.Path, workspace.path); err != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not restore the worktree's Git link after verification.")
	}
	dirty, statusErr = gitOutput(checkCtx, "-C", workspace.path, "status", "--porcelain")
	diffErr := gitCommand(checkCtx, "-C", workspace.path, "diff", "--quiet", command.PublishCommit).Run()
	if statusErr != nil || dirty != "" || diffErr != nil {
		return failed(result, workerapi.TerminationWorkerError,
			"Could not confirm the worktree still matches the authorized candidate after verification.")
	}
	if candidateCheckout {
		if err := gitCommand(checkCtx, "-C", workspace.path, "checkout", command.Branch).Run(); err != nil {
			candidateCheckout = false
			return failed(result, workerapi.TerminationWorkerError,
				"Could not restore the run branch after verifying the authorized candidate.")
		}
		candidateCheckout = false
	}
	push := runner.push
	if push == nil {
		push = pushAgentBranch
	}
	pushCtx, cancelPush := context.WithTimeout(context.WithoutCancel(ctx), runner.limits.gitStage)
	defer cancelPush()
	// #988: a remediation round updates its pull request's branch. The push is never forced, so GitHub accepts it only
	// as a fast-forward of what the pull request shows; a branch changed outside Zenchron refuses it.
	if err := push(pushCtx, workspace.path, project.Remote, cmp.Or(command.PublishBranch, command.Branch), result.CommitSHA); err != nil {
		result.BranchPushFailed = true
		reporter.emit("error", "Git could not push the authorized candidate.")
	} else {
		result.BranchPushed = true
		reporter.emit("status", "Pushed the authorized candidate.")
	}
	result.Status = "succeeded"
	result.TerminationReason = workerapi.TerminationCompleted
	return result
}

// deliver turns a finished execution into a candidate: commit, verify, and push the run branch.
// Verification that fails keeps the commit local; nothing unverified is published.
func (runner *agentRunner) deliver(
	ctx, gitCtx context.Context, command workerapi.AgentRunCommand, project discoveredProject, workspace runWorkspace,
	result workerapi.AgentRunResult, reporter *progressReporter,
) workerapi.AgentRunResult {
	var err error
	worktree := workspace.path
	// Nothing the agent started may run now, but the link is checked again right before the worker's Git commits.
	if err := restoreWorktreeGitLink(gitCtx, project.Path, worktree); err != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not restore the worktree's Git link before committing.")
	}
	result.CommitSHA, err = commitAgentRunChanges(gitCtx, worktree, cmp.Or(result.BaseCommit, command.BaseBranch), command.ID, command.Attempts)
	if err != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not commit isolated branch changes.")
	}
	if result.CommitSHA == "" {
		reporter.emit("status", "The agent finished without changing any files.")
		result.Status = "succeeded"
		return result
	}
	result.CommitTreeSHA, err = gitOutput(gitCtx, "-C", worktree, "rev-parse", "--verify", result.CommitSHA+"^{tree}")
	if err != nil {
		return failed(result, workerapi.TerminationWorkerError, "Could not read the committed candidate tree.")
	}
	result.CommitTreeSHA = strings.TrimSpace(result.CommitTreeSHA)
	reporter.emit("status", "Committed "+result.CommitSHA[:12]+" on the run branch.")
	reporter.clock.enter(workerapi.PhaseVerification)
	// Only verification that ran has an environment to report (#873).
	result.Verification, result.VerificationEnvironment, err = runner.verify(ctx, project.Path, project.Remote,
		result.CommitSHA, command, workspace, runner.limits.verification, reporter.emit)
	if err != nil {
		log.Printf("agent run %s attempt %d: %v", command.ID, command.Attempts, err)
		return failed(result, workerapi.TerminationWorkerError, "The isolated verification environment is unavailable or could not be prepared.")
	}
	if cancelled, _ := reporter.state(); cancelled {
		return cancelledRun(result)
	}
	if result.Verification == workerapi.VerificationFailed {
		return failed(result, workerapi.TerminationVerification, "Verification failed; the changes are committed on the isolated branch.")
	}
	if _, leaseLost := reporter.state(); leaseLost || ctx.Err() != nil {
		// This attempt no longer owns the run; the commit stays local for the attempt that does.
		return result
	}
	if command.PublishCommit != "" && result.CommitSHA != command.PublishCommit {
		// The worktree no longer reproduces the reviewed candidate; nothing unreviewed is published.
		return failed(result, workerapi.TerminationWorkerError, "The commit differs from the reviewed candidate; nothing was pushed.")
	}
	if command.PublishPullRequest {
		reporter.clock.enter(workerapi.PhasePublication)
		push := runner.push
		if push == nil {
			push = pushAgentBranch
		}
		pushCtx, cancelPush := context.WithTimeout(context.WithoutCancel(ctx), runner.limits.gitStage)
		defer cancelPush()
		// Verification ran repository code outside the sandbox; the push must read the checkout's configuration.
		if err := restoreWorktreeGitLink(pushCtx, project.Path, worktree); err != nil {
			return failed(result, workerapi.TerminationWorkerError, "Could not restore the worktree's Git link before pushing.")
		}
		if err := push(pushCtx, worktree, project.Remote, command.Branch, result.CommitSHA); err != nil {
			result.BranchPushFailed = true
			reporter.emit("error", "Git could not push the run branch.")
		} else {
			result.BranchPushed = true
			reporter.emit("status", "Pushed the run branch to origin.")
		}
	}
	result.Status = "succeeded"
	return result
}

func cancelledRun(result workerapi.AgentRunResult) workerapi.AgentRunResult {
	result.Status, result.Error, result.TerminationReason = "cancelled", "Cancelled from dashboard.", workerapi.TerminationCancelled
	if result.Diff == nil {
		result.Error = "Cancelled; partial diff could not be captured."
	}
	result.Output, result.BranchPushed, result.BranchPushFailed = "", false, false
	return result
}

func executionFailureMessage(reason string) string {
	switch reason {
	case workerapi.TerminationWallClock:
		return "The run exceeded its wall-clock limit; partial changes are kept in the worktree."
	case workerapi.TerminationInactivity:
		return "The agent produced no activity within the inactivity limit; partial changes are kept."
	case workerapi.TerminationToolTimeout:
		return "A tool started by the agent exceeded the tool-activity limit; partial changes are kept."
	default:
		return "Agent runtime failed; inspect the run events and worker logs."
	}
}

const (
	finishAttempts   = 4
	finishRetryDelay = 3 * time.Second
)

// finish saves the result, so an outage or a restart cannot lose work already paid for (#938), then delivers it. What
// the bounded retries cannot deliver stays saved for claim.
func (runner *agentRunner) finish(ctx context.Context, runID string, result workerapi.AgentRunResult) error {
	body, err := encodeAgentRunResult(result)
	if err != nil {
		return fmt.Errorf("encode agent run result: %w", err)
	}
	saved := savedResult{runID: runID, path: filepath.Join(runner.results, fmt.Sprintf("%s-%d.json", runID, result.Attempts))}
	if err := writePrivateFile(saved.path, body); err != nil {
		log.Printf("could not save the result of agent run %s; it is delivered only while this worker runs: %v", runID, err)
	}
	runner.delivering.RLock()
	defer runner.delivering.RUnlock()
	for attempt := 1; ; attempt++ {
		settled, err := runner.sendResult(ctx, saved, body)
		if settled {
			return err
		}
		if attempt == finishAttempts {
			return fmt.Errorf("send agent run result: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("send agent run result: %w", err)
		case <-time.After(runner.finishDelay()):
		}
	}
}

func encodeAgentRunResult(result workerapi.AgentRunResult) ([]byte, error) {
	encode := func(result workerapi.AgentRunResult) ([]byte, error) {
		var body bytes.Buffer
		encoder := json.NewEncoder(&body)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(result); err != nil {
			return nil, err
		}
		return bytes.TrimSuffix(body.Bytes(), []byte{'\n'}), nil
	}
	body, err := encode(result)
	if err != nil || len(body) <= workerapi.MaxJSONRequestBodySize {
		return body, err
	}
	if result.Diff == nil {
		return nil, fmt.Errorf("encoded agent run result exceeds %d bytes", workerapi.MaxJSONRequestBodySize)
	}

	diff := []rune(*result.Diff)
	low, high := 0, len(diff)
	var bounded []byte
	for low <= high {
		middle := low + (high-low)/2
		truncated := string(diff[:middle])
		candidate := result
		candidate.Diff, candidate.DiffTruncated = &truncated, true
		encoded, err := encode(candidate)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= workerapi.MaxJSONRequestBodySize {
			bounded, low = encoded, middle+1
			continue
		}
		high = middle - 1
	}
	if bounded == nil {
		return nil, fmt.Errorf("agent run result exceeds %d bytes without its diff", workerapi.MaxJSONRequestBodySize)
	}
	return bounded, nil
}

func (runner *agentRunner) finishDelay() time.Duration {
	if runner.finishRetryDelay > 0 {
		return runner.finishRetryDelay
	}
	return finishRetryDelay
}

func putJSON(ctx context.Context, client *http.Client, endpoint string, body []byte) (int, string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, "", err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 1024))
	if err != nil {
		return response.StatusCode, "", err
	}
	return response.StatusCode, string(responseBody), nil
}

// runBaseCommit reports the commit a run branched from. For the product base, which verifyBaseMatchesOrigin just
// fetched, origin's tracking branch is preferred: a run on a local base that is only behind origin starts from
// origin's verified commit (#722), and the stale local branch would name an older one. A stacked run on another
// run's branch uses that branch, which origin's copy may lag.
// ponytail: assumes the product base has origin's default branch name, as verification compares; have
// prepareWorktree return its verified commit if a product ever bases on a non-default branch.
func runBaseCommit(ctx context.Context, worktree, baseBranch string) (string, error) {
	if !strings.HasPrefix(baseBranch, workerapi.AgentRunBranch("")) {
		if base, err := gitOutput(ctx, "-C", worktree, "merge-base", "refs/remotes/origin/"+baseBranch, "HEAD"); err == nil {
			return strings.TrimSpace(base), nil
		}
	}
	base, err := gitOutput(ctx, "-C", worktree, "merge-base", baseBranch, "HEAD")
	return strings.TrimSpace(base), err
}
