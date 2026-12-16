package benchmark

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// CaseFile is one benchmarks/cases-v1 case: its task text, or the two tasks of a two-step protocol, and the hidden
// acceptance tests applied to every candidate after the arm finishes.
type CaseFile struct {
	CaseID        string `json:"case_id"`
	CorpusVersion string `json:"corpus_version"`
	Task          string `json:"task"`
	// InitialTask then ChangedTask run in the same repository (requirement change).
	InitialTask string `json:"initial_task"`
	ChangedTask string `json:"changed_task"`
	// FirstTask and SecondTask run in two fresh repositories; the second is measured (knowledge reuse).
	FirstTask   string            `json:"first_task"`
	SecondTask  string            `json:"second_task"`
	HiddenTests map[string]string `json:"hidden_acceptance_tests"`
}

// ReadCaseFile reads and checks a case file.
func ReadCaseFile(name string) (CaseFile, error) {
	var item CaseFile
	data, err := os.ReadFile(name)
	if err != nil {
		return item, err
	}
	if err := json.Unmarshal(data, &item); err != nil {
		return item, fmt.Errorf("%s: %w", name, err)
	}
	if item.CaseID == "" || item.CorpusVersion == "" || len(item.HiddenTests) == 0 {
		return item, fmt.Errorf("%s: needs case_id, corpus_version and hidden_acceptance_tests", name)
	}
	for file := range item.HiddenTests {
		if !filepath.IsLocal(file) {
			return item, fmt.Errorf("%s: hidden test path %q is not repository-relative", name, file)
		}
	}
	if len(item.DirectSteps()) == 0 {
		return item, fmt.Errorf("%s: no task", name)
	}
	return item, nil
}

// DirectStep is one agent run of the direct arm. Fresh starts it in a new repository; Measured counts it.
type DirectStep struct {
	Task     string
	Fresh    bool
	Measured bool
}

// DirectSteps is the protocol the case file implies: initial then changed task in one repository, first and second
// task in two fresh repositories measuring only the second, or the single task.
func (item CaseFile) DirectSteps() []DirectStep {
	switch {
	case item.InitialTask != "" && item.ChangedTask != "":
		return []DirectStep{{item.InitialTask, true, true}, {item.ChangedTask, false, true}}
	case item.FirstTask != "" && item.SecondTask != "":
		return []DirectStep{{item.FirstTask, true, false}, {item.SecondTask, true, true}}
	case item.Task != "":
		return []DirectStep{{item.Task, true, true}}
	}
	return nil
}

// OwnedPaths are the directories the hidden tests touch, which the single producer owns.
func (item CaseFile) OwnedPaths() []string {
	var owned []string
	for file := range item.HiddenTests {
		dir := path.Dir(filepath.ToSlash(file)) + "/"
		if dir == "./" {
			dir = path.Base(file)
		}
		owned = append(owned, dir)
	}
	slices.Sort(owned)
	return slices.Compact(owned)
}

// WriteHiddenTests writes the case's hidden acceptance tests into a checkout.
// The checkout holds an agent's candidate, which may contain symbolic links, so writes go through an os.Root and
// cannot leave dir.
func (item CaseFile) WriteHiddenTests(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for file, content := range item.HiddenTests {
		if err := root.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := root.WriteFile(file, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Usage is the token usage summed over Codex CLI turn.completed events. A counter is nil when any turn did not
// report it, or when no turn completed: a missing measurement is unknown, never zero (#955). Turns is how many
// turn.completed events were read.
type Usage struct {
	InputTokens, CachedInputTokens, OutputTokens *int64
	Turns                                        int
}

// addMeasured adds value to *total, and makes the total unknown for good once a turn does not report the counter,
// reports it negative, or the sum would overflow.
func addMeasured(total **int64, value *int64) {
	if *total == nil {
		return
	}
	if value == nil || *value < 0 || *value > math.MaxInt64-**total {
		*total = nil
		return
	}
	sum := **total + *value
	*total = &sum
}

// maxCodexEventLine is the longest codex exec --json line read; a longer one ends the stream as incomplete.
const maxCodexEventLine = 64 << 20

// ParseCodexUsage sums the usage of every turn.completed event of codex exec --json output. Lines that are not JSON
// objects (Codex prints some diagnostics) and events of other types are skipped. Every counter is unknown when a turn
// started but never completed, or when the stream's completeness is lost: an object line that cannot be read (it may
// have been a turn), a turn.completed whose usage does not decode, or a read error such as an over-limit line (#955).
func ParseCodexUsage(jsonl []byte) Usage {
	zero := func() *int64 { return new(int64) }
	usage := Usage{InputTokens: zero(), CachedInputTokens: zero(), OutputTokens: zero()}
	started, complete := 0, true
	scanner := bufio.NewScanner(bytes.NewReader(jsonl))
	scanner.Buffer(make([]byte, 0, 1<<20), maxCodexEventLine)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &head) != nil {
			if bytes.HasPrefix(line, []byte("{")) {
				complete = false
			}
			continue
		}
		if head.Type == "turn.started" {
			started++
		}
		if head.Type != "turn.completed" {
			continue
		}
		usage.Turns++
		var event struct {
			Usage *struct {
				InputTokens       *int64 `json:"input_tokens"`
				CachedInputTokens *int64 `json:"cached_input_tokens"`
				OutputTokens      *int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(line, &event) != nil {
			complete = false
			continue
		}
		if event.Usage == nil {
			usage.InputTokens, usage.CachedInputTokens, usage.OutputTokens = nil, nil, nil
			continue
		}
		addMeasured(&usage.InputTokens, event.Usage.InputTokens)
		addMeasured(&usage.CachedInputTokens, event.Usage.CachedInputTokens)
		addMeasured(&usage.OutputTokens, event.Usage.OutputTokens)
	}
	if scanner.Err() != nil || !complete || usage.Turns == 0 || started > usage.Turns {
		usage.InputTokens, usage.CachedInputTokens, usage.OutputTokens = nil, nil, nil
	}
	return usage
}

// SingleProducerPlan is the governed single-producer operator plan: one producer owning the hidden tests' paths, an
// independent review of its candidate, integration, and an independent review of the integrated candidate.
func (item CaseFile) SingleProducerPlan(producer, reviewer string) map[string]any {
	unit := func(key, kind, title, agent string, dependsOn ...string) map[string]any {
		fields := map[string]any{"key": key, "kind": kind, "title": title, "instructions": item.Task,
			"depends_on": append([]string{}, dependsOn...)}
		if agent != "" {
			fields["agent_id"] = agent
		}
		return fields
	}
	produce := unit("produce", "produce", "Implement the change", producer)
	produce["owns"] = item.OwnedPaths()
	return map[string]any{"summary": "Benchmark " + item.CaseID + ": single producer", "max_parallel": 1,
		"units": []map[string]any{produce,
			unit("review", "review", "Review the candidate", reviewer, "produce"),
			unit("integrate", "integrate", "Integrate", "", "review"),
			unit("review-integrated", "review", "Review the integrated candidate", reviewer, "integrate")}}
}

// Acceptance is the outcome of the hidden acceptance tests on one candidate.
type Acceptance struct {
	Passed bool
	// Output is the failing step's output, empty when every step passed.
	Output string
}

// Record adds the acceptance outcome to a result: one criterion, met when every step passed.
func (acceptance Acceptance) Record(result *Result) {
	criteria, met := 1, 0
	if acceptance.Passed {
		met = 1
	}
	result.Measurements.AcceptanceCriteria, result.Measurements.AcceptanceMet = &criteria, &met
	verdict := "pass"
	if !acceptance.Passed {
		verdict = "fail"
		result.Notes = append(result.Notes, "hidden acceptance output: "+acceptance.Output)
	}
	result.Outcome += "; hidden acceptance " + verdict
}

// DirectResult builds the direct-arm result from the measured runs.
func DirectResult(item CaseFile, base string, provider Provider, seconds float64, runs []Usage,
	candidate string) Result {
	result := Result{SchemaVersion: SchemaVersion, CorpusVersion: item.CorpusVersion, CaseID: item.CaseID,
		Mode: ModeDirectAgent, Stage: StageCandidate, BaseCommit: base, Providers: []Provider{provider},
		Outcome: "candidate " + candidate,
		Source:  "zenchron-benchmark direct: codex exec --json --sandbox workspace-write"}
	agentRuns, concurrency, reviews := len(runs), 1, 0
	result.Measurements = Measurements{WallClockSeconds: &seconds, AgentRuns: &agentRuns, MaxConcurrency: &concurrency,
		ReviewRounds: &reviews}
	result.Notes = append(result.Notes, "cost not reported by Codex CLI", "no review inside the direct arm")
	zero := func() *int64 { return new(int64) }
	total := Usage{InputTokens: zero(), CachedInputTokens: zero(), OutputTokens: zero()}
	for _, run := range runs {
		addMeasured(&total.InputTokens, run.InputTokens)
		addMeasured(&total.CachedInputTokens, run.CachedInputTokens)
		addMeasured(&total.OutputTokens, run.OutputTokens)
	}
	if total.InputTokens == nil {
		total.CachedInputTokens = nil // cached input is a part of input; alone it cannot be validated
	}
	if total.InputTokens == nil || total.CachedInputTokens == nil || total.OutputTokens == nil {
		result.Notes = append(result.Notes, "a codex run did not report every token counter; those counters left unknown")
	}
	result.Measurements.InputTokens = total.InputTokens
	result.Measurements.CachedInputTokens = total.CachedInputTokens
	result.Measurements.OutputTokens = total.OutputTokens
	return result
}
