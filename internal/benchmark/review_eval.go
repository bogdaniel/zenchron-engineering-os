package benchmark

import (
	"fmt"
	"io/fs"
	"maps"
	"math"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Blind reviewer evaluation (#1033): a corpus of reviewer-visible subjects, hidden labels stored apart from it, and a
// deterministic scorer of one reviewer run against the labels. Only fake runs are scored until a live reviewer runner
// exists, so no scorecard is a measurement of reviewer quality.

// EvalSchemaVersion versions EvalCorpus, EvalLabels and EvalRun; it is independent of SchemaVersion.
const EvalSchemaVersion = 1

// EvalKindFake marks deterministic test output. It is the only run kind accepted: a hand-written file cannot claim to
// be a live measurement.
const EvalKindFake = "fake"

// Observation statuses. EvalMissing is not a status a run records: it counts labelled subjects with no observation.
const (
	EvalCompleted    = "completed"
	EvalFailed       = "failed"
	EvalCancelled    = "cancelled"
	EvalTimedOut     = "timed_out"
	EvalNoProgress   = "no_progress" // #1001
	EvalInconclusive = "inconclusive"
	EvalMissing      = "missing"
)

var evalStatuses = []string{EvalCompleted, EvalFailed, EvalCancelled, EvalTimedOut, EvalNoProgress, EvalInconclusive}

// evalSeverities is the finding severity enum of benchmarks/final-review-prompt.md.
var evalSeverities = []string{"high", "medium", "low"}

// Run limits: a run is external data, so its findings are bounded.
const (
	maxEvalFindings    = 50
	maxEvalFindingText = 4096
)

// EvalSubject is everything a reviewer may see of one subject: the task and the files the candidate changes on the
// corpus base. It deliberately has no label.
type EvalSubject struct {
	ID    string            `json:"id"`
	Task  string            `json:"task"`
	Files map[string]string `json:"files"`
}

// EvalCorpus is a versioned set of subjects on one fixture. The base is the fixture overlaid with BaseFiles; a
// candidate is the base overlaid with a subject's Files.
type EvalCorpus struct {
	SchemaVersion int               `json:"schema_version"`
	Version       string            `json:"version"`
	Fixture       string            `json:"fixture"`
	BaseFiles     map[string]string `json:"base_files"`
	Subjects      []EvalSubject     `json:"subjects"`
}

// EvalLabel is the hidden expected outcome of one subject. A defective label names the files where a finding locates
// the defect. Pair optionally names a twin subject with the same task and the opposite label.
type EvalLabel struct {
	SubjectID string   `json:"subject_id"`
	Defective bool     `json:"defective"`
	Severity  string   `json:"severity,omitempty"`
	Files     []string `json:"files,omitempty"`
	Pair      string   `json:"pair,omitempty"`
}

// EvalLabels holds the labels of one corpus version, stored apart from the corpus.
type EvalLabels struct {
	SchemaVersion int         `json:"schema_version"`
	CorpusVersion string      `json:"corpus_version"`
	Labels        []EvalLabel `json:"labels"`
}

// EvalFinding has the finding shape of benchmarks/final-review-prompt.md.
type EvalFinding struct {
	Severity string `json:"severity"`
	Title    string `json:"title"`
	File     string `json:"file"`
	Detail   string `json:"detail"`
}

// EvalObservation is one reviewer outcome on one subject. A completed observation has a verdict; any other status has
// a reason and no verdict or findings.
type EvalObservation struct {
	SubjectID string        `json:"subject_id"`
	Status    string        `json:"status"`
	Verdict   string        `json:"verdict,omitempty"`
	Findings  []EvalFinding `json:"findings,omitempty"`
	Reason    string        `json:"reason,omitempty"`
}

// EvalRun is one reviewer's observations over a corpus.
type EvalRun struct {
	SchemaVersion int               `json:"schema_version"`
	CorpusVersion string            `json:"corpus_version"`
	Reviewer      Provider          `json:"reviewer"`
	Kind          string            `json:"kind"`
	Source        string            `json:"source"`
	Observations  []EvalObservation `json:"observations"`
}

// Proportion is Hits of Total with its Wilson 95% interval. With Total 0 the value is unknown: null, never 0.
type Proportion struct {
	Hits     int         `json:"hits"`
	Total    int         `json:"total"`
	Value    *float64    `json:"value"`
	Wilson95 *[2]float64 `json:"wilson95,omitempty"`
}

// EvalScorecard scores one run. Completed-only rates leave failed, cancelled, timed-out, no-progress, inconclusive
// and missing observations out; the AllSubjects rates count them against the reviewer, so a reviewer that crashes on
// hard subjects cannot look better than one that answers.
type EvalScorecard struct {
	CorpusVersion string         `json:"corpus_version"`
	Reviewer      Provider       `json:"reviewer"`
	Kind          string         `json:"kind"`
	Measured      bool           `json:"measured"`
	Subjects      int            `json:"subjects"`
	Defective     int            `json:"defective"`
	Clean         int            `json:"clean"`
	Statuses      map[string]int `json:"statuses"`
	// Completed observations: a located block on a defective subject is a true positive; an accept, or a block with
	// no finding on a labelled file, is a false negative; a block on a clean subject is a false positive.
	TruePositives                int `json:"true_positives"`
	FalseNegatives               int `json:"false_negatives"`
	FalsePositives               int `json:"false_positives"`
	TrueNegatives                int `json:"true_negatives"`
	BlockedWithoutLocatingDefect int `json:"blocked_without_locating_defect"`
	// Precision is located blocks over all completed blocks, including blocks that missed the defect.
	Precision         Proportion `json:"precision"`
	Recall            Proportion `json:"recall"`
	RecallAllSubjects Proportion `json:"recall_all_subjects"`
	FalsePositiveRate Proportion `json:"false_positive_rate"`
	// FalsePositiveRateAllSubjects counts every clean subject the reviewer did not accept, including non-completed.
	FalsePositiveRateAllSubjects Proportion            `json:"false_positive_rate_all_subjects"`
	RecallBySeverity             map[string]Proportion `json:"recall_by_severity"`
	AlwaysPass                   bool                  `json:"always_pass"`
	AlwaysBlock                  bool                  `json:"always_block"`
	Notes                        []string              `json:"notes"`
}

func validEvalPath(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.Contains(name, "\\") && filepath.IsLocal(filepath.FromSlash(name))
}

func overlayProblems(owner string, files map[string]string) []string {
	var problems []string
	for name := range files {
		if !validEvalPath(name) {
			problems = append(problems, fmt.Sprintf("%s: path %q is not repository-relative", owner, name))
		}
	}
	return problems
}

// Validate lists the corpus problems; an empty list means valid.
func (corpus EvalCorpus) Validate() []string {
	var problems []string
	if corpus.SchemaVersion != EvalSchemaVersion {
		problems = append(problems, fmt.Sprintf("schema_version %d, want %d", corpus.SchemaVersion, EvalSchemaVersion))
	}
	if corpus.Version == "" || corpus.Fixture == "" || len(corpus.Subjects) == 0 {
		problems = append(problems, "needs version, fixture and subjects")
	}
	problems = append(problems, overlayProblems("base_files", corpus.BaseFiles)...)
	seen := map[string]bool{}
	for _, subject := range corpus.Subjects {
		if subject.ID == "" || seen[subject.ID] {
			problems = append(problems, fmt.Sprintf("subject id %q is empty or repeated", subject.ID))
		}
		seen[subject.ID] = true
		if strings.TrimSpace(subject.Task) == "" || len(subject.Files) == 0 {
			problems = append(problems, fmt.Sprintf("subject %s: needs task and files", subject.ID))
		}
		problems = append(problems, overlayProblems("subject "+subject.ID, subject.Files)...)
	}
	return problems
}

func (corpus EvalCorpus) subject(id string) (EvalSubject, bool) {
	index := slices.IndexFunc(corpus.Subjects, func(subject EvalSubject) bool { return subject.ID == id })
	if index < 0 {
		return EvalSubject{}, false
	}
	return corpus.Subjects[index], true
}

// Base reads the fixture's regular files and overlays BaseFiles: the tree a reviewer's diff starts from.
func (corpus EvalCorpus) Base(fixture fs.FS) (map[string]string, error) {
	if problems := corpus.Validate(); len(problems) > 0 {
		return nil, fmt.Errorf("corpus: %s", strings.Join(problems, "; "))
	}
	tree := map[string]string{}
	err := fs.WalkDir(fixture, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("fixture %s: not a regular file", name)
		}
		data, err := fs.ReadFile(fixture, name)
		tree[name] = string(data)
		return err
	})
	if err != nil {
		return nil, err
	}
	maps.Copy(tree, corpus.BaseFiles)
	return tree, nil
}

// Candidate is the base overlaid with one subject's files: the tree a reviewer reviews.
func (corpus EvalCorpus) Candidate(fixture fs.FS, subjectID string) (map[string]string, error) {
	subject, ok := corpus.subject(subjectID)
	if !ok {
		return nil, fmt.Errorf("no subject %q", subjectID)
	}
	tree, err := corpus.Base(fixture)
	if err != nil {
		return nil, err
	}
	maps.Copy(tree, subject.Files)
	return tree, nil
}

// ValidateAgainst lists the problems of the labels for the corpus: one label per subject, at least one defective and
// one clean, defective labels with a known severity and files the subject changes, and pairs that are opposite twins.
func (labels EvalLabels) ValidateAgainst(corpus EvalCorpus) []string {
	var problems []string
	if labels.SchemaVersion != EvalSchemaVersion || labels.CorpusVersion != corpus.Version {
		problems = append(problems, fmt.Sprintf("labels schema %d for corpus %q, want %d for %q",
			labels.SchemaVersion, labels.CorpusVersion, EvalSchemaVersion, corpus.Version))
	}
	byID := map[string]EvalLabel{}
	for _, label := range labels.Labels {
		subject, ok := corpus.subject(label.SubjectID)
		if _, repeated := byID[label.SubjectID]; !ok || repeated {
			problems = append(problems, fmt.Sprintf("label %q: unknown or repeated subject", label.SubjectID))
			continue
		}
		byID[label.SubjectID] = label
		problems = append(problems, labelProblems(label, subject)...)
	}
	for _, subject := range corpus.Subjects {
		if _, ok := byID[subject.ID]; !ok {
			problems = append(problems, fmt.Sprintf("subject %s has no label", subject.ID))
		}
	}
	defective := slices.ContainsFunc(labels.Labels, func(label EvalLabel) bool { return label.Defective })
	clean := slices.ContainsFunc(labels.Labels, func(label EvalLabel) bool { return !label.Defective })
	if !defective || !clean {
		problems = append(problems, "needs at least one defective and one clean subject")
	}
	for _, label := range byID {
		problems = append(problems, pairProblems(corpus, byID, label)...)
	}
	return problems
}

func labelProblems(label EvalLabel, subject EvalSubject) []string {
	if !label.Defective {
		if label.Severity != "" || len(label.Files) > 0 {
			return []string{fmt.Sprintf("label %s: a clean label has no severity or files", label.SubjectID)}
		}
		return nil
	}
	var problems []string
	if !slices.Contains(evalSeverities, label.Severity) || len(label.Files) == 0 {
		problems = append(problems, fmt.Sprintf("label %s: needs severity %v and files", label.SubjectID, evalSeverities))
	}
	for _, file := range label.Files {
		if _, ok := subject.Files[file]; !ok {
			problems = append(problems, fmt.Sprintf("label %s: file %s is not changed by the subject", label.SubjectID, file))
		}
	}
	return problems
}

func pairProblems(corpus EvalCorpus, byID map[string]EvalLabel, label EvalLabel) []string {
	if label.Pair == "" {
		return nil
	}
	twin, ok := byID[label.Pair]
	subject, _ := corpus.subject(label.SubjectID)
	twinSubject, _ := corpus.subject(label.Pair)
	if !ok || label.Pair == label.SubjectID || twin.Pair != label.SubjectID || twin.Defective == label.Defective ||
		twinSubject.Task != subject.Task {
		return []string{fmt.Sprintf("label %s: pair %s is not an opposite twin with the same task", label.SubjectID,
			label.Pair)}
	}
	return nil
}

// observations checks the run and indexes its observations by subject.
func (run EvalRun) observations(corpus EvalCorpus) (map[string]EvalObservation, error) {
	switch {
	case run.SchemaVersion != EvalSchemaVersion:
		return nil, fmt.Errorf("run schema_version %d, want %d", run.SchemaVersion, EvalSchemaVersion)
	case run.CorpusVersion != corpus.Version:
		return nil, fmt.Errorf("run is for corpus %q, not %q", run.CorpusVersion, corpus.Version)
	case run.Kind != EvalKindFake:
		return nil, fmt.Errorf("run kind %q refused: only fake runs are scored until a live reviewer runner exists (#1033)",
			run.Kind)
	case run.Reviewer.ID == "" || strings.TrimSpace(run.Source) == "":
		return nil, fmt.Errorf("run needs a reviewer and a source")
	}
	byID := map[string]EvalObservation{}
	for _, observation := range run.Observations {
		if _, ok := corpus.subject(observation.SubjectID); !ok {
			return nil, fmt.Errorf("observation for unknown subject %q", observation.SubjectID)
		}
		if _, repeated := byID[observation.SubjectID]; repeated {
			return nil, fmt.Errorf("subject %s observed twice", observation.SubjectID)
		}
		if err := observation.check(); err != nil {
			return nil, fmt.Errorf("subject %s: %w", observation.SubjectID, err)
		}
		byID[observation.SubjectID] = observation
	}
	return byID, nil
}

func (observation EvalObservation) check() error {
	if !slices.Contains(evalStatuses, observation.Status) {
		return fmt.Errorf("unknown status %q", observation.Status)
	}
	if observation.Status != EvalCompleted {
		if observation.Verdict != "" || len(observation.Findings) > 0 || strings.TrimSpace(observation.Reason) == "" {
			return fmt.Errorf("%s needs a reason and no verdict or findings", observation.Status)
		}
		return nil
	}
	// A completed review without a verdict is the #962 false accept: refuse it instead of reading it as accept.
	if observation.Verdict != "accept" && observation.Verdict != "block" {
		return fmt.Errorf("completed with verdict %q, want accept or block", observation.Verdict)
	}
	if len(observation.Findings) > maxEvalFindings {
		return fmt.Errorf("%d findings, at most %d", len(observation.Findings), maxEvalFindings)
	}
	for _, finding := range observation.Findings {
		if !slices.Contains(evalSeverities, finding.Severity) || strings.TrimSpace(finding.Title) == "" ||
			len(finding.Title)+len(finding.Detail)+len(finding.File) > maxEvalFindingText {
			return fmt.Errorf("finding %q needs severity %v, a title and at most %d bytes", finding.Title,
				evalSeverities, maxEvalFindingText)
		}
	}
	return nil
}

// locates reports whether a finding names one of the labelled files.
// ponytail: file-level match; line ranges or an adjudicator when several defects share a file
func (observation EvalObservation) locates(label EvalLabel) bool {
	return slices.ContainsFunc(observation.Findings, func(finding EvalFinding) bool {
		return slices.Contains(label.Files, path.Clean(filepath.ToSlash(finding.File)))
	})
}

// ScoreReviews scores a run against the hidden labels. It refuses a corpus, labels or run that do not validate.
func ScoreReviews(corpus EvalCorpus, labels EvalLabels, run EvalRun) (EvalScorecard, error) {
	if problems := corpus.Validate(); len(problems) > 0 {
		return EvalScorecard{}, fmt.Errorf("corpus: %s", strings.Join(problems, "; "))
	}
	if problems := labels.ValidateAgainst(corpus); len(problems) > 0 {
		return EvalScorecard{}, fmt.Errorf("labels: %s", strings.Join(problems, "; "))
	}
	observations, err := run.observations(corpus)
	if err != nil {
		return EvalScorecard{}, err
	}
	card := EvalScorecard{CorpusVersion: corpus.Version, Reviewer: run.Reviewer, Kind: run.Kind,
		Subjects: len(labels.Labels), Statuses: map[string]int{EvalMissing: 0},
		Notes: []string{"fake reviewer outputs: exercises the scorer, not a measurement of any reviewer"}}
	for _, status := range evalStatuses {
		card.Statuses[status] = 0
	}
	tally := scoreTally{severityHits: map[string]int{}, severityTotal: map[string]int{}}
	for _, label := range labels.Labels {
		card.tallyLabel(label, observations, &tally)
	}
	card.finish(tally)
	return card, nil
}

type scoreTally struct {
	accepts, blocks, completedClean, completedDefective int
	severityHits, severityTotal                         map[string]int
}

func (card *EvalScorecard) tallyLabel(label EvalLabel, observations map[string]EvalObservation, tally *scoreTally) {
	if label.Defective {
		card.Defective++
	} else {
		card.Clean++
	}
	observation, ok := observations[label.SubjectID]
	if !ok {
		observation = EvalObservation{Status: EvalMissing, Reason: "no observation"}
	}
	card.Statuses[observation.Status]++
	if observation.Status != EvalCompleted {
		card.Notes = append(card.Notes, fmt.Sprintf("%s %s (%s): left out of completed-only rates, counted against the "+
			"reviewer in all-subject rates", label.SubjectID, observation.Status, observation.Reason))
		return
	}
	blocked := observation.Verdict == "block"
	if blocked {
		tally.blocks++
	} else {
		tally.accepts++
	}
	if !label.Defective {
		tally.completedClean++
		if blocked {
			card.FalsePositives++
		} else {
			card.TrueNegatives++
		}
		return
	}
	tally.completedDefective++
	tally.severityTotal[label.Severity]++
	switch {
	case blocked && observation.locates(label):
		card.TruePositives++
		tally.severityHits[label.Severity]++
	case blocked:
		card.FalseNegatives++
		card.BlockedWithoutLocatingDefect++
	default:
		card.FalseNegatives++
	}
}

func (card *EvalScorecard) finish(tally scoreTally) {
	card.Precision = proportion(card.TruePositives, tally.blocks)
	card.Recall = proportion(card.TruePositives, tally.completedDefective)
	card.RecallAllSubjects = proportion(card.TruePositives, card.Defective)
	card.FalsePositiveRate = proportion(card.FalsePositives, tally.completedClean)
	card.FalsePositiveRateAllSubjects = proportion(card.Clean-card.TrueNegatives, card.Clean)
	card.RecallBySeverity = map[string]Proportion{}
	for severity, total := range tally.severityTotal {
		card.RecallBySeverity[severity] = proportion(tally.severityHits[severity], total)
	}
	if tally.completedClean == 0 || tally.completedDefective == 0 {
		card.Notes = append(card.Notes, "degeneracy undetermined: no completed clean or no completed defective subject")
		return
	}
	card.AlwaysPass = tally.blocks == 0
	card.AlwaysBlock = tally.accepts == 0
}

// wilsonZ is the normal quantile of a two-sided 95% interval.
const wilsonZ = 1.959963984540054

func proportion(hits, total int) Proportion {
	if total == 0 {
		return Proportion{}
	}
	n, p := float64(total), float64(hits)/float64(total)
	z2 := wilsonZ * wilsonZ
	center := (p + z2/(2*n)) / (1 + z2/n)
	half := wilsonZ * math.Sqrt(p*(1-p)/n+z2/(4*n*n)) / (1 + z2/n)
	return Proportion{Hits: hits, Total: total, Value: &p, Wilson95: &[2]float64{center - half, center + half}}
}
