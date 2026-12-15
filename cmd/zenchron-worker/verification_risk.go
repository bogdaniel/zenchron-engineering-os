package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// maxCandidateDiffSize bounds the change the worker reads to classify a candidate; a larger change is unknown risk.
const maxCandidateDiffSize = 4 << 20

// lineRange is the first and last line of a hunk on the candidate's side.
type lineRange struct{ first, last int }

// candidateChange is what a candidate changed against its base: every changed path, and for Go files the changed lines
// (added and removed) and the candidate-side line ranges of each hunk.
type candidateChange struct {
	files   []string
	goLines map[string][]string
	hunks   map[string][]lineRange
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// readCandidateChange reads the change from base to commit with the worker's own Git, before verification runs any
// repository code. The merge base is the comparison point, so a base that moved on adds nothing to the change.
func readCandidateChange(ctx context.Context, worktree, base, commit string) (candidateChange, error) {
	if base == "" || commit == "" {
		return candidateChange{}, errors.New("the candidate or its base is unknown")
	}
	span := base + "..." + commit
	names, err := gitOutput(ctx, "-C", worktree, "diff", "--name-only", "-z", "--no-renames", span, "--")
	if err != nil {
		return candidateChange{}, fmt.Errorf("list the candidate's changed files: %w", err)
	}
	// ponytail: the whole Go patch is read before its size is checked; stream it with a limit if candidates grow huge.
	patch, err := gitOutput(ctx, "-C", worktree, "diff", "-U0", "--no-color", "--no-ext-diff", "--no-renames", span, "--",
		"*.go")
	if err != nil {
		return candidateChange{}, fmt.Errorf("read the candidate's Go changes: %w", err)
	}
	if len(names)+len(patch) > maxCandidateDiffSize {
		return candidateChange{}, errors.New("the candidate's change is too large to classify")
	}
	change := candidateChange{files: strings.FieldsFunc(names, func(character rune) bool { return character == 0 }),
		goLines: map[string][]string{}, hunks: map[string][]lineRange{}}
	name, header := "", false
	for line := range strings.SplitSeq(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			name, header = "", true
		case header && strings.HasPrefix(line, "+++ "):
			// A quoted name has characters Git escapes; such a file is classified by its path only.
			name, _ = strings.CutPrefix(strings.TrimPrefix(line, "+++ "), "b/")
			if strings.HasPrefix(line, "+++ \"") || line == "+++ /dev/null" {
				name = ""
			}
		case strings.HasPrefix(line, "@@ "):
			header = false
			if match := hunkHeader.FindStringSubmatch(line); match != nil && name != "" {
				first, _ := strconv.Atoi(match[1])
				count := 1
				if match[2] != "" {
					count, _ = strconv.Atoi(match[2])
				}
				if count > 0 {
					change.hunks[name] = append(change.hunks[name], lineRange{first, first + count - 1})
				}
			}
		case !header && name != "" && (strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-")):
			change.goLines[name] = append(change.goLines[name], line[1:])
		}
	}
	return change, nil
}

// newMutationGuard classifies the candidate's change for the guard of one verification (#1024). A change that cannot
// be read is unknown risk, never no risk.
func newMutationGuard(ctx context.Context, worktree, mode, base, commit string) *mutationGuard {
	guard := &mutationGuard{mode: mode, commit: commit}
	change, err := readCandidateChange(ctx, worktree, base, commit)
	if err != nil {
		guard.domains = []workerapi.RiskDomain{{Name: workerapi.RiskUnknown}}
		return guard
	}
	guard.change, guard.domains = change, workerapi.ClassifyChange(change.files, change.goLines)
	return guard
}
