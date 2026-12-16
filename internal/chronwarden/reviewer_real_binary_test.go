//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"testing"
	"time"
)

func validateReal(t *testing.T, result ReviewerResult) ValidatedReviewerResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	validated, err := ValidateReviewerResult(ctx, openReal(t), result)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return validated
}

// TestRealBinaryReviewerResult drives the built binary: a claimed confirmed finding comes back unverified, an uncovered
// applicable dimension comes back as an obligation, and each result the core must refuse is refused with its code.
func TestRealBinaryReviewerResult(t *testing.T) {
	block := sampleReviewerResult()
	block.Dimensions[1].Covered = false
	validated := validateReal(t, block)
	if validated.Status != "accepted" || validated.Findings[0].Classification != "unverified" || len(validated.Obligations) != 1 || validated.Obligations[0] != "security" {
		t.Fatalf("block with a confirmed claim and an uncovered dimension: %+v", validated)
	}
	unable := sampleReviewerResult()
	unable.Outcome, unable.UnableReason, unable.Findings = "unable", "the diff was not readable", nil
	if got := validateReal(t, unable); got.Status != "accepted" || got.UnableReason != unable.UnableReason {
		t.Fatalf("unable: %+v", got)
	}
	accept := sampleReviewerResult()
	accept.Outcome, accept.Findings = "accept", []ReviewerFinding{sampleFinding("assumption-1", "external-assumption")}
	if got := validateReal(t, accept); got.Status != "accepted" || got.Outcome != "accept" {
		t.Fatalf("assumption-only accept: %+v", got)
	}
	refused := map[string]func(*ReviewerResult){
		"invalid-finding": func(r *ReviewerResult) { r.Findings[0].Classification = "disproven" },
		"instruction-digest-mismatch": func(r *ReviewerResult) {
			r.InstructionSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		},
	}
	for code, change := range refused {
		sent := sampleReviewerResult()
		change(&sent)
		if got := validateReal(t, sent); got.Status == "accepted" || got.Code != code {
			t.Errorf("%s: got %+v", code, got)
		}
	}
	// A reviewer cannot accept with a finding that is not an external assumption.
	sent := sampleReviewerResult()
	sent.Outcome = "accept"
	if got := validateReal(t, sent); got.Status == "accepted" {
		t.Errorf("an accept with a defect finding was accepted: %+v", got)
	}
}
