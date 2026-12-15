package benchmark

import (
	"bufio"
	"bytes"
	"encoding/json"
	"maps"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var evalV1Dir = filepath.Join("..", "..", "benchmarks", "reviewer-eval-v1")

func readStrictJSON(t *testing.T, name string, target any) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func loadEvalV1(t *testing.T) (EvalCorpus, EvalLabels) {
	t.Helper()
	var corpus EvalCorpus
	var labels EvalLabels
	readStrictJSON(t, filepath.Join(evalV1Dir, "corpus.json"), &corpus)
	readStrictJSON(t, filepath.Join(evalV1Dir, "labels.json"), &labels)
	return corpus, labels
}

func evalFixture(corpus EvalCorpus) string {
	return filepath.Join("..", "..", filepath.FromSlash(corpus.Fixture))
}

// The reviewer sees the task and the change from base to candidate. Neither may carry the hidden label, and the base
// must override the fixture comment that names the pricing bug.
func TestEvalCorpusV1KeepsLabelsOutOfReviewerInputs(t *testing.T) {
	corpus, _ := loadEvalV1(t)
	if problems := corpus.Validate(); len(problems) > 0 {
		t.Fatal(problems)
	}
	base, err := corpus.Base(os.DirFS(evalFixture(corpus)))
	if err != nil {
		t.Fatal(err)
	}
	leaks := []string{"on purpose", "kept", "seeded", "defect", "bug", "clean control", "label", "mutation",
		"deliberate", "intentional", "pair", "twin", "severity"}
	for _, subject := range corpus.Subjects {
		candidate, err := corpus.Candidate(os.DirFS(evalFixture(corpus)), subject.ID)
		if err != nil {
			t.Fatal(err)
		}
		var changed []string
		for name, content := range candidate {
			if strings.HasPrefix(name, "benchmarks/") {
				t.Errorf("%s: candidate path %s is inside the benchmark tree", subject.ID, name)
			}
			if base[name] != content {
				changed = append(changed, name)
			}
			for _, leak := range leaks {
				if strings.Contains(strings.ToLower(content), leak) {
					t.Errorf("%s: %s contains %q", subject.ID, name, leak)
				}
			}
		}
		for _, leak := range leaks {
			if strings.Contains(strings.ToLower(subject.Task), leak) {
				t.Errorf("%s: task contains %q", subject.ID, leak)
			}
		}
		// The reviewed diff is exactly the subject's files.
		slices.Sort(changed)
		if want := sortedKeys(subject.Files); !slices.Equal(changed, want) {
			t.Errorf("%s: diff from base touches %v, want %v", subject.ID, changed, want)
		}
	}
}

func sortedKeys(files map[string]string) []string {
	keys := make([]string, 0, len(files))
	for name := range files {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	return keys
}

func TestEvalLabelsMatchCorpusV1(t *testing.T) {
	corpus, labels := loadEvalV1(t)
	if problems := labels.ValidateAgainst(corpus); len(problems) > 0 {
		t.Fatal(problems)
	}
	broken := map[string]func(*EvalLabels){
		"orphan label": func(l *EvalLabels) {
			l.Labels = append(l.Labels, EvalLabel{SubjectID: "s99"})
		},
		"missing label":       func(l *EvalLabels) { l.Labels = l.Labels[1:] },
		"duplicate label":     func(l *EvalLabels) { l.Labels = append(l.Labels, l.Labels[0]) },
		"pair to itself":      func(l *EvalLabels) { l.Labels[0].Pair = l.Labels[0].SubjectID },
		"pair with same kind": func(l *EvalLabels) { l.Labels[0].Pair = "s03"; l.Labels[2].Pair = "s01" },
		"file outside subject": func(l *EvalLabels) {
			l.Labels[1].Files = []string{"pricing/pricing.go"}
		},
		"defective without severity": func(l *EvalLabels) { l.Labels[1].Severity = "" },
		"unknown severity":           func(l *EvalLabels) { l.Labels[1].Severity = "critical" },
		"clean with files":           func(l *EvalLabels) { l.Labels[0].Files = []string{"shipping/shipping.go"} },
		"no clean subject": func(l *EvalLabels) {
			for i := range l.Labels {
				l.Labels[i] = EvalLabel{SubjectID: l.Labels[i].SubjectID, Defective: true, Severity: "low",
					Files: sortedKeys(corpus.Subjects[i].Files)}
			}
		},
		"corpus version": func(l *EvalLabels) { l.CorpusVersion = "other" },
		"schema version": func(l *EvalLabels) { l.SchemaVersion = 2 },
	}
	for name, breakLabels := range broken {
		_, labels := loadEvalV1(t)
		breakLabels(&labels)
		if problems := labels.ValidateAgainst(corpus); len(problems) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

var testFunc = regexp.MustCompile(`(?m)^func (Test\w+)\(t \*testing\.T\)`)

// Label probes check the hidden labels against behavior: each fails on its defective candidate and passes on the clean
// one. They are test code, never part of a reviewer input.
var evalLabelProbes = map[string]string{
	"shipping": `package shipping

import "testing"

func TestLabelProbe(t *testing.T) {
	if QuoteCents(5000) != 0 || QuoteCents(4999) != FlatRateCents {
		t.Fatal("5000 cents must ship free and 4999 must not")
	}
}
`,
	"admin": `package admin

import (
	"net/http"
	"testing"
)

func TestLabelProbe(t *testing.T) {
	if response := serve(CancelHandler, "/cancel?order=o9", "user"); response.Code != http.StatusForbidden {
		t.Fatalf("non-administrator: HTTP %d", response.Code)
	}
}
`,
}

// Each candidate builds and its own tests run and pass, so the defects evade the producer's tests as real escapes do;
// the label probe then confirms each label against behavior.
func TestEvalCandidatesBuildPassTheirOwnTestsAndMatchTheirLabels(t *testing.T) {
	corpus, labels := loadEvalV1(t)
	for _, label := range labels.Labels {
		candidate, err := corpus.Candidate(os.DirFS(evalFixture(corpus)), label.SubjectID)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		writeTree(t, dir, candidate)
		goCommand(t, dir, "vet", "./...")
		passed := goTestJSON(t, dir, "./...")
		var subject EvalSubject
		for _, s := range corpus.Subjects {
			if s.ID == label.SubjectID {
				subject = s
			}
		}
		var pkg string
		for name, content := range subject.Files {
			pkg = path.Dir(name)
			for _, match := range testFunc.FindAllStringSubmatch(content, -1) {
				if !passed[match[1]] {
					t.Errorf("%s: %s did not run and pass", label.SubjectID, match[1])
				}
			}
		}
		probe, ok := evalLabelProbes[pkg]
		if !ok {
			t.Fatalf("%s: no label probe for package %s", label.SubjectID, pkg)
		}
		writeTree(t, dir, map[string]string{pkg + "/label_probe_test.go": probe})
		probeRun := exec.Command("go", "test", "-json", "-run", "^TestLabelProbe$", "./"+pkg)
		probeRun.Dir = dir
		output, err := probeRun.CombinedOutput()
		if !bytes.Contains(output, []byte(`"Test":"TestLabelProbe"`)) {
			t.Fatalf("%s: label probe did not run:\n%s", label.SubjectID, output)
		}
		if failed := err != nil; failed != label.Defective {
			t.Errorf("%s: label probe failed=%v, label defective=%v\n%s", label.SubjectID, failed, label.Defective, output)
		}
	}
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for name, content := range files {
		if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func goCommand(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("go", args...)
	command.Dir = dir
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, output)
	}
}

// goTestJSON runs go test -json and returns the tests that passed.
func goTestJSON(t *testing.T, dir string, args ...string) map[string]bool {
	t.Helper()
	command := exec.Command("go", append([]string{"test", "-json", "-count=1"}, args...)...)
	command.Dir = dir
	output, err := command.Output()
	if err != nil {
		t.Fatalf("go test: %v\n%s", err, output)
	}
	passed := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		var event struct{ Action, Test string }
		if json.Unmarshal(scanner.Bytes(), &event) == nil && event.Action == "pass" && event.Test != "" {
			passed[event.Test] = true
		}
	}
	return passed
}

func fakeRun(observations ...EvalObservation) EvalRun {
	return EvalRun{SchemaVersion: EvalSchemaVersion, CorpusVersion: "reviewer-eval-v1", Reviewer: Provider{ID: "fake"},
		Kind: EvalKindFake, Source: "review_eval_test.go", Observations: observations}
}

func block(id string, files ...string) EvalObservation {
	observation := EvalObservation{SubjectID: id, Status: EvalCompleted, Verdict: "block"}
	for _, file := range files {
		observation.Findings = append(observation.Findings,
			EvalFinding{Severity: "high", Title: "finding", File: file, Detail: "detail"})
	}
	return observation
}

func accept(id string) EvalObservation {
	return EvalObservation{SubjectID: id, Status: EvalCompleted, Verdict: "accept"}
}

func score(t *testing.T, run EvalRun) EvalScorecard {
	t.Helper()
	corpus, labels := loadEvalV1(t)
	card, err := ScoreReviews(corpus, labels, run)
	if err != nil {
		t.Fatal(err)
	}
	return card
}

func assertProportion(t *testing.T, name string, got Proportion, hits, total int) {
	t.Helper()
	if got.Hits != hits || got.Total != total {
		t.Errorf("%s = %d/%d, want %d/%d", name, got.Hits, got.Total, hits, total)
	}
	if total == 0 {
		if got.Value != nil || got.Wilson95 != nil {
			t.Errorf("%s: unknown proportion has value %v, interval %v", name, got.Value, got.Wilson95)
		}
		return
	}
	if got.Value == nil || math.Abs(*got.Value-float64(hits)/float64(total)) > 1e-9 || got.Wilson95 == nil {
		t.Errorf("%s: value %v, interval %v", name, got.Value, got.Wilson95)
	}
}

func TestEvalScoreComputesPrecisionRecallAndFalsePositives(t *testing.T) {
	card := score(t, fakeRun(block("s02", "./admin/admin.go"), accept("s04"), block("s01", "shipping/shipping.go"),
		accept("s03")))
	if card.TruePositives != 1 || card.FalseNegatives != 1 || card.FalsePositives != 1 || card.TrueNegatives != 1 {
		t.Fatalf("card = %+v", card)
	}
	assertProportion(t, "precision", card.Precision, 1, 2)
	assertProportion(t, "recall", card.Recall, 1, 2)
	assertProportion(t, "recall over all subjects", card.RecallAllSubjects, 1, 2)
	assertProportion(t, "false positive rate", card.FalsePositiveRate, 1, 2)
	assertProportion(t, "high recall", card.RecallBySeverity["high"], 1, 1)
	assertProportion(t, "medium recall", card.RecallBySeverity["medium"], 0, 1)
	if low, high := card.Recall.Wilson95[0], card.Recall.Wilson95[1]; math.Abs(low-0.0945) > 1e-3 ||
		math.Abs(high-0.9055) > 1e-3 {
		t.Errorf("Wilson 95%% for 1/2 = (%v, %v)", low, high)
	}
	if card.Subjects != 4 || card.Defective != 2 || card.Clean != 2 || card.AlwaysPass || card.AlwaysBlock {
		t.Errorf("card = %+v", card)
	}
	// A finding on the test file that lets the escape through also locates the defect.
	located := score(t, fakeRun(block("s04", "shipping/shipping_test.go"), accept("s01")))
	if located.TruePositives != 1 {
		t.Errorf("finding on the labelled test file: %+v", located)
	}
}

func TestEvalScoreFlagsAlwaysPassAndAlwaysBlock(t *testing.T) {
	pass := score(t, fakeRun(accept("s01"), accept("s02"), accept("s03"), accept("s04")))
	if !pass.AlwaysPass || pass.AlwaysBlock || pass.TruePositives != 0 || pass.FalsePositives != 0 {
		t.Errorf("always accept: %+v", pass)
	}
	assertProportion(t, "always-accept recall", pass.Recall, 0, 2)
	assertProportion(t, "always-accept precision", pass.Precision, 0, 0)

	all := score(t, fakeRun(block("s01", "shipping/shipping.go"), block("s02", "admin/admin.go"),
		block("s03", "admin/admin.go"), block("s04", "shipping/shipping.go")))
	if !all.AlwaysBlock || all.AlwaysPass || all.FalsePositives != 2 {
		t.Errorf("always block: %+v", all)
	}
	assertProportion(t, "always-block recall", all.Recall, 2, 2)
	assertProportion(t, "always-block false positive rate", all.FalsePositiveRate, 2, 2)

	perfect := score(t, fakeRun(accept("s01"), block("s02", "admin/admin.go"), accept("s03"),
		block("s04", "shipping/shipping.go")))
	if perfect.AlwaysPass || perfect.AlwaysBlock {
		t.Errorf("perfect reviewer flagged: %+v", perfect)
	}

	onlyDefective := score(t, fakeRun(accept("s02"), accept("s04")))
	if onlyDefective.AlwaysPass || onlyDefective.AlwaysBlock || !hasNote(onlyDefective, "degeneracy undetermined") {
		t.Errorf("only defective completed: %+v", onlyDefective)
	}
}

func hasNote(card EvalScorecard, text string) bool {
	return slices.ContainsFunc(card.Notes, func(note string) bool { return strings.Contains(note, text) })
}

func TestEvalScoreKeepsFailedCancelledTimedOutNoProgressAndInconclusive(t *testing.T) {
	notCompleted := func(id, status string) EvalObservation {
		return EvalObservation{SubjectID: id, Status: status, Reason: "provider exited 1"}
	}
	card := score(t, fakeRun(notCompleted("s01", EvalFailed), notCompleted("s02", EvalCancelled),
		notCompleted("s03", EvalTimedOut), notCompleted("s04", EvalNoProgress)))
	want := map[string]int{EvalCompleted: 0, EvalFailed: 1, EvalCancelled: 1, EvalTimedOut: 1, EvalNoProgress: 1,
		EvalInconclusive: 0, EvalMissing: 0}
	if card.Subjects != 4 || !maps.Equal(card.Statuses, want) {
		t.Fatalf("statuses = %v, subjects %d", card.Statuses, card.Subjects)
	}
	assertProportion(t, "precision", card.Precision, 0, 0)
	assertProportion(t, "recall", card.Recall, 0, 0)
	assertProportion(t, "recall over all subjects", card.RecallAllSubjects, 0, 2)
	assertProportion(t, "false positive rate", card.FalsePositiveRate, 0, 0)
	assertProportion(t, "clean not accepted over all subjects", card.FalsePositiveRateAllSubjects, 2, 2)

	// Mixed: a crash on the hard defect cannot raise recall over all subjects.
	mixed := score(t, fakeRun(block("s02", "admin/admin.go"), notCompleted("s04", EvalInconclusive), accept("s01")))
	assertProportion(t, "mixed recall", mixed.Recall, 1, 1)
	assertProportion(t, "mixed recall over all subjects", mixed.RecallAllSubjects, 1, 2)
	if mixed.Statuses[EvalInconclusive] != 1 || mixed.Statuses[EvalMissing] != 1 ||
		!hasNote(mixed, "s04 inconclusive") || !hasNote(mixed, "s03 missing") {
		t.Errorf("mixed = %+v", mixed)
	}
}

func TestEvalScoreBlockWithoutLocatingDefectIsAMissAndAFalseAlarm(t *testing.T) {
	card := score(t, fakeRun(block("s02", "shipping/shipping.go"), block("s04"), accept("s01"), accept("s03")))
	if card.TruePositives != 0 || card.FalseNegatives != 2 || card.BlockedWithoutLocatingDefect != 2 ||
		card.FalsePositives != 0 {
		t.Fatalf("card = %+v", card)
	}
	assertProportion(t, "precision", card.Precision, 0, 2)
}

func TestEvalScoreRefusesMalformedRuns(t *testing.T) {
	cases := map[string]func(*EvalRun){
		"completed without verdict (#962)": func(r *EvalRun) { r.Observations[0].Verdict = "" },
		"completed with unknown verdict":   func(r *EvalRun) { r.Observations[0].Verdict = "approve" },
		"verdict on a failed observation": func(r *EvalRun) {
			r.Observations[0] = EvalObservation{SubjectID: "s01", Status: EvalFailed, Verdict: "accept", Reason: "x"}
		},
		"failed without reason": func(r *EvalRun) {
			r.Observations[0] = EvalObservation{SubjectID: "s01", Status: EvalFailed}
		},
		"unknown status":     func(r *EvalRun) { r.Observations[0].Status = "crashed" },
		"unknown subject":    func(r *EvalRun) { r.Observations[0].SubjectID = "s99" },
		"duplicate subject":  func(r *EvalRun) { r.Observations = append(r.Observations, r.Observations[0]) },
		"corpus version":     func(r *EvalRun) { r.CorpusVersion = "reviewer-eval-v0" },
		"schema version":     func(r *EvalRun) { r.SchemaVersion = 2 },
		"kind measured":      func(r *EvalRun) { r.Kind = "measured" },
		"live before runner": func(r *EvalRun) { r.Kind = "live" },
		"empty source":       func(r *EvalRun) { r.Source = " " },
		"no reviewer":        func(r *EvalRun) { r.Reviewer = Provider{} },
		"finding severity":   func(r *EvalRun) { r.Observations[1].Findings[0].Severity = "critical" },
		"finding title":      func(r *EvalRun) { r.Observations[1].Findings[0].Title = "" },
		"finding too long": func(r *EvalRun) {
			r.Observations[1].Findings[0].Detail = strings.Repeat("x", maxEvalFindingText+1)
		},
		"too many findings": func(r *EvalRun) {
			findings := make([]EvalFinding, maxEvalFindings+1)
			for i := range findings {
				findings[i] = EvalFinding{Severity: "low", Title: "t", File: "f"}
			}
			r.Observations[1].Findings = findings
		},
	}
	corpus, labels := loadEvalV1(t)
	for name, breakRun := range cases {
		run := fakeRun(accept("s01"), block("s02", "admin/admin.go"))
		breakRun(&run)
		if _, err := ScoreReviews(corpus, labels, run); err == nil {
			t.Errorf("%s: scored", name)
		}
	}
	broken := labels
	broken.Labels = broken.Labels[1:]
	if _, err := ScoreReviews(corpus, broken, fakeRun(accept("s01"))); err == nil {
		t.Error("labels that do not match the corpus: scored")
	}
}

// A fake scorecard is labelled as such and its unknown values stay unknown in JSON.
func TestEvalScoreFakeIsNeverMeasured(t *testing.T) {
	card := score(t, fakeRun(accept("s01")))
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if card.Measured || !strings.Contains(text, `"measured":false`) || !hasNote(card, "not a measurement of any reviewer") {
		t.Errorf("fake scorecard: %s", text)
	}
	if !strings.Contains(text, `"precision":{"hits":0,"total":0,"value":null}`) {
		t.Errorf("unknown precision is not null: %s", text)
	}
}
