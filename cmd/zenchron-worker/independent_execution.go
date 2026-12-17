package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// ponytail: one fixed bound for the fetch of the exact candidate; the oracle run's own bound comes from the assignment.
const candidateFetchTimeout = 2 * time.Minute

// boundedOutput keeps at most limit bytes and cancels the run the moment more arrives, so a truncated stream is never
// mistaken for a complete one.
type boundedOutput struct {
	limit    int
	data     bytes.Buffer
	overflow bool
	cancel   context.CancelFunc
}

func (output *boundedOutput) Write(data []byte) (int, error) {
	if output.overflow || output.data.Len()+len(data) > output.limit {
		output.overflow = true
		output.cancel()
		return len(data), nil
	}
	return output.data.Write(data)
}

// dispatchIndependentExecution claims one assignment, when this worker is configured to execute them, and runs it in
// the background in a free slot like any run. Whether the control plane accepts the worker as an independent executor
// is decided there; a 403 here only means it has not been enrolled.
func (runner *agentRunner) dispatchIndependentExecution(ctx context.Context, projects []discoveredProject) error {
	if !runner.independentExecution {
		return nil
	}
	select {
	case runner.slots <- struct{}{}:
	default:
		return nil
	}
	command, found, err := claimExecution(ctx, runner.client, runner.baseURL, runner.workerID)
	if err != nil || !found {
		<-runner.slots
		return err
	}
	runner.running.Go(func() {
		defer func() { <-runner.slots }()
		if err := runner.executeIndependent(ctx, command, projects); err != nil {
			log.Printf("independent execution %s: %v", command.ReceiptID, err)
		}
	})
	return nil
}

func claimExecution(ctx context.Context, client *http.Client, baseURL *url.URL, workerID string) (workerapi.ExecutionCommand, bool, error) {
	endpoint := *baseURL
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + fmt.Sprintf(workerapi.ExecutionClaimPath, workerID)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader("{}"))
	if err != nil {
		return workerapi.ExecutionCommand{}, false, fmt.Errorf("create execution claim: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return workerapi.ExecutionCommand{}, false, fmt.Errorf("claim execution: %w", err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNoContent, http.StatusForbidden: // nothing assigned, or this worker is not enrolled as an executor
		return workerapi.ExecutionCommand{}, false, nil
	case http.StatusOK:
	default:
		return workerapi.ExecutionCommand{}, false, fmt.Errorf("execution claim returned HTTP %d", response.StatusCode)
	}
	var command workerapi.ExecutionCommand
	if err := decodeClaimResponse(response.Body, &command); err != nil {
		return workerapi.ExecutionCommand{}, false, fmt.Errorf("decode execution claim: %w", err)
	}
	return command, true, nil
}

// checkExecutionCommand refuses an assignment whose bytes are not the oracle the host froze, or that could write
// outside the checkout, before anything is fetched or run.
func checkExecutionCommand(command workerapi.ExecutionCommand) error {
	oracle := command.Oracle
	switch {
	case !validID(command.ReceiptID):
		return errors.New("the receipt id is invalid")
	case workerapi.OracleDigest(oracle) != command.OracleDigest:
		return errors.New("the oracle bytes do not match the frozen digest")
	case oracle.Runner != "go-test" || !workerapi.SafeOraclePath(oracle.Path):
		return errors.New("the oracle runner or path is not supported")
	case len(oracle.Tests) == 0 || slices.ContainsFunc(oracle.Tests, func(name string) bool { return !workerapi.ValidTestName(name) }):
		return errors.New("the oracle names no valid tests")
	case !workerapi.ValidDeletionCommit(command.Subject.Head) || !workerapi.ValidDeletionCommit(command.Subject.Tree) || command.TimeoutSeconds < 1:
		return errors.New("the candidate subject or timeout is invalid")
	}
	return nil
}

// executeIndependent runs one frozen oracle against the exact candidate and uploads the raw output. It uploads nothing
// when the run cannot be completed (fetch failure, timeout, output over the bound): the expectation stays pending and a
// lease expiry lets another eligible worker try, so an interruption is never reported as a result.
func (runner *agentRunner) executeIndependent(ctx context.Context, command workerapi.ExecutionCommand, projects []discoveredProject) error {
	if err := checkExecutionCommand(command); err != nil {
		return err
	}
	index := slices.IndexFunc(projects, func(project discoveredProject) bool {
		return repositoryLocator(project.Remote) == command.Subject.Repository
	})
	if index < 0 {
		return fmt.Errorf("no checkout of %s is served by this worker", command.Subject.Repository)
	}
	project := projects[index]
	root, err := worktreeRoot()
	if err != nil {
		return fmt.Errorf("prepare the worktree root: %w", err)
	}
	worktree := filepath.Join(root, command.ReceiptID)
	if err := runner.checkoutCandidate(ctx, root, project, worktree, command.Subject); err != nil {
		return err
	}
	defer runner.removeCandidate(project, worktree)
	owner, err := acquireWorktree(ctx, worktree, runner.guard)
	if err != nil {
		return fmt.Errorf("the candidate worktree is in use: %w", err)
	}
	defer owner.release()

	upload, complete, err := runner.runOracle(ctx, owner, project, projects, worktree, command)
	if err != nil || !complete {
		return errors.Join(err, errors.New("the oracle run did not complete; nothing was uploaded"))
	}
	return runner.uploadExecution(ctx, command.ReceiptID, upload)
}

// checkoutCandidate checks out exactly the subject's commit in a detached worktree and refuses anything whose HEAD or
// tree differs from what the host froze.
func (runner *agentRunner) checkoutCandidate(ctx context.Context, root string, project discoveredProject, worktree string, subject workerapi.ExecutionSubject) error {
	lifecycle, err := lockWorktreeLifecycle(ctx, root, project.ID)
	if err != nil {
		return fmt.Errorf("lock the worktree lifecycle: %w", err)
	}
	defer lifecycle.Close()
	runner.checkout.Lock()
	defer runner.checkout.Unlock()
	if _, err := verifyOriginIdentity(ctx, project.Path, subject.Repository); err != nil {
		return err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, candidateFetchTimeout)
	defer cancel()
	if err := gitCommand(fetchCtx, "-C", project.Path, "fetch", "--no-tags", "origin", subject.Head).Run(); err != nil {
		return fmt.Errorf("fetch the candidate commit: %w", err)
	}
	if err := gitCommand(ctx, "-C", project.Path, "worktree", "add", "--detach", "--", worktree, subject.Head).Run(); err != nil {
		return fmt.Errorf("check out the candidate: %w", err)
	}
	head, headErr := gitOutput(ctx, "-C", worktree, "rev-parse", "HEAD")
	tree, treeErr := gitOutput(ctx, "-C", worktree, "rev-parse", "HEAD^{tree}")
	if headErr != nil || treeErr != nil || strings.TrimSpace(head) != subject.Head || strings.TrimSpace(tree) != subject.Tree {
		runner.removeCandidateLocked(project, worktree)
		return errors.New("the checkout is not the candidate the host froze")
	}
	return nil
}

func (runner *agentRunner) removeCandidate(project discoveredProject, worktree string) {
	runner.checkout.Lock()
	defer runner.checkout.Unlock()
	runner.removeCandidateLocked(project, worktree)
}

func (runner *agentRunner) removeCandidateLocked(project discoveredProject, worktree string) {
	if err := gitCommand(context.Background(), "-C", project.Path, "worktree", "remove", "--force", "--", worktree).Run(); err != nil {
		log.Printf("remove candidate worktree %s: %v", worktree, err)
	}
	for _, leftover := range []string{worktree, runTempDirectory(worktree)} {
		if err := os.RemoveAll(leftover); err != nil {
			log.Printf("remove %s: %v", leftover, err)
		}
	}
}

// runOracle writes the frozen oracle into the checkout and runs only its tests. It reports complete=false when the
// output is not a whole run: timed out, over the bound, or interrupted.
func (runner *agentRunner) runOracle(ctx context.Context, owner *worktreeOwner, project discoveredProject, projects []discoveredProject,
	worktree string, command workerapi.ExecutionCommand) (workerapi.ExecutionOutput, bool, error) {
	oracle := command.Oracle
	// The candidate's tree may hold symbolic links, and this process writes with the worker's own privileges: every
	// access below goes through a root that refuses any path leaving the checkout, however a link points.
	checkout, err := os.OpenRoot(worktree)
	if err != nil {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("open the checkout: %w", err)
	}
	defer checkout.Close()
	directory := path.Dir(oracle.Path)
	if err := checkout.MkdirAll(directory, 0o755); err != nil {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("create the oracle directory: %w", err)
	}
	if declaresTestMain(checkout.FS(), directory, oracle.Content) {
		// ponytail: the candidate could decide whether the oracle runs at all, so nothing is run and the result is
		// NOT_TESTED. A TestMain in the oracle's own package is refused until the oracle owner approves one.
		return notTested(command.ReceiptID, oracle.Tests, workerapi.NotTestedTestMain), true, nil
	}
	if err := checkout.WriteFile(oracle.Path, oracle.Content, 0o600); err != nil {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("write the oracle: %w", err)
	}
	workspace := runWorkspace{path: worktree, environment: runner.config.processEnvironment(project.Remote),
		readPaths: runner.config.readPaths(project.Remote), denyPaths: confidentialRoots(projects), tempDir: runTempDirectory(worktree)}
	if err := os.MkdirAll(workspace.tempDir, 0o700); err != nil {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("create the run temporary directory: %w", err)
	}
	sandbox, err := isolatedVerificationPrefix(workspace)
	if err != nil {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("prepare the isolated environment: %w", err)
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(command.TimeoutSeconds)*time.Second)
	defer cancel()
	captured := &boundedOutput{limit: workerapi.MaxExecutionOutputBytes, cancel: cancel}
	pattern := "^(" + strings.Join(quoteAll(oracle.Tests), "|") + ")$"
	arguments := append(slices.Clone(sandbox), "go", "test", "-json", "-count=1", "-run", pattern, "./"+filepath.ToSlash(filepath.Dir(oracle.Path)))
	process := owner.command(runCtx, arguments)
	process.Dir, process.Stdout, process.Stderr = worktree, captured, io.Discard
	process.Env = append(slices.Clone(workspace.environment), "TMPDIR="+workspace.tempDir, "TMP="+workspace.tempDir, "TEMP="+workspace.tempDir)
	if sandbox != nil {
		process.Env = append(process.Env, "GOCACHE="+runGoCache(workspace.tempDir), "GIT_CONFIG_GLOBAL=/dev/null")
	}
	sweep, err := owner.start(process)
	if err != nil {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("start the oracle: %w", err)
	}
	// A failing oracle exits non-zero; that is a result, found in the output, unless the exit contradicts the output.
	waitErr := process.Wait()
	sweep()
	if captured.overflow || runCtx.Err() != nil {
		reason := workerapi.NotTestedTimeout
		if captured.overflow {
			reason = workerapi.NotTestedOutputOverflow
		}
		// ponytail: a timeout or an output overflow is a property of the candidate and oracle, so repeating it would only
		// repeat the cause. It ends in a terminal NOT_TESTED (nothing executed is claimed, none passed), never a pass.
		// The partial output is discarded; the reason is recorded as a label on the receipt. An
		// interrupted worker has a cancelled context, so its upload fails and the expectation stays pending.
		return notTested(command.ReceiptID, oracle.Tests, reason), true, nil
	}
	manifest, err := workerapi.GoTestOutcomes(captured.data.Bytes(), oracle.Tests)
	if err != nil {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("the oracle output is not a whole test run: %w", err)
	}
	if !exitMatchesOutcomes(manifest, waitErr) {
		return workerapi.ExecutionOutput{}, false, fmt.Errorf("the oracle exited non-zero (%w) without a failing test; nothing is uploaded", waitErr)
	}
	return workerapi.ExecutionOutput{Output: captured.data.Bytes(), Manifest: manifest}, true, nil
}

// exitMatchesOutcomes reports whether a non-zero exit of the oracle process is explained by a failed test. The process is
// candidate-controlled, so a stream of passes followed by a non-zero exit is refused rather than uploaded as passed.
// ponytail: a pass-only stream cannot be told from a forged one in a process the candidate controls; the isolation that
// removes this is the frozen-oracle binary outside the candidate package (see work_graph_receipts.go).
func exitMatchesOutcomes(manifest []workerapi.ExecutionTestOutcome, waitErr error) bool {
	if waitErr == nil {
		return true
	}
	return slices.ContainsFunc(manifest, func(outcome workerapi.ExecutionTestOutcome) bool {
		return outcome.Status == workerapi.ExecutionFailed
	})
}

// declaresTestMain reports whether the oracle or any test file already in its package directory defines TestMain,
// which would let the candidate decide whether the oracle runs at all. files is the checkout, confined by its root.
func declaresTestMain(files fs.FS, directory string, oracle []byte) bool {
	if sourceDeclaresTestMain(oracle) {
		return true
	}
	entries, err := fs.ReadDir(files, directory)
	if err != nil {
		return true // an unreadable package cannot be shown to be free of it
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		content, err := fs.ReadFile(files, path.Join(directory, entry.Name()))
		if err != nil || sourceDeclaresTestMain(content) {
			return true
		}
	}
	return false
}

// sourceDeclaresTestMain parses the file, because Go allows white space and comments between the keyword and the name
// (a line pattern misses them). A file that does not parse cannot be shown to be free of a TestMain.
func sourceDeclaresTestMain(source []byte) bool {
	file, err := parser.ParseFile(token.NewFileSet(), "", source, parser.SkipObjectResolution)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(file.Decls, func(declaration ast.Decl) bool {
		function, isFunction := declaration.(*ast.FuncDecl)
		return isFunction && function.Recv == nil && function.Name.Name == "TestMain"
	})
}

func notTested(receiptID string, tests []string, reason string) workerapi.ExecutionOutput {
	return workerapi.ExecutionOutput{Output: workerapi.NotTestedOutput(receiptID, tests), Manifest: skippedManifest(tests), NotTestedReason: reason}
}

func skippedManifest(tests []string) []workerapi.ExecutionTestOutcome {
	manifest := make([]workerapi.ExecutionTestOutcome, len(tests))
	for index, name := range tests {
		manifest[index] = workerapi.ExecutionTestOutcome{ID: name, Status: workerapi.ExecutionSkipped}
	}
	return manifest
}

func quoteAll(names []string) []string {
	quoted := make([]string, len(names))
	for index, name := range names {
		quoted[index] = regexp.QuoteMeta(name)
	}
	return quoted
}

// uploadExecution sends the output. A duplicate (409) means an earlier upload of this run was admitted, which is the
// outcome wanted; anything else is returned and leaves the lease to expire.
func (runner *agentRunner) uploadExecution(ctx context.Context, receiptID string, upload workerapi.ExecutionOutput) error {
	body, err := json.Marshal(upload)
	if err != nil {
		return fmt.Errorf("encode the execution output: %w", err)
	}
	endpoint := *runner.baseURL
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + fmt.Sprintf(workerapi.ExecutionOutputPath, runner.workerID, receiptID)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create the execution upload: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := runner.client.Do(request)
	if err != nil {
		return fmt.Errorf("upload the execution output: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusConflict {
		return fmt.Errorf("execution upload returned HTTP %d", response.StatusCode)
	}
	return nil
}
