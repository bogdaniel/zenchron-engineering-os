package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #868: verify commands can inspect the candidate with Git, read-only, and see nothing but the candidate commit.
func TestVerificationVMGivesReadOnlyCandidateGit(t *testing.T) {
	fixture := newVMFixture(t, verificationRunID, map[string]string{"README.md": "candidate\n"})
	head := strings.TrimSpace(runGit(t, fixture.checkout, "rev-parse", "HEAD"))
	status, err := fixture.verify(context.Background(), 2*time.Minute, []string{"sh", "-c",
		`test "$(git rev-parse HEAD)" = ` + head + ` && test -z "$(git status --porcelain)" && ` +
			`test "$(git log --oneline | wc -l)" -eq 1 && test -z "$(git remote)" && test ! -e .git/hooks && ` +
			`! touch .git/written 2>/dev/null && test "$(git ls-files)" = README.md`})
	if err != nil || status != workerapi.VerificationPassed {
		t.Fatalf("verification = %q, %v: %s", status, err, strings.Join(fixture.events, "\n"))
	}
	fixture.requireGuestGone(t)
}
