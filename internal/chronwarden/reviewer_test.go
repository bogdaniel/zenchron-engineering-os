package chronwarden

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const reviewerDigest = "75c5820a4327fc30b03980539472d041976ef07754064c7226a4a3959d859b37"

// parseReviewerRequest reads a shared fixture back into a request; it fails on a shape the Go model cannot express.
func parseReviewerRequest(text string) (ReviewerResult, error) {
	var result ReviewerResult
	var current *ReviewerFinding
	for _, line := range requestBody(text) {
		key, value, _ := strings.Cut(line, " ")
		t := strings.Fields(value)
		if current != nil {
			switch key {
			case "title":
				current.Title = value
			case "detail":
				current.Detail = value
			case "file":
				current.File = value
			case "line":
				number, err := strconv.ParseUint(value, 10, 64)
				if err != nil {
					return result, os.ErrInvalid
				}
				current.Line = number
			case "invariant":
				current.Invariant = value
			case "trigger":
				current.Trigger = value
			case "expected":
				current.Expected = value
			case "actual":
				current.Actual = value
			case "impact":
				current.Impact = value
			case "severity":
				current.Severity = value
			case "classification":
				current.Classification = value
			case "blocker-scope":
				current.BlockerScope = value
			case "end-finding":
				result.Findings = append(result.Findings, *current)
				current = nil
			default:
				return result, os.ErrInvalid
			}
			continue
		}
		s := &result.Subject
		switch {
		case key == "end":
		case key == "request" && len(t) == 1:
			s.Request = t[0]
		case key == "repository" && len(t) == 1:
			s.Repository = t[0]
		case key == "target" && len(t) == 1:
			s.Target = t[0]
		case key == "mode" && len(t) == 1:
			s.Mode = t[0]
		case key == "pull-request" && len(t) == 1:
			number, err := strconv.ParseUint(t[0], 10, 64)
			if err != nil {
				return result, os.ErrInvalid
			}
			s.PullRequest = number
		case key == "head" && len(t) == 1:
			s.Head = t[0]
		case key == "base" && len(t) == 1:
			s.Base = t[0]
		case key == "merge-base" && len(t) == 1:
			s.MergeBase = t[0]
		case key == "tree" && len(t) == 1:
			s.Tree = t[0]
		case key == "observed-repository" && len(t) == 1:
			s.ObservedRepository = t[0]
		case key == "observed-target" && len(t) == 1:
			s.ObservedTarget = t[0]
		case key == "observed-head" && len(t) == 1:
			s.ObservedHead = t[0]
		case key == "observed-base" && len(t) == 1:
			s.ObservedBase = t[0]
		case key == "observed-merge-base" && len(t) == 1:
			s.ObservedMergeBase = t[0]
		case key == "observed-tree" && len(t) == 1:
			s.ObservedTree = t[0]
		case key == "instruction-sha256" && len(t) == 1:
			result.InstructionSHA256 = t[0]
		case key == "review-result" && len(t) == 1:
			result.Outcome = t[0]
		case key == "unable-reason":
			result.UnableReason = value
		case key == "dimension" && len(t) == 3 && (t[1] == "applicable" || t[1] == "not-applicable") && (t[2] == "covered" || t[2] == "missing-coverage"):
			result.Dimensions = append(result.Dimensions, DimensionStatus{t[0], t[1] == "applicable", t[2] == "covered"})
		case key == "finding" && len(t) == 1:
			current = &ReviewerFinding{ID: t[0]}
		default:
			return result, os.ErrInvalid
		}
	}
	return result, nil
}

func TestReviewerResultEncodeAndAdmissionOverEveryFixture(t *testing.T) {
	accepted := 0
	for _, fixture := range riskFixtures(t, "senior-reviewer", 9) {
		result, err := parseReviewerRequest(fixture.request)
		isAccepted := strings.Contains(fixture.response, "\nstatus accepted\n")
		if err != nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the Go model cannot express it", fixture.name)
			}
			continue
		}
		validated, parseErr := ParseReviewerResult([]byte(fixture.response), result.Request)
		if parseErr != nil {
			t.Errorf("%s: %v", fixture.name, parseErr)
			continue
		}
		got, encodeErr := result.Encode()
		if encodeErr == nil && !slices.Equal(sortedLines(string(got)), sortedLines(fixture.request)) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", fixture.name, got, fixture.request)
		}
		if !isAccepted {
			continue
		}
		if encodeErr != nil {
			t.Errorf("%s: %v", fixture.name, encodeErr)
		}
		if err := result.admits(validated); err != nil {
			t.Errorf("%s: %v", fixture.name, err)
		}
		accepted++
	}
	if accepted != 1 {
		t.Errorf("admitted %d accepted fixtures, want 1", accepted)
	}
}

func everyDimension(applicable, covered bool) []DimensionStatus {
	var out []DimensionStatus
	for _, name := range reviewerDimensions {
		out = append(out, DimensionStatus{name, applicable, covered})
	}
	return out
}

func sampleFinding(id, classification string) ReviewerFinding {
	return ReviewerFinding{ID: id, Title: "title", Detail: "detail with spaces", File: "src/a.go", Line: 7, Invariant: "i", Trigger: "t",
		Expected: "e", Actual: "a", Impact: "m", Severity: "high", Classification: classification, BlockerScope: "introduced"}
}

func sampleReviewerResult() ReviewerResult {
	subject := standalone()
	subject.Request = "sr-1"
	return ReviewerResult{Subject: subject, InstructionSHA256: reviewerDigest, Outcome: "block", Dimensions: everyDimension(true, true),
		Findings: []ReviewerFinding{sampleFinding("f-1", "confirmed"), sampleFinding("f-2", "external-assumption")}}
}

// answer is what a correct core returns for sampleReviewerResult.
func answer(result ReviewerResult) ValidatedReviewerResult {
	validated := ValidatedReviewerResult{Status: "accepted", Outcome: result.Outcome, InstructionSHA256: result.InstructionSHA256, UnableReason: result.UnableReason}
	for _, name := range reviewerDimensions {
		for _, status := range result.Dimensions {
			if status.Name == name && status.Applicable && !status.Covered {
				validated.Obligations = append(validated.Obligations, name)
			}
		}
	}
	for _, finding := range result.Findings {
		if finding.Classification == "confirmed" || finding.Classification == "proven" {
			finding.Classification = "unverified"
		}
		validated.Findings = append(validated.Findings, finding)
	}
	return validated
}

func TestAReviewersConfirmedOrProvenClaimNeverComesBackAsFact(t *testing.T) {
	sent := sampleReviewerResult()
	if err := sent.admits(answer(sent)); err != nil {
		t.Fatalf("the correct answer is refused: %v", err)
	}
	sent.Findings[0].Classification = "proven"
	if err := sent.admits(answer(sent)); err != nil {
		t.Fatalf("a proven claim downgraded to unverified is refused: %v", err)
	}
	for _, claim := range []string{"confirmed", "proven"} {
		sent.Findings[0].Classification = claim
		verified := answer(sent)
		verified.Findings[0].Classification = claim
		if sent.admits(verified) == nil {
			t.Errorf("a %s claim returned as it was sent was admitted", claim)
		}
	}
}

func TestAnAnswerThatIsNotTheResultSentIsRefused(t *testing.T) {
	uncovered := sampleReviewerResult()
	uncovered.Dimensions[1].Covered = false
	cases := map[string]func(*ValidatedReviewerResult){
		"another outcome":     func(v *ValidatedReviewerResult) { v.Outcome = "accept" },
		"another digest":      func(v *ValidatedReviewerResult) { v.InstructionSHA256 = strings.Repeat("0", 64) },
		"an invented reason":  func(v *ValidatedReviewerResult) { v.UnableReason = "x" },
		"an invented finding": func(v *ValidatedReviewerResult) { v.Findings = append(v.Findings, sampleFinding("f-3", "unverified")) },
		"a dropped finding":   func(v *ValidatedReviewerResult) { v.Findings = v.Findings[:1] },
		"swapped findings":    func(v *ValidatedReviewerResult) { v.Findings[0], v.Findings[1] = v.Findings[1], v.Findings[0] },
		"an edited detail":    func(v *ValidatedReviewerResult) { v.Findings[1].Detail = "different" },
		"an edited severity":  func(v *ValidatedReviewerResult) { v.Findings[1].Severity = "low" },
		"an edited scope":     func(v *ValidatedReviewerResult) { v.Findings[1].BlockerScope = "unrelated-debt" },
		"an edited line":      func(v *ValidatedReviewerResult) { v.Findings[1].Line++ },
		"a hidden obligation": func(v *ValidatedReviewerResult) { v.Obligations = []string{"security"} },
		"a promoted claim":    func(v *ValidatedReviewerResult) { v.Findings[1].Classification = "confirmed" },
	}
	for name, change := range cases {
		sent := sampleReviewerResult()
		validated := answer(sent)
		change(&validated)
		if sent.admits(validated) == nil {
			t.Errorf("%s was admitted", name)
		}
	}
	if err := uncovered.admits(answer(uncovered)); err != nil {
		t.Fatalf("the correct obligation is refused: %v", err)
	}
	dropped := answer(uncovered)
	dropped.Obligations = nil
	if uncovered.admits(dropped) == nil {
		t.Error("an uncovered applicable dimension that came back without its obligation was admitted")
	}
	disproven := sampleReviewerResult()
	disproven.Findings[0].Classification = "disproven"
	if disproven.admits(answer(disproven)) == nil {
		t.Error("a disproven claim was admitted")
	}
}

func TestReviewerEncodeRefusesWhatTheCoreRefuses(t *testing.T) {
	cases := map[string]func(*ReviewerResult){
		"a short digest":                  func(r *ReviewerResult) { r.InstructionSHA256 = "abc" },
		"an uppercase digest":             func(r *ReviewerResult) { r.InstructionSHA256 = strings.ToUpper(reviewerDigest) },
		"an unknown outcome":              func(r *ReviewerResult) { r.Outcome = "approve" },
		"a missing dimension":             func(r *ReviewerResult) { r.Dimensions = r.Dimensions[1:] },
		"a repeated dimension":            func(r *ReviewerResult) { r.Dimensions[1].Name = r.Dimensions[0].Name },
		"an unknown dimension":            func(r *ReviewerResult) { r.Dimensions[0].Name = "speed" },
		"an unable result with no reason": func(r *ReviewerResult) { r.Outcome, r.Findings = "unable", nil },
		"a reason on a block":             func(r *ReviewerResult) { r.UnableReason = "why" },
		"eleven findings": func(r *ReviewerResult) {
			r.Findings = nil
			for i := range 11 {
				r.Findings = append(r.Findings, sampleFinding("f-"+strconv.Itoa(i), "unverified"))
			}
		},
		"a repeated finding id":        func(r *ReviewerResult) { r.Findings[1].ID = r.Findings[0].ID },
		"a control character":          func(r *ReviewerResult) { r.Findings[0].Detail = "a\tb" },
		"a line break in a field":      func(r *ReviewerResult) { r.Findings[0].Title = "a\nend" },
		"an empty field":               func(r *ReviewerResult) { r.Findings[0].Impact = "" },
		"a long title":                 func(r *ReviewerResult) { r.Findings[0].Title = strings.Repeat("a", 201) },
		"a long file":                  func(r *ReviewerResult) { r.Findings[0].File = strings.Repeat("a", 301) },
		"a long detail":                func(r *ReviewerResult) { r.Findings[0].Detail = strings.Repeat("a", 2001) },
		"an unknown severity":          func(r *ReviewerResult) { r.Findings[0].Severity = "urgent" },
		"an unknown classification":    func(r *ReviewerResult) { r.Findings[0].Classification = "certain" },
		"an unknown scope":             func(r *ReviewerResult) { r.Findings[0].BlockerScope = "other" },
		"a finding id with a space":    func(r *ReviewerResult) { r.Findings[0].ID = "a b" },
		"the reserved request id":      func(r *ReviewerResult) { r.Request = "-" },
		"a delivery subject for local": func(r *ReviewerResult) { r.Mode, r.Run = "local", "run-7" },
	}
	for name, change := range cases {
		result := sampleReviewerResult()
		change(&result)
		if _, err := result.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
	if _, err := sampleReviewerResult().Encode(); err != nil {
		t.Fatalf("the sample does not encode: %v", err)
	}
}

func TestParseReviewerResultIsStrict(t *testing.T) {
	sent := sampleReviewerResult()
	valid := func() []string {
		lines := []string{"chronwarden/1", "request sr-1", "status accepted", "review-result block", "instruction-sha256 " + reviewerDigest, "coverage-obligation security"}
		for _, finding := range answer(sent).Findings {
			lines = append(lines, finding.lines()...)
		}
		return append(lines, "end", "")
	}
	if _, err := ParseReviewerResult([]byte(strings.Join(valid(), "\n")), "sr-1"); err != nil {
		t.Fatalf("a valid answer is refused: %v", err)
	}
	cases := map[string]func([]string) []string{
		"an unknown outcome":               func(l []string) []string { l[3] = "review-result approve"; return l },
		"a short digest":                   func(l []string) []string { l[4] = "instruction-sha256 abc"; return l },
		"an unknown obligation":            func(l []string) []string { l[5] = "coverage-obligation speed"; return l },
		"a repeated obligation":            func(l []string) []string { return slices.Insert(l, 6, "coverage-obligation security") },
		"a misordered obligation":          func(l []string) []string { return slices.Insert(l, 5, "coverage-obligation regressions") },
		"a reason on a block":              func(l []string) []string { return slices.Insert(l, 5, "unable-reason why") },
		"an unable outcome with no reason": func(l []string) []string { l[3] = "review-result unable"; return l },
		"a repeated finding id": func(l []string) []string {
			end := len(l) - 2
			return slices.Insert(l, end, l[6:end]...)
		},
		"a finding with no end":      func(l []string) []string { return slices.Delete(l, len(l)-3, len(l)-2) },
		"finding lines out of order": func(l []string) []string { l[7], l[8] = l[8], l[7]; return l },
		"an extra line":              func(l []string) []string { return slices.Insert(l, 5, "approve yes") },
		"a signed line number":       func(l []string) []string { l[10] = "line +7"; return l },
		"a padded line number":       func(l []string) []string { l[10] = "line 07"; return l },
		"an unknown severity":        func(l []string) []string { l[15] = "severity urgent"; return l },
	}
	for name, change := range cases {
		if _, err := ParseReviewerResult([]byte(strings.Join(change(valid()), "\n")), "sr-1"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, text := range []string{"", "chronwarden/1\nrequest sr-1\nstatus accepted\nend\n"} {
		if _, err := ParseReviewerResult([]byte(text), "sr-1"); err == nil {
			t.Errorf("%q was accepted", text)
		}
	}
	if _, err := ParseReviewerResult([]byte(strings.Join(valid(), "\n")), "other"); err == nil {
		t.Error("an answer to another request was accepted")
	}
}

// rendered is the response text of a validated result, in the core's order.
func rendered(validated ValidatedReviewerResult, request string) string {
	lines := []string{"chronwarden/1", "request " + request, "status accepted", "review-result " + validated.Outcome, "instruction-sha256 " + validated.InstructionSHA256}
	if validated.UnableReason != "" {
		lines = append(lines, "unable-reason "+validated.UnableReason)
	}
	for _, name := range validated.Obligations {
		lines = append(lines, "coverage-obligation "+name)
	}
	for _, finding := range validated.Findings {
		lines = append(lines, finding.lines()...)
	}
	return strings.Join(append(lines, "end"), "\n") + "\n"
}

func TestValidateReviewerResultAdmitsOnlyTheResultThatWasSent(t *testing.T) {
	sent := sampleReviewerResult()
	good := answer(sent)
	ctx := context.Background()
	got, err := ValidateReviewerResult(ctx, echo(t, rendered(good, sent.Request), 0), sent)
	if err != nil || got.Findings[0].Classification != "unverified" {
		t.Fatalf("the correct answer: %+v, %v", got, err)
	}
	laundered := good
	laundered.Findings = append([]ReviewerFinding(nil), good.Findings...)
	laundered.Findings[0].Classification = "confirmed"
	if _, err := ValidateReviewerResult(ctx, echo(t, rendered(laundered, sent.Request), 0), sent); err == nil {
		t.Error("a binary that returned a confirmed claim as it was sent was admitted")
	}
	if _, err := ValidateReviewerResult(ctx, echo(t, rendered(good, sent.Request), 1), sent); err == nil {
		t.Error("an answer whose exit code contradicts its status was admitted")
	}
	if _, err := ValidateReviewerResult(ctx, echo(t, rendered(good, "other"), 0), sent); err == nil {
		t.Error("an answer to another request was admitted")
	}
}
