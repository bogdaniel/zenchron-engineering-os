package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review-classify-checks wire contract (#34). Chronwarden gives the meaning of the CI check results the host admitted for
// one head: a class per name and an aggregate. The host names the checks the base requires and translates its CI provider's
// conclusions into the outcome vocabulary; an unknown outcome is refused here, never mapped. This file encodes those facts,
// runs the command and admits only an answer that matches them. The mapping of these classes onto a review decision is not
// part of this command.

const (
	maxRequiredChecks = 64
	maxCheckResults   = 256
	maxCheckName      = 128
)

var (
	checkOutcomes  = []string{"succeeded", "failed", "cancelled", "skipped", "neutral", "stale", "timed-out", "startup-failure", "action-required", "pending"}
	checkClasses   = []string{"passed", "failed", "failed-optional", "not-run", "infrastructure", "needs-person", "pending", "missing", "not-evidence"}
	checkAggregate = []string{"passed", "failed", "no-verdict"}
)

// CheckOutcome is one reported result. Head is the commit the result is bound to, or empty for none (sent as "-").
type CheckOutcome struct{ Outcome, Head, Name string }

// CheckRequest is a review-classify-checks request for the subject Head. Required names the checks the base requires; a
// result for any other name is an optional check.
type CheckRequest struct {
	Request  string
	Head     string
	Required []string
	Results  []CheckOutcome
}

// CheckLine is one name's classification. Requirement is "required" or "optional"; Finding is set only for a required
// failure.
type CheckLine struct {
	Name, Requirement, Class string
	Finding                  bool
}

// CheckClassification is a validated review-classify-checks response. Status is "accepted", "rejected" or "error"; Aggregate
// and Checks are set only when accepted.
type CheckClassification struct {
	Status    string
	Code      string
	Aggregate string
	Checks    []CheckLine
}

// Passed is true only for an admitted "passed" aggregate. A refusal, a failed run and every other aggregate are not a pass.
func (classification CheckClassification) Passed() bool {
	return classification.Status == "accepted" && classification.Aggregate == "passed"
}

// Encode renders the request exactly as the protocol specifies, refusing what the core would refuse before anything runs.
func (request CheckRequest) Encode() ([]byte, error) {
	if !isHex(request.Head, 40) {
		return nil, errors.New("chronwarden: classify-checks needs a 40-digit lowercase subject head")
	}
	if len(request.Required) > maxRequiredChecks || len(request.Results) > maxCheckResults {
		return nil, errors.New("chronwarden: too many checks for classify-checks")
	}
	var lines []string
	seen := make(map[string]bool, len(request.Required))
	for _, name := range request.Required {
		if err := checkName(name); err != nil {
			return nil, err
		}
		if seen[name] {
			return nil, fmt.Errorf("chronwarden: required check %q is repeated", name)
		}
		seen[name] = true
		lines = append(lines, "required "+name)
	}
	for _, result := range request.Results {
		if !slices.Contains(checkOutcomes, result.Outcome) {
			return nil, fmt.Errorf("chronwarden: unknown check outcome %q", result.Outcome)
		}
		head := result.Head
		if head == "" {
			head = "-"
		} else if !isHex(head, 40) {
			return nil, fmt.Errorf("chronwarden: check %q has a head that is not 40 lowercase hex", result.Name)
		}
		if err := checkName(result.Name); err != nil {
			return nil, err
		}
		lines = append(lines, "check "+result.Outcome+" "+head+" "+result.Name)
	}
	return encode([][2]string{{"request", request.Request}, {"head", request.Head}}, lines)
}

// checkName accepts 1 to 128 printable ASCII bytes with no leading or trailing space, the core's name rule.
func checkName(name string) error {
	valid := len(name) >= 1 && len(name) <= maxCheckName && name[0] != ' ' && name[len(name)-1] != ' '
	for index := 0; valid && index < len(name); index++ {
		valid = name[index] >= ' ' && name[index] <= '~'
	}
	if !valid {
		return fmt.Errorf("chronwarden: check name %q is not 1-128 printable ASCII without edge spaces", name)
	}
	return nil
}

// ParseChecks validates a review-classify-checks response to the request with the given id.
func ParseChecks(data []byte, request string) (CheckClassification, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return CheckClassification{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return CheckClassification{Status: status, Code: code}, err
	}
	if len(body) < 1 {
		return CheckClassification{}, errors.New("chronwarden: classification has no aggregate line")
	}
	aggregate, ok := strings.CutPrefix(body[0], "aggregate ")
	if !ok || !slices.Contains(checkAggregate, aggregate) {
		return CheckClassification{}, fmt.Errorf("chronwarden: malformed aggregate line %q", body[0])
	}
	classification := CheckClassification{Status: status, Aggregate: aggregate}
	last := ""
	for _, line := range body[1:] {
		fields := strings.SplitN(line, " ", 5)
		if len(fields) != 5 || fields[0] != "check" || !slices.Contains([]string{"required", "optional"}, fields[1]) ||
			!slices.Contains(checkClasses, fields[2]) || !slices.Contains([]string{"finding", "no-finding"}, fields[3]) ||
			checkName(fields[4]) != nil {
			return CheckClassification{}, fmt.Errorf("chronwarden: malformed classification line %q", line)
		}
		if last != "" && fields[4] <= last {
			return CheckClassification{}, fmt.Errorf("chronwarden: classification name %q is repeated or out of order", fields[4])
		}
		last = fields[4]
		classification.Checks = append(classification.Checks, CheckLine{
			Name: fields[4], Requirement: fields[1], Class: fields[2], Finding: fields[3] == "finding",
		})
	}
	return classification, nil
}

// ClassifyChecks runs "binary review classify-checks" once, under the same bounds and fail-closed rules as Decide. A nil
// error does not make the classification a pass: callers must use Passed.
func ClassifyChecks(ctx context.Context, binary *Binary, request CheckRequest) (CheckClassification, error) {
	encoded, err := request.Encode()
	if err != nil {
		return CheckClassification{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "classify-checks"}, encoded)
	if err != nil {
		return CheckClassification{}, err
	}
	classification, err := ParseChecks(stdout, request.Request)
	if err != nil {
		return CheckClassification{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[classification.Status] != exitCode {
		return CheckClassification{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, classification.Status)
	}
	if classification.Status == "accepted" {
		if err := request.admits(classification); err != nil {
			return CheckClassification{}, err
		}
	}
	return classification, nil
}

// admits checks that the answer covers exactly the names the request named, that each line is consistent with the request's
// results for the subject head, and that the aggregate is the one its own lines imply. A pass needs every subject-head result
// of every required name to have succeeded, so a substituted binary cannot report a pass the request does not support.
func (request CheckRequest) admits(classification CheckClassification) error {
	names := request.names()
	if len(classification.Checks) != len(names) {
		return fmt.Errorf("chronwarden: classification covers %d names, the request named %d", len(classification.Checks), len(names))
	}
	anyFailed, allPassed := false, len(request.Required) > 0
	for index, line := range classification.Checks {
		if line.Name != names[index] {
			return fmt.Errorf("chronwarden: classification names %q, want %q", line.Name, names[index])
		}
		required := slices.Contains(request.Required, line.Name)
		if (line.Requirement == "required") != required {
			return fmt.Errorf("chronwarden: check %q is %s in the answer but not in the request", line.Name, line.Requirement)
		}
		if line.Finding != (required && line.Class == "failed") {
			return fmt.Errorf("chronwarden: check %q carries an inconsistent finding flag", line.Name)
		}
		if line.Class == "passed" && !request.allSubjectResultsSucceeded(line.Name) {
			return fmt.Errorf("chronwarden: check %q is reported passed, but the request does not show it succeeded on the subject", line.Name)
		}
		if line.Class == "failed" && !request.hasSubjectFailure(line.Name) {
			return fmt.Errorf("chronwarden: check %q is reported failed, but the request shows no failure on the subject", line.Name)
		}
		if required {
			anyFailed = anyFailed || line.Class == "failed"
			allPassed = allPassed && line.Class == "passed"
		}
	}
	expected := "no-verdict"
	switch {
	case anyFailed:
		expected = "failed"
	case allPassed:
		expected = "passed"
	}
	if classification.Aggregate != expected {
		return fmt.Errorf("chronwarden: aggregate %s contradicts its checks, which give %s", classification.Aggregate, expected)
	}
	return nil
}

// names is the sorted set of required names and every name a result reports: the lines the core must answer, one per name.
func (request CheckRequest) names() []string {
	set := slices.Clone(request.Required)
	for _, result := range request.Results {
		set = append(set, result.Name)
	}
	slices.Sort(set)
	return slices.Compact(set)
}

// subjectResults are the results bound to the subject head for one name. Results on another head, or on none, are not evidence.
func (request CheckRequest) subjectResults(name string) []CheckOutcome {
	var results []CheckOutcome
	for _, result := range request.Results {
		if result.Name == name && result.Head == request.Head {
			results = append(results, result)
		}
	}
	return results
}

func (request CheckRequest) allSubjectResultsSucceeded(name string) bool {
	results := request.subjectResults(name)
	for _, result := range results {
		if result.Outcome != "succeeded" {
			return false
		}
	}
	return len(results) > 0
}

func (request CheckRequest) hasSubjectFailure(name string) bool {
	return slices.ContainsFunc(request.subjectResults(name), func(result CheckOutcome) bool { return result.Outcome == "failed" })
}
