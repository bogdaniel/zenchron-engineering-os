package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	// mutationJournalSuffix names the file beside a worktree that records the file a running mutant replaced, so a
	// worker that stopped mid-mutant restores it before the worktree is used again.
	mutationJournalSuffix = ".mutation"
	maxMutationSourceSize = 1 << 20
	minMutantTimeout      = time.Minute
)

var generatedGoFile = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`)

// mutationGuard proves that a risky candidate's verification detects a seeded fault (#1024): it inverts up to
// workerapi.MaxGuardMutants changed if guards, one at a time, and reruns the host verify commands on each.
type mutationGuard struct {
	mode, commit string
	change       candidateChange
	domains      []workerapi.RiskDomain
	// enter, when set, starts the attempt's mutation guard phase (#276) once mutants run.
	enter func(phase string)
}

// mutationSite is one if condition whose source overlaps a changed line of the candidate.
type mutationSite struct {
	file       string
	line       int
	start, end int
	source     []byte
	// risky sites are in a file a domain other than unknown names; errorCheck sites only test err against nil, whose
	// inversion fails almost any test and so proves little.
	risky, errorCheck bool
}

// record is the guard's evidence for its commit.
func (guard *mutationGuard) record(outcome, reason string, mutants []workerapi.GuardMutant) *workerapi.RiskVerification {
	return &workerapi.RiskVerification{Commit: guard.commit, Domains: guard.domains, Guard: outcome,
		Reason: truncateText(reason, 300), Mutants: mutants}
}

// skipped is the evidence when the guard does not run on a candidate whose verification ended with status: the mode
// is off, no domain applies, or there was no passing verification to compare a mutant against.
func (guard *mutationGuard) skipped(status string) *workerapi.RiskVerification {
	switch {
	case guard == nil:
		return nil
	case guard.mode == workerapi.MutationGuardOff:
		return guard.record(workerapi.GuardNotSelected, "The mutation guard is off in the verification policy.", nil)
	case len(guard.domains) == 0:
		return guard.record(workerapi.GuardNotSelected, "No risk domain applies to the change.", nil)
	case status == workerapi.VerificationNotConfigured:
		return guard.record(workerapi.GuardUnsupported,
			"No verify commands are configured for the repository, so nothing could detect a mutant.", nil)
	}
	return guard.record(workerapi.GuardNotSelected, "Verification did not pass, so no mutant was run.", nil)
}

// verify runs the guard after the candidate's own verification passed in host, which took baseline. Under the
// required mode a guard that did not kill every mutant fails verification.
func (guard *mutationGuard) verify(ctx context.Context, host runWorkspace, split verificationSplit, baseline,
	timeout time.Duration, emit func(kind, message string),
) (string, *workerapi.RiskVerification, error) {
	if guard == nil {
		return workerapi.VerificationPassed, nil, nil
	}
	if guard.mode == workerapi.MutationGuardOff || len(guard.domains) == 0 {
		return workerapi.VerificationPassed, guard.skipped(workerapi.VerificationPassed), nil
	}
	if len(split.host) == 0 {
		risk := guard.record(workerapi.GuardUnsupported,
			"Only isolated VM verify groups are configured; the guard reruns host verify groups only.", nil)
		return guard.decide(risk, emit), risk, nil
	}
	sites, rewritten, err := guard.sites(ctx, host.path)
	if err != nil {
		return "", nil, err
	}
	if rewritten != "" {
		risk := guard.record(workerapi.GuardUnsupported, "Verification changed "+rewritten+
			" from the commit, so no mutant of it would test the commit.", nil)
		return guard.decide(risk, emit), risk, nil
	}
	if len(sites) == 0 {
		risk := guard.record(workerapi.GuardUnsupported,
			"The change has no if guard on a changed line of non-test, non-generated Go code to invert.", nil)
		return guard.decide(risk, emit), risk, nil
	}
	if guard.enter != nil {
		guard.enter(workerapi.PhaseMutationGuard)
	}
	mutants, err := guard.runMutants(ctx, host, split.host, sites, baseline, timeout, emit)
	if err != nil {
		return "", nil, err
	}
	risk := guard.outcome(mutants, len(sites), len(split.vm) > 0)
	return guard.decide(risk, emit), risk, nil
}

// decide is the verification status a guard outcome leaves.
func (guard *mutationGuard) decide(risk *workerapi.RiskVerification, emit func(kind, message string)) string {
	emit("verification", "Mutation guard ("+guard.mode+"): "+risk.Guard+". "+risk.Reason)
	if guard.mode == workerapi.MutationGuardRequired &&
		(risk.Guard == workerapi.GuardSurvived || risk.Guard == workerapi.GuardUnsupported) {
		return workerapi.VerificationFailed
	}
	return workerapi.VerificationPassed
}

// outcome judges the mutants that ran. A survivor is conclusive only when the host groups are the whole verification:
// a VM group never saw the mutant. A mutant that ran out of time, or one the budget never reached, is inconclusive.
func (guard *mutationGuard) outcome(mutants []workerapi.GuardMutant, sites int, vmGroups bool) *workerapi.RiskVerification {
	survivor := slices.IndexFunc(mutants, func(mutant workerapi.GuardMutant) bool { return !mutant.Killed && !mutant.TimedOut })
	killed := 0
	for _, mutant := range mutants {
		if mutant.Killed {
			killed++
		}
	}
	switch {
	case survivor >= 0 && !vmGroups:
		return guard.record(workerapi.GuardSurvived, fmt.Sprintf("Verification passed with the if guard at %s:%d inverted.",
			mutants[survivor].File, mutants[survivor].Line), mutants)
	case survivor >= 0:
		return guard.record(workerapi.GuardUnsupported, fmt.Sprintf("The host verify groups missed the inverted if guard "+
			"at %s:%d; the VM groups never ran it.", mutants[survivor].File, mutants[survivor].Line), mutants)
	case killed == sites:
		return guard.record(workerapi.GuardKilled, fmt.Sprintf("Verification detected %d of %d inverted if guards.",
			killed, sites), mutants)
	}
	return guard.record(workerapi.GuardUnsupported, fmt.Sprintf("Verification detected %d of %d inverted if guards; the "+
		"rest ran out of time.", killed, sites), mutants)
}

// sites are the if conditions that overlap a changed line of a regular, non-test, non-generated Go file of
// the candidate whose path a record can carry: sites in files a risk domain names first, guards that only test err
// last. A site file whose bytes on disk are no longer the commit's is returned as rewritten, with no sites.
func (guard *mutationGuard) sites(ctx context.Context, worktree string) ([]mutationSite, string, error) {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return nil, "", fmt.Errorf("open the worktree for the mutation guard: %w", err)
	}
	defer root.Close()
	var sites []mutationSite
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for name := range guard.change.hunks {
			if !yield(name) {
				return
			}
		}
	}) {
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || !workerapi.ValidRiskPath(name) {
			continue
		}
		source, readable := readRegularFile(root, name)
		if !readable || generatedGoFile.Match(source) {
			continue
		}
		committed, err := committedSource(ctx, worktree, guard.commit, name, source)
		if err != nil {
			return nil, "", err
		}
		if !committed {
			return nil, name, nil
		}
		risky := slices.ContainsFunc(workerapi.ClassifyChange([]string{name}, guard.change.goLines),
			func(domain workerapi.RiskDomain) bool { return domain.Name != workerapi.RiskUnknown })
		sites = append(sites, ifSites(name, source, guard.change.hunks[name], risky)...)
	}
	slices.SortStableFunc(sites, func(a, b mutationSite) int {
		return cmp.Or(compareTrueFirst(a.risky, b.risky), compareTrueFirst(!a.errorCheck, !b.errorCheck))
	})
	return sites[:min(len(sites), workerapi.MaxGuardMutants)], "", nil
}

// committedSource reports whether source is exactly the blob commit holds at name, comparing object IDs so a large
// committed blob is never read.
func committedSource(ctx context.Context, worktree, commit, name string, source []byte) (bool, error) {
	blob, err := gitOutput(ctx, "-C", worktree, "rev-parse", "--verify", "--quiet", commit+":"+name)
	if err != nil {
		if ctx.Err() != nil {
			return false, fmt.Errorf("the mutation guard stopped: %w", ctx.Err())
		}
		return false, nil // the commit has no such file, so these bytes are not the commit's
	}
	hash := gitCommand(ctx, "-C", worktree, "hash-object", "--stdin")
	hash.Stdin = bytes.NewReader(source)
	disk, err := hash.Output()
	if err != nil {
		return false, fmt.Errorf("hash %s for the mutation guard: %w", name, err)
	}
	return strings.TrimSpace(string(disk)) == strings.TrimSpace(blob), nil
}

func compareTrueFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// readRegularFile reads a regular file inside root; a symbolic link, a directory or an oversized file is not a site.
func readRegularFile(root *os.Root, name string) ([]byte, bool) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxMutationSourceSize {
		return nil, false
	}
	source, err := root.ReadFile(name)
	return source, err == nil
}

func ifSites(name string, source []byte, hunks []lineRange, risky bool) []mutationSite {
	files := token.NewFileSet()
	parsed, err := parser.ParseFile(files, name, source, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	var sites []mutationSite
	ast.Inspect(parsed, func(node ast.Node) bool {
		statement, isIf := node.(*ast.IfStmt)
		if !isIf {
			return true
		}
		start, end := files.Position(statement.Cond.Pos()), files.Position(statement.Cond.End())
		if slices.ContainsFunc(hunks, func(hunk lineRange) bool {
			return hunk.first <= end.Line && start.Line <= hunk.last
		}) {
			sites = append(sites, mutationSite{file: name, line: start.Line, start: start.Offset, end: end.Offset,
				source: source, risky: risky, errorCheck: comparesErrorWithNil(statement.Cond)})
		}
		return true
	})
	return sites
}

func comparesErrorWithNil(condition ast.Expr) bool {
	binary, isBinary := condition.(*ast.BinaryExpr)
	if !isBinary || binary.Op != token.NEQ && binary.Op != token.EQL {
		return false
	}
	left, isLeft := binary.X.(*ast.Ident)
	right, isRight := binary.Y.(*ast.Ident)
	return isLeft && isRight && left.Name == "err" && right.Name == "nil"
}

// runMutants runs each site's mutant within one shared budget of timeout. Each mutant gets twice the candidate's own
// verification time, at least a minute, and never more than what is left.
// ponytail: timing-based kill bound, and any failing verify command counts as a kill (a lint-only kill is weak); tag
// test groups in worker.json if that misleads.
func (guard *mutationGuard) runMutants(ctx context.Context, host runWorkspace, commands [][]string, sites []mutationSite,
	baseline, timeout time.Duration, emit func(kind, message string),
) ([]workerapi.GuardMutant, error) {
	root, err := os.OpenRoot(host.path)
	if err != nil {
		return nil, fmt.Errorf("open the worktree for the mutation guard: %w", err)
	}
	defer root.Close()
	deadline := time.Now().Add(timeout)
	var mutants []workerapi.GuardMutant
	for _, site := range sites {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		limit := min(max(2*baseline, minMutantTimeout), remaining)
		mutant, err := guard.runMutant(ctx, root, host, commands, site, limit)
		if err != nil {
			return nil, err
		}
		verdict := map[bool]string{true: "killed", false: "survived"}[mutant.Killed]
		if mutant.TimedOut {
			verdict = "inconclusive: verification ran out of time"
		}
		emit("verification", fmt.Sprintf("Mutation guard: inverted the if guard at %s:%d; %s.", site.file, site.line, verdict))
		mutants = append(mutants, mutant)
	}
	return mutants, nil
}

// runMutant writes one mutant, runs the commands on it, and restores the candidate's file whatever happens. A file
// that cannot be restored exactly is the worker's error, never an outcome.
func (guard *mutationGuard) runMutant(ctx context.Context, root *os.Root, host runWorkspace, commands [][]string,
	site mutationSite, limit time.Duration,
) (workerapi.GuardMutant, error) {
	mutant := workerapi.GuardMutant{File: site.file, Line: site.line}
	if current, readable := readRegularFile(root, site.file); !readable || !bytes.Equal(current, site.source) {
		return mutant, fmt.Errorf("%s changed before its mutant could run", site.file)
	}
	journal := host.path + mutationJournalSuffix
	if err := os.WriteFile(journal, []byte(site.file), 0o600); err != nil {
		return mutant, fmt.Errorf("record the mutation journal: %w", err)
	}
	inverted := slices.Concat(site.source[:site.start], []byte("!("), site.source[site.start:site.end], []byte(")"),
		site.source[site.end:])
	if err := writeRegularFile(root, site.file, inverted); err != nil {
		return mutant, errors.Join(fmt.Errorf("write the mutant of %s: %w", site.file, err),
			restoreMutatedFile(root, journal, site))
	}
	started := time.Now()
	status, runErr := runVerification(ctx, host, commands, limit, func(string, string) {})
	elapsed := time.Since(started)
	if err := restoreMutatedFile(root, journal, site); err != nil {
		return mutant, err
	}
	if runErr != nil {
		return mutant, runErr
	}
	if err := ctx.Err(); err != nil {
		return mutant, fmt.Errorf("the mutation guard stopped: %w", err)
	}
	mutant.TimedOut = status == workerapi.VerificationFailed && elapsed >= limit
	mutant.Killed = status == workerapi.VerificationFailed && !mutant.TimedOut
	return mutant, nil
}

// restoreMutatedFile writes the candidate's bytes back, confirms them, and only then removes the journal.
func restoreMutatedFile(root *os.Root, journal string, site mutationSite) error {
	if err := writeRegularFile(root, site.file, site.source); err != nil {
		return fmt.Errorf("restore %s after its mutant: %w", site.file, err)
	}
	if restored, readable := readRegularFile(root, site.file); !readable || !bytes.Equal(restored, site.source) {
		return fmt.Errorf("%s does not match the candidate after its mutant", site.file)
	}
	return os.Remove(journal)
}

// writeRegularFile replaces the content of a regular file inside root; verification may have swapped it for a link.
func writeRegularFile(root *os.Root, name string, content []byte) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is no longer a regular file", name)
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	return errors.Join(err, file.Close())
}

// recoverInterruptedMutation restores the file a mutant replaced when the worker stopped before restoring it, so a
// later attempt can never commit a mutant. The journal names a repository path; anything else is refused.
func recoverInterruptedMutation(ctx context.Context, worktree string) error {
	journal := worktree + mutationJournalSuffix
	info, err := os.Lstat(journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect the mutation journal: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return errors.New("the mutation journal is not a small regular file")
	}
	name, err := os.ReadFile(journal)
	if err != nil {
		return fmt.Errorf("read the mutation journal: %w", err)
	}
	if !filepath.IsLocal(string(name)) || !strings.HasSuffix(string(name), ".go") {
		return errors.New("the mutation journal names a path outside the worktree")
	}
	if err := gitCommand(ctx, "-C", worktree, "checkout", "HEAD", "--", string(name)).Run(); err != nil {
		return fmt.Errorf("restore %s after an interrupted mutation guard: %w", name, err)
	}
	return os.Remove(journal)
}
