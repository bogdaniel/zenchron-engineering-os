package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review-derive-regression-obligations wire contract (#40). Chronwarden derives the carried regression obligations that bind
// a candidate from the failure-pattern records the host supplies. The host authenticates its history and decides what to do with
// the answer. This file encodes the derivation rule and admits only the obligation list the request implies. Clearing an
// obligation stays with review decide, so nothing here clears one.

const (
	regressionSchema   = "1"
	maxFailureRecords  = 200
	maxChangedPaths    = 1000
	maxScopeEntries    = 32
	maxFailureIDLength = 128
	changeComplete     = "complete"
	scopeUnknown       = "unknown-scope"
	impactUnknown      = "unknown-impact"
)

var (
	obligationChangeStatuses = []string{changeComplete, "unreadable", "over-bound"}
	failureOutcomes          = []string{"confirmed-defect", "missed-defect", "false-positive", "failed-repair"}
	derivingOutcomes         = []string{"confirmed-defect", "missed-defect", "failed-repair"}
	failureStatuses          = []string{"active", "corrected", "withdrawn", "stale", "superseded"}
	failureEvidence          = []string{"independent-execution", "person-observation"}
	derivationCodes          = []string{"unsupported-schema", "invalid-field", "invalid-path", "duplicate-path", "duplicate-record",
		"too-many-records", "too-many-paths", "missing-field", "unknown-field", "too-large", "malformed", "missing-end",
		"trailing-data", "not-utf8"}
)

// FailureRecord is one failure-pattern record. Check is empty for none. Scope is empty for none, which the core reads as an
// unknown scope that applies to every candidate.
type FailureRecord struct {
	ID, Head, Outcome, Status, Evidence, Check string
	Scope                                      []string
}

// RegressionRequest is a derive-regression-obligations request for Candidate. ChangeStatus is "complete" with Changed naming its
// files, or "unreadable" or "over-bound" with none.
type RegressionRequest struct {
	Request      string
	Candidate    string
	ChangeStatus string
	Changed      []string
	Failures     []FailureRecord
}

// Obligation is one applicable obligation. Check is empty when unbound; Reason is "overlap <path>", "unknown-scope" or
// "unknown-impact".
type Obligation struct {
	ID, Outcome, Head, Check, Reason string
}

// RegressionDerivation is a validated response. Status is "accepted" or "error"; Candidate and Obligations are set only when
// accepted.
type RegressionDerivation struct {
	Status      string
	Code        string
	Candidate   string
	Obligations []Obligation
}

// Encode renders the request exactly as the protocol specifies, refusing what the core would refuse before anything runs.
func (request RegressionRequest) Encode() ([]byte, error) {
	if err := request.check(); err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(request.Changed)+len(request.Failures))
	for _, path := range request.Changed {
		lines = append(lines, "changed "+path)
	}
	for _, failure := range request.Failures {
		lines = append(lines, failure.line())
	}
	fields := [][2]string{{"request", request.Request}, {"pattern-schema", regressionSchema}, {"candidate", request.Candidate},
		{"change-status", request.ChangeStatus}}
	return encode(fields, lines)
}

func (request RegressionRequest) check() error {
	if !isHex(request.Candidate, 40) {
		return errors.New("chronwarden: derive-regression-obligations needs a 40-digit lowercase candidate")
	}
	if !slices.Contains(obligationChangeStatuses, request.ChangeStatus) {
		return fmt.Errorf("chronwarden: unknown change status %q", request.ChangeStatus)
	}
	if request.ChangeStatus != changeComplete && len(request.Changed) != 0 {
		return errors.New("chronwarden: an unreadable or over-bound change names no paths")
	}
	if len(request.Changed) > maxChangedPaths || len(request.Failures) > maxFailureRecords {
		return errors.New("chronwarden: too many paths or failure records for derive-regression-obligations")
	}
	paths := map[string]bool{}
	for _, path := range request.Changed {
		if !validRepoPath(path) || paths[path] {
			return fmt.Errorf("chronwarden: changed path %q is invalid or repeated", path)
		}
		paths[path] = true
	}
	ids := map[string]bool{}
	for _, failure := range request.Failures {
		if err := failure.check(); err != nil {
			return err
		}
		if ids[failure.ID] {
			return fmt.Errorf("chronwarden: failure record %q is repeated", failure.ID)
		}
		ids[failure.ID] = true
	}
	return nil
}

func (failure FailureRecord) check() error {
	valid := validToken(failure.ID) && len(failure.ID) <= maxFailureIDLength && isHex(failure.Head, 40) &&
		slices.Contains(failureOutcomes, failure.Outcome) && slices.Contains(failureStatuses, failure.Status) &&
		slices.Contains(failureEvidence, failure.Evidence) && len(failure.Scope) <= maxScopeEntries
	if !valid {
		return fmt.Errorf("chronwarden: failure record %q is malformed", failure.ID)
	}
	if failure.Check == "-" || failure.Check != "" && (!validToken(failure.Check) || failure.Evidence != "independent-execution") {
		return fmt.Errorf("chronwarden: failure record %q names a check it cannot be bound to", failure.ID)
	}
	for _, entry := range failure.Scope {
		if entry == "-" || strings.Contains(entry, ",") || !validRepoPath(entry) {
			return fmt.Errorf("chronwarden: failure record %q has an invalid scope entry %q", failure.ID, entry)
		}
	}
	return nil
}

func (failure FailureRecord) line() string {
	scope := "-"
	if len(failure.Scope) > 0 {
		scope = strings.Join(failure.Scope, ",")
	}
	return strings.Join([]string{"failure", failure.ID, failure.Head, failure.Outcome, failure.Status, failure.Evidence,
		dashIfEmpty(failure.Check), scope}, " ")
}

// validRepoPath is a repository-relative path of normal segments: no leading slash, backslash, empty, "." or ".." segment.
func validRepoPath(path string) bool {
	if !validToken(path) || strings.HasPrefix(path, "/") || strings.Contains(path, "\\") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(path, "/"), func(segment string) bool {
		return segment == "" || segment == "." || segment == ".."
	})
}

// ParseRegressionObligations validates a derive-regression-obligations response to the request with the given id.
func ParseRegressionObligations(data []byte, request string) (RegressionDerivation, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return RegressionDerivation{}, err
	}
	switch status {
	case "accepted":
		return parseObligations(body)
	case "error":
		code, err := failureCodeIn(body, derivationCodes)
		return RegressionDerivation{Status: status, Code: code}, err
	}
	return RegressionDerivation{}, fmt.Errorf("chronwarden: derive-regression-obligations cannot answer status %q", status)
}

func parseObligations(body []string) (RegressionDerivation, error) {
	candidate, ok := "", len(body) > 0
	if ok {
		candidate, ok = strings.CutPrefix(body[0], "candidate ")
	}
	if !ok || !isHex(candidate, 40) {
		return RegressionDerivation{}, errors.New("chronwarden: derivation lacks a candidate line")
	}
	derivation := RegressionDerivation{Status: "accepted", Candidate: candidate}
	for _, line := range body[1:] {
		obligation, err := parseObligation(line)
		if err != nil {
			return RegressionDerivation{}, err
		}
		if n := len(derivation.Obligations); n > 0 && obligation.ID <= derivation.Obligations[n-1].ID {
			return RegressionDerivation{}, fmt.Errorf("chronwarden: obligation %q is repeated or out of order", obligation.ID)
		}
		derivation.Obligations = append(derivation.Obligations, obligation)
	}
	return derivation, nil
}

// parseObligation reads "obligation <id> <outcome> <head> <check|-> <overlap <path> | unknown-scope | unknown-impact>".
func parseObligation(line string) (Obligation, error) {
	fields := strings.Split(line, " ")
	malformed := fmt.Errorf("chronwarden: malformed obligation line %q", line)
	if fields[0] != "obligation" || len(fields) < 6 || len(fields) > 7 {
		return Obligation{}, malformed
	}
	obligation := Obligation{ID: fields[1], Outcome: fields[2], Head: fields[3], Check: emptyIfDash(fields[4])}
	if !validToken(obligation.ID) || !slices.Contains(derivingOutcomes, obligation.Outcome) || !isHex(obligation.Head, 40) ||
		(fields[4] != "-" && !validToken(fields[4])) {
		return Obligation{}, malformed
	}
	switch {
	case len(fields) == 7 && fields[5] == "overlap" && validRepoPath(fields[6]):
		obligation.Reason = "overlap " + fields[6]
	case len(fields) == 6 && (fields[5] == scopeUnknown || fields[5] == impactUnknown):
		obligation.Reason = fields[5]
	default:
		return Obligation{}, malformed
	}
	return obligation, nil
}

// expectedObligations is the derivation rule. An active confirmed-defect, missed-defect or failed-repair record applies when the
// candidate touches its scope, and always when its scope or the change is unknown. The result is sorted by record id.
func (request RegressionRequest) expectedObligations() []Obligation {
	var obligations []Obligation
	for _, failure := range request.Failures {
		if failure.Status != "active" || !slices.Contains(derivingOutcomes, failure.Outcome) {
			continue
		}
		reason, applies := request.reasonFor(failure)
		if !applies {
			continue
		}
		obligations = append(obligations, Obligation{ID: failure.ID, Outcome: failure.Outcome, Head: failure.Head,
			Check: failure.Check, Reason: reason})
	}
	slices.SortFunc(obligations, func(a, b Obligation) int { return strings.Compare(a.ID, b.ID) })
	return obligations
}

// ponytail: linear scan of changed paths per record, fine at 200 records and 1000 paths; index the paths if this grows.
func (request RegressionRequest) reasonFor(failure FailureRecord) (string, bool) {
	if len(failure.Scope) == 0 {
		return scopeUnknown, true
	}
	if request.ChangeStatus != changeComplete || len(request.Changed) == 0 {
		return impactUnknown, true
	}
	changed := slices.Clone(request.Changed)
	slices.Sort(changed)
	for _, path := range changed {
		if slices.ContainsFunc(failure.Scope, func(entry string) bool { return overlaps(path, entry) }) {
			return "overlap " + path, true
		}
	}
	return "", false
}

// overlaps is true when the changed path is the scope entry itself or lies under it as a directory.
func overlaps(path, entry string) bool {
	return path == entry || strings.HasPrefix(path, entry+"/")
}

func (request RegressionRequest) admits(derivation RegressionDerivation) error {
	if derivation.Candidate != request.Candidate {
		return fmt.Errorf("chronwarden: obligations are for candidate %s, want %s", derivation.Candidate, request.Candidate)
	}
	if want := request.expectedObligations(); !slices.Equal(derivation.Obligations, want) {
		return fmt.Errorf("chronwarden: obligations %+v, the request implies %+v", derivation.Obligations, want)
	}
	return nil
}

// DeriveRegressionObligations runs "binary review derive-regression-obligations" once, under the same bounds and fail-closed
// rules as Decide. A nil error does not make the list usable: callers must require Status "accepted".
func DeriveRegressionObligations(ctx context.Context, binary *Binary, request RegressionRequest) (RegressionDerivation, error) {
	encoded, err := request.Encode()
	if err != nil {
		return RegressionDerivation{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "derive-regression-obligations"}, encoded)
	if err != nil {
		return RegressionDerivation{}, err
	}
	derivation, err := ParseRegressionObligations(stdout, request.Request)
	if err != nil {
		return RegressionDerivation{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[derivation.Status] != exitCode {
		return RegressionDerivation{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, derivation.Status)
	}
	if derivation.Status == "accepted" {
		if err := request.admits(derivation); err != nil {
			return RegressionDerivation{}, err
		}
	}
	return derivation, nil
}
