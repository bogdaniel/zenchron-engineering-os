package workerapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

// ExecutionClaimPath is where a registered worker asks for one independent execution it may run.
const ExecutionClaimPath = "/api/v1/workers/%s/executions/claim"

// ExecutionOutputPath is where the worker that claimed an execution uploads its output, given the worker and receipt ids.
// The worker builds its request from this and the host's production tests drive the real router through it, so the two
// cannot drift apart.
const ExecutionOutputPath = "/api/v1/workers/%s/executions/%s/output"

// ExecutionOracleDigestDomain tags the oracle digest so it can never equal another kind of digest.
const ExecutionOracleDigestDomain = "zenchron/frozen-oracle/1\n"

// MaxExecutionOutputBytes is the most raw output a worker uploads. It is base64 inside a JSON body of at most
// MaxJSONRequestBodySize bytes, so 700 KiB (about 934 KiB encoded) is the largest that always fits.
const MaxExecutionOutputBytes = 700 << 10

var goTestName = regexp.MustCompile(`^Test([A-Z0-9_][A-Za-z0-9_]*)?$`)

// ValidTestName reports whether the name is a Go test function name: Test, optionally followed by something that does
// not start with a lowercase letter. The worker builds its -run pattern from these, so nothing else reaches it.
func ValidTestName(name string) bool { return goTestName.MatchString(name) }

// SafeOraclePath accepts only a clean repository-relative Go test file path that cannot reach Git metadata or leave
// the checkout. The host checks it when the oracle is authored; the worker checks it again before writing the file.
func SafeOraclePath(value string) bool {
	if value == "" || strings.ContainsRune(value, '\\') || path.IsAbs(value) || path.Clean(value) != value ||
		!strings.HasSuffix(value, "_test.go") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(value, "/"), func(part string) bool {
		return part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git")
	})
}

// Why a worker ran nothing for an oracle it accepted.
const (
	NotTestedTestMain       = "test-main"
	NotTestedTimeout        = "timeout"
	NotTestedOutputOverflow = "output-overflow"
)

// ValidNotTestedReason reports whether reason is one of the closed set.
func ValidNotTestedReason(reason string) bool {
	return reason == NotTestedTestMain || reason == NotTestedTimeout || reason == NotTestedOutputOverflow
}

// NotTestedOutput is the test event stream a worker reports when it declines to run an oracle: every required test
// skipped. It is a claim that nothing was executed, never evidence that anything passed. The package names the receipt,
// so two executions that ran nothing do not share one output digest (the host keys a captured artifact by it).
func NotTestedOutput(receiptID string, tests []string) []byte {
	var out bytes.Buffer
	events := json.NewEncoder(&out)
	pkg := "zenchron.not-tested/" + receiptID
	for _, test := range tests {
		_ = events.Encode(map[string]string{"Action": "run", "Package": pkg, "Test": test})
		_ = events.Encode(map[string]string{"Action": "skip", "Package": pkg, "Test": test})
	}
	_ = events.Encode(map[string]string{"Action": "skip", "Package": pkg})
	return out.Bytes()
}

// ExecutionOracle is every field that defines a frozen oracle. Its digest is computed by the host when the oracle is
// authored and by the worker before it runs the bytes, from this one encoding.
type ExecutionOracle struct {
	Repository     string   `json:"repository"`
	CheckID        string   `json:"check_id"`
	FindingLineage string   `json:"finding_lineage"`
	Runner         string   `json:"runner"`
	Path           string   `json:"path"`
	Intent         string   `json:"intent"`
	Tests          []string `json:"tests"`
	Content        []byte   `json:"content"`
}

// OracleDigest is the SHA-256 over the domain tag and the canonical JSON of the oracle, as lowercase hex. It is empty
// only if the oracle cannot be encoded.
func OracleDigest(oracle ExecutionOracle) string {
	encoded, err := json.Marshal(oracle)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(ExecutionOracleDigestDomain), encoded...))
	return hex.EncodeToString(sum[:])
}

// ExecutionSubject is the exact candidate an execution is bound to.
type ExecutionSubject struct {
	Repository string `json:"repository"`
	Target     string `json:"target"`
	Head       string `json:"head"`
	Base       string `json:"base"`
	MergeBase  string `json:"merge_base"`
	Tree       string `json:"tree"`
}

// ExecutionCommand is one assignment: run the frozen oracle against the exact candidate and upload the raw output. The
// worker verifies the oracle bytes against OracleDigest and the checkout against Subject.Tree before it runs anything.
type ExecutionCommand struct {
	ReceiptID      string           `json:"receipt_id"`
	Subject        ExecutionSubject `json:"subject"`
	Oracle         ExecutionOracle  `json:"oracle"`
	OracleDigest   string           `json:"oracle_digest"`
	TimeoutSeconds int              `json:"timeout_seconds"`
}

// Test result statuses, as admitted receipts and manifests use them.
const (
	ExecutionPassed  = "passed"
	ExecutionFailed  = "failed"
	ExecutionSkipped = "skipped"
)

var errGoTestOutput = errors.New("go test -json output is incomplete or inconsistent")

// GoTestOutcomes derives the result of exactly the required top-level tests from raw go test -json output, so the host
// computes the manifest itself instead of trusting a worker's. It checks consistency, not authenticity: a candidate
// that prints test2json-shaped lines, or exits early, is a trust limit documented with the receipt slice.
//
// A test needs a run event and exactly one terminal event. A required test that never finished counts as failed only
// when the package itself failed (build error, panic, timeout); under a passing package it is an inconsistency. Output
// with no package result, more than one package, or a top-level test that was not required is refused.
func GoTestOutcomes(output []byte, required []string) ([]ExecutionTestOutcome, error) {
	wanted := make(map[string]bool, len(required))
	for _, name := range required {
		wanted[name] = true
	}
	type event struct{ Action, Package, Test string }
	var pkg, packageResult string
	started, finished := map[string]bool{}, map[string]string{}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var next event
		err := decoder.Decode(&next)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errGoTestOutput, err)
		}
		if next.Package == "" { // build events carry an ImportPath, not a Package
			continue
		}
		if pkg != "" && pkg != next.Package {
			return nil, fmt.Errorf("%w: more than one package", errGoTestOutput)
		}
		pkg = next.Package
		if next.Test == "" {
			if isTerminalAction(next.Action) {
				if packageResult != "" {
					return nil, fmt.Errorf("%w: repeated package result", errGoTestOutput)
				}
				packageResult = next.Action
			}
			continue
		}
		if strings.Contains(next.Test, "/") { // a subtest rolls up into its parent
			continue
		}
		if !wanted[next.Test] {
			return nil, fmt.Errorf("%w: unrequested test %q", errGoTestOutput, next.Test)
		}
		switch {
		case next.Action == "run":
			started[next.Test] = true
		case isTerminalAction(next.Action):
			if _, repeated := finished[next.Test]; repeated {
				return nil, fmt.Errorf("%w: repeated result for %q", errGoTestOutput, next.Test)
			}
			finished[next.Test] = next.Action
		}
	}
	if packageResult == "" {
		return nil, fmt.Errorf("%w: no package result", errGoTestOutput)
	}
	outcomes := make([]ExecutionTestOutcome, 0, len(required))
	for _, name := range required {
		action, done := finished[name]
		switch {
		case done && started[name]:
			outcomes = append(outcomes, ExecutionTestOutcome{ID: name, Status: statusOf(action)})
		case done:
			return nil, fmt.Errorf("%w: %q has a result but no run", errGoTestOutput, name)
		case packageResult == "fail":
			outcomes = append(outcomes, ExecutionTestOutcome{ID: name, Status: ExecutionFailed})
		default:
			return nil, fmt.Errorf("%w: %q neither ran nor failed", errGoTestOutput, name)
		}
	}
	return outcomes, nil
}

func isTerminalAction(action string) bool {
	return action == "pass" || action == "fail" || action == "skip"
}

func statusOf(action string) string {
	switch action {
	case "pass":
		return ExecutionPassed
	case "fail":
		return ExecutionFailed
	default:
		return ExecutionSkipped
	}
}
