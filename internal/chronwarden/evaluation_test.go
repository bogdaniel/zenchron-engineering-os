package chronwarden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	evaluationFixtureDir = "testdata/fixtures/evaluation-score"
	heldOutFixtureDir    = "testdata/fixtures/evaluation-held-out"
)

func normalRun() EvaluationRequest {
	return EvaluationRequest{Request: "eval-normal-run", CorpusID: "pub-dev", CorpusVersion: "dev-1", Reviewer: "fake-reviewer",
		Kind: "fake", Source: "dev-fixture",
		Subjects: []EvaluationSubject{{"s1", "task-a", []string{"lib/a.rs"}}, {"s2", "task-b", []string{"lib/b.rs"}},
			{"s3", "task-c", []string{"lib/c.rs"}}, {"s4", "task-d", []string{"lib/d.rs"}}},
		Labels: []EvaluationLabel{{Subject: "s1", Defective: true, Severity: "high", Files: []string{"lib/a.rs"}},
			{Subject: "s2", Defective: true, Severity: "medium", Files: []string{"lib/b.rs"}}, {Subject: "s3"}, {Subject: "s4"}},
		Observations: []EvaluationObservation{{"s1", "completed", true, ""}, {"s2", "completed", false, ""},
			{"s3", "completed", true, ""}, {"s4", "completed", false, ""}},
		Findings: []EvaluationFinding{{"s1", "lib/a.rs", 12, "Off by one in the bounds check"},
			{"s3", "lib/c.rs", 3, "Refusal on empty input"}},
	}
}

func heldOutRun() EvaluationRequest {
	run := normalRun()
	run.Request, run.CorpusID, run.CorpusVersion, run.Reviewer = "eval-held-out", "synthetic-held-out", "sh-1", "scripted-reviewer"
	run.Kind, run.Source = "held-out", "synthetic-vector"
	run.HeldOut = &HeldOutCustody{LabelCommitment: "439e930bfe82af30e76a26e054864e4b4b7700308aa1e8eba6a60966c673b75a",
		LabelNonce: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff", LabelsWithheld: true, NonceKept: true,
		RunProvenance: "run-1"}
	return run
}

func readEvaluationFixture(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEvaluationEncodeProducesTheSharedFixtureRequests(t *testing.T) {
	for dir, cases := range map[string]map[string]EvaluationRequest{
		evaluationFixtureDir: {"normal-run": normalRun()},
		heldOutFixtureDir:    {"verified-commitment-and-custody-is-measured": heldOutRun()},
	} {
		for name, run := range cases {
			got, err := run.Encode()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if want := readEvaluationFixture(t, dir, name+".request"); string(got) != want {
				t.Errorf("%s: encoded\n%s\nfixture\n%s", name, got, want)
			}
		}
	}
}

func TestEveryEvaluationResponseFixtureParses(t *testing.T) {
	for _, dir := range []string{evaluationFixtureDir, heldOutFixtureDir} {
		responses, err := filepath.Glob(filepath.Join(dir, "*.response"))
		if err != nil || len(responses) < 10 {
			t.Fatalf("%s: %d responses, %v", dir, len(responses), err)
		}
		for _, path := range responses {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			request := strings.Split(strings.Split(string(data), "\n")[1], " ")[1]
			card, err := ParseScorecard(data, request)
			if err != nil {
				t.Errorf("%s: %v", filepath.Base(path), err)
				continue
			}
			if card.Status != "accepted" && card.Code == "" {
				t.Errorf("%s: a refusal without a code", filepath.Base(path))
			}
			if card.Measured && card.Kind != "held-out" {
				t.Errorf("%s: a measured fake run", filepath.Base(path))
			}
		}
	}
}

func TestMeasuredScorecardIsBoundToTheRequest(t *testing.T) {
	data := readEvaluationFixture(t, heldOutFixtureDir, "verified-commitment-and-custody-is-measured.response")
	card, err := ParseScorecard([]byte(data), "eval-held-out")
	if err != nil || !card.Measured || card.Counts["subjects"] != 4 || len(card.Rates) != 7 {
		t.Fatalf("scorecard = %+v, %v", card, err)
	}
	if err := heldOutRun().admits(card); err != nil {
		t.Fatalf("the matching request refused it: %v", err)
	}
	for name, change := range map[string]func(*EvaluationRequest){
		"another corpus":        func(r *EvaluationRequest) { r.CorpusID = "other" },
		"another reviewer":      func(r *EvaluationRequest) { r.Reviewer = "other" },
		"another commitment":    func(r *EvaluationRequest) { r.HeldOut.LabelCommitment = strings.Repeat("0", 64) },
		"another provenance":    func(r *EvaluationRequest) { r.HeldOut.RunProvenance = "run-2" },
		"fewer subjects sent":   func(r *EvaluationRequest) { r.Subjects = r.Subjects[:3] },
		"a public fake request": func(r *EvaluationRequest) { r.Kind, r.HeldOut = "fake", nil },
	} {
		run := heldOutRun()
		held := *run.HeldOut
		run.HeldOut = &held
		change(&run)
		if err := run.admits(card); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
}

func TestScorecardShapeFailsClosed(t *testing.T) {
	normal := readEvaluationFixture(t, evaluationFixtureDir, "normal-run.response")
	measured := readEvaluationFixture(t, heldOutFixtureDir, "verified-commitment-and-custody-is-measured.response")
	for name, response := range map[string]string{
		"a fake run that says measured":                 strings.Replace(normal, "measured no", "measured yes", 1),
		"a fake run that is measured with a commitment": strings.Replace(strings.Replace(measured, "kind held-out", "kind fake", 1), "request eval-held-out", "request eval-normal-run", 1),
		"subject counts that disagree":                  strings.Replace(normal, "clean 2", "clean 3", 1),
		"observations that miss one":                    strings.Replace(normal, "observed-completed 4", "observed-completed 3", 1),
		"a rate with unknown bounds and a denominator": strings.Replace(normal,
			"rate precision 1 2 500000 94531 905469", "rate precision 1 2 unknown unknown unknown", 1),
		"a rate above one":                 strings.Replace(normal, "rate precision 1 2 500000 94531 905469", "rate precision 3 2 500000 94531 905469", 1),
		"bounds that exclude the value":    strings.Replace(normal, "500000 94531 905469", "500000 600000 905469", 1),
		"a missing count":                  strings.Replace(normal, "false-positives 1\n", "", 1),
		"counts out of order":              strings.Replace(normal, "clean 2\nobserved-completed 4", "observed-completed 4\nclean 2", 1),
		"an unknown trailing line":         strings.Replace(normal, "end\n", "approved yes\nend\n", 1),
		"a measured run without its echo":  strings.Replace(measured, "label-commitment 439e930bfe82af30e76a26e054864e4b4b7700308aa1e8eba6a60966c673b75a\n", "", 1),
		"a measured run with a bad commit": strings.Replace(measured, "439e930b", "ZZZZ930b", 1),
		"another request id":               strings.Replace(normal, "request eval-normal-run", "request other", 1),
		"no precision rate":                dropLine(normal, "rate precision "),
		"no recall rate":                   dropLine(normal, "rate recall "),
		"no all-subjects recall rate":      dropLine(normal, "rate recall-all-subjects "),
		"no false-positive rate":           dropLine(normal, "rate false-positive-rate "),
		"no all-subjects false-positive":   dropLine(normal, "rate false-positive-rate-all-subjects "),
	} {
		if _, err := ParseScorecard([]byte(response), "eval-normal-run"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEvaluationEncodeRefusesWhatTheCoreRefuses(t *testing.T) {
	tooMany := normalRun()
	for len(tooMany.Subjects) <= maxEvaluationSubjects {
		tooMany.Subjects = append(tooMany.Subjects, EvaluationSubject{"x", "t", []string{"a"}})
	}
	for name, change := range map[string]func(*EvaluationRequest){
		"a critical label":               func(r *EvaluationRequest) { r.Labels[0].Severity = "critical" },
		"a clean label with a severity":  func(r *EvaluationRequest) { r.Labels[2].Severity = "low" },
		"a title with a line break":      func(r *EvaluationRequest) { r.Findings[0].Title = "x\nfinding s2 a 1 y" },
		"an empty title":                 func(r *EvaluationRequest) { r.Findings[0].Title = "" },
		"a completed observation reason": func(r *EvaluationRequest) { r.Observations[0].Reason = "why" },
		"a failed observation w/o reason": func(r *EvaluationRequest) {
			r.Observations[0] = EvaluationObservation{Subject: "s1", Outcome: "failed"}
		},
		"an unknown outcome":             func(r *EvaluationRequest) { r.Observations[0].Outcome = "skipped" },
		"a file list with a comma":       func(r *EvaluationRequest) { r.Subjects[0].Files = []string{"a,b"} },
		"no files":                       func(r *EvaluationRequest) { r.Subjects[0].Files = nil },
		"the reserved request id":        func(r *EvaluationRequest) { r.Request = "-" },
		"an unknown kind":                func(r *EvaluationRequest) { r.Kind = "live" },
		"a fake run with custody":        func(r *EvaluationRequest) { r.HeldOut = heldOutRun().HeldOut },
		"too many subjects":              func(r *EvaluationRequest) { r.Subjects = tooMany.Subjects },
		"a spaced token":                 func(r *EvaluationRequest) { r.Reviewer = "two words" },
		"a held-out run without custody": func(r *EvaluationRequest) { r.Kind = "held-out" },
		"a short nonce":                  func(r *EvaluationRequest) { *r = heldOutRun(); r.HeldOut.LabelNonce = "00ff" },
		"a non-hex commitment":           func(r *EvaluationRequest) { *r = heldOutRun(); r.HeldOut.LabelCommitment = strings.Repeat("g", 64) },
		"an uppercase commitment":        func(r *EvaluationRequest) { *r = heldOutRun(); r.HeldOut.LabelCommitment = strings.Repeat("A", 64) },
	} {
		run := normalRun()
		change(&run)
		if _, err := run.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}

// dropLine removes the one response line that starts with prefix.
func dropLine(response, prefix string) string {
	lines := strings.SplitAfter(response, "\n")
	for index, line := range lines {
		if strings.HasPrefix(line, prefix) {
			return strings.Join(append(lines[:index:index], lines[index+1:]...), "")
		}
	}
	return response
}
