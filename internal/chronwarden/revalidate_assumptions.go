package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The review-revalidate-assumptions wire contract (#41). Chronwarden decides which external assumptions need revalidation on the
// host's as-of date. It never reads a clock, so the host supplies the date. The answer is revalidation obligations, never a
// verdict, and nothing here clears one.

const (
	assumptionContractVersion = "1"
	maxAssumptionRecords      = 100
)

var (
	assumptionSeverities = []string{"low", "medium", "high", "critical"}
	assumptionChanges    = []string{"applicability", "paths", "contradicted"}
	assumptionTriggers   = []string{"expired", "version-changed", "severity-changed", "applicability-changed", "paths-changed",
		"contradicted"}
	revalidationRefusals = []string{"as-of-before-verified", "expiry-before-verified"}
	revalidationErrors   = []string{"invalid-field", "missing-field", "unknown-field", "too-large", "malformed", "missing-end",
		"trailing-data", "not-utf8"}
)

// AssumptionRecord is one recorded assumption. ObservedVersion is empty when none was observed. Changes lists the observed
// changes ("applicability", "paths", "contradicted"); CurrentSeverity is the severity now.
type AssumptionRecord struct {
	ID, Severity, VerifiedAt, Expires, ObservedVersion, CurrentSeverity string
	Changes                                                             []string
}

// AssumptionRequest is a revalidate-assumptions request on AsOf (the host's UTC date) against the policy threshold BlocksAt.
type AssumptionRequest struct {
	Request     string
	AsOf        string
	BlocksAt    string
	Assumptions []AssumptionRecord
}

// AssumptionLine is one assumption's answer. Triggers is a comma list in wire order and is empty for "current"; Blocking is set
// only for a revalidation.
type AssumptionLine struct {
	ID       string
	Triggers string
	Blocking bool
}

// AssumptionRevalidation is a validated response. Status is "accepted", "rejected" or "error"; Code is set unless accepted, and
// Lines are set only when accepted, one per assumption in request order.
type AssumptionRevalidation struct {
	Status string
	Code   string
	Lines  []AssumptionLine
}

// Encode renders the request exactly as the protocol specifies, refusing what the core would refuse before anything runs. The
// contract version is always 1, the only version the core knows.
func (request AssumptionRequest) Encode() ([]byte, error) {
	if err := request.check(); err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(request.Assumptions))
	for _, assumption := range request.Assumptions {
		lines = append(lines, assumption.line())
	}
	fields := [][2]string{{"request", request.Request}, {"as-of", request.AsOf}, {"assumption-blocks-at", request.BlocksAt}}
	return encode(fields, lines)
}

func (request AssumptionRequest) check() error {
	if !validDate(request.AsOf) || !slices.Contains(assumptionSeverities, request.BlocksAt) {
		return errors.New("chronwarden: revalidate-assumptions needs a UTC date and a known blocking threshold")
	}
	if len(request.Assumptions) > maxAssumptionRecords {
		return errors.New("chronwarden: too many assumptions for revalidate-assumptions")
	}
	ids := map[string]bool{}
	for _, assumption := range request.Assumptions {
		if err := assumption.check(); err != nil {
			return err
		}
		if ids[assumption.ID] {
			return fmt.Errorf("chronwarden: assumption %q is repeated", assumption.ID)
		}
		ids[assumption.ID] = true
	}
	return nil
}

func (assumption AssumptionRecord) check() error {
	valid := validToken(assumption.ID) && slices.Contains(assumptionSeverities, assumption.Severity) &&
		slices.Contains(assumptionSeverities, assumption.CurrentSeverity) && validDate(assumption.VerifiedAt) &&
		validDate(assumption.Expires) && (assumption.ObservedVersion == "" || isDigits(assumption.ObservedVersion)) &&
		slices.IndexFunc(assumption.Changes, func(change string) bool { return !slices.Contains(assumptionChanges, change) }) < 0
	if !valid {
		return fmt.Errorf("chronwarden: assumption %q is malformed", assumption.ID)
	}
	return nil
}

func (assumption AssumptionRecord) line() string {
	changes := "-"
	if len(assumption.Changes) > 0 {
		changes = strings.Join(assumption.Changes, ",")
	}
	return strings.Join([]string{"assumption", assumption.ID, assumption.Severity, assumptionContractVersion, assumption.VerifiedAt,
		assumption.Expires, dashIfEmpty(assumption.ObservedVersion), assumption.CurrentSeverity, changes}, " ")
}

// validDate is a UTC calendar date in YYYY-MM-DD form.
func validDate(value string) bool {
	_, err := time.Parse(time.DateOnly, value)
	return err == nil && len(value) == len(time.DateOnly)
}

func isDigits(value string) bool {
	return value != "" && strings.Trim(value, "0123456789") == ""
}

// ParseAssumptions validates a revalidate-assumptions response to the request with the given id.
func ParseAssumptions(data []byte, request string) (AssumptionRevalidation, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return AssumptionRevalidation{}, err
	}
	switch status {
	case "accepted":
		lines, err := parseAssumptionLines(body)
		return AssumptionRevalidation{Status: status, Lines: lines}, err
	case "rejected":
		code, err := failureCodeIn(body, revalidationRefusals)
		return AssumptionRevalidation{Status: status, Code: code}, err
	case "error":
		code, err := failureCodeIn(body, revalidationErrors)
		return AssumptionRevalidation{Status: status, Code: code}, err
	}
	return AssumptionRevalidation{}, fmt.Errorf("chronwarden: revalidate-assumptions cannot answer status %q", status)
}

func parseAssumptionLines(body []string) ([]AssumptionLine, error) {
	lines := make([]AssumptionLine, 0, len(body))
	for _, text := range body {
		line, err := parseAssumptionLine(text)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// parseAssumptionLine reads "current <id>" or "revalidate <id> <triggers> blocking|non-blocking".
func parseAssumptionLine(text string) (AssumptionLine, error) {
	fields := strings.Split(text, " ")
	switch {
	case len(fields) == 2 && fields[0] == "current" && validToken(fields[1]):
		return AssumptionLine{ID: fields[1]}, nil
	case len(fields) == 4 && fields[0] == "revalidate" && validToken(fields[1]) && triggersInOrder(fields[2]) &&
		(fields[3] == "blocking" || fields[3] == "non-blocking"):
		return AssumptionLine{ID: fields[1], Triggers: fields[2], Blocking: fields[3] == "blocking"}, nil
	}
	return AssumptionLine{}, fmt.Errorf("chronwarden: malformed assumption line %q", text)
}

// triggersInOrder accepts a non-empty comma list of known triggers, each once, in the order the core reports them.
func triggersInOrder(list string) bool {
	next := 0
	for _, trigger := range strings.Split(list, ",") {
		index := slices.Index(assumptionTriggers, trigger)
		if index < next {
			return false
		}
		next = index + 1
	}
	return true
}

// expectedLines applies the trigger rules: expiry on or after the as-of date, an observed version other than 1, a severity that
// differs now, and the three observed changes. A triggered assumption blocks when the higher of its recorded and current
// severity reaches the threshold.
func (request AssumptionRequest) expectedLines() []AssumptionLine {
	lines := make([]AssumptionLine, 0, len(request.Assumptions))
	threshold := slices.Index(assumptionSeverities, request.BlocksAt)
	for _, assumption := range request.Assumptions {
		triggers := request.triggersFor(assumption)
		if len(triggers) == 0 {
			lines = append(lines, AssumptionLine{ID: assumption.ID})
			continue
		}
		materiality := max(slices.Index(assumptionSeverities, assumption.Severity),
			slices.Index(assumptionSeverities, assumption.CurrentSeverity))
		lines = append(lines, AssumptionLine{ID: assumption.ID, Triggers: strings.Join(triggers, ","),
			Blocking: materiality >= threshold})
	}
	return lines
}

func (request AssumptionRequest) triggersFor(assumption AssumptionRecord) []string {
	var triggers []string
	if request.AsOf >= assumption.Expires {
		triggers = append(triggers, "expired")
	}
	if assumption.ObservedVersion != "" {
		observed, err := strconv.Atoi(assumption.ObservedVersion)
		if err != nil || observed != 1 {
			triggers = append(triggers, "version-changed")
		}
	}
	if assumption.CurrentSeverity != assumption.Severity {
		triggers = append(triggers, "severity-changed")
	}
	for _, change := range []struct{ name, trigger string }{
		{"applicability", "applicability-changed"}, {"paths", "paths-changed"}, {"contradicted", "contradicted"},
	} {
		if slices.Contains(assumption.Changes, change.name) {
			triggers = append(triggers, change.trigger)
		}
	}
	return triggers
}

// admits requires the answer to be exactly the lines the trigger rules give for the request.
func (request AssumptionRequest) admits(result AssumptionRevalidation) error {
	if want := request.expectedLines(); !slices.Equal(result.Lines, want) {
		return fmt.Errorf("chronwarden: revalidation %+v, the request implies %+v", result.Lines, want)
	}
	return nil
}

// admitsRefusal requires a refusal to be one the request actually supports.
func (request AssumptionRequest) admitsRefusal(code string) error {
	for _, assumption := range request.Assumptions {
		if code == "as-of-before-verified" && request.AsOf < assumption.VerifiedAt {
			return nil
		}
		if code == "expiry-before-verified" && assumption.Expires < assumption.VerifiedAt {
			return nil
		}
	}
	return fmt.Errorf("chronwarden: refusal %q is not supported by the request", code)
}

// RevalidateAssumptions runs "binary review revalidate-assumptions" once, under the same bounds and fail-closed rules as Decide.
// A nil error does not make the answer a clearance: an accepted answer is revalidation obligations only.
func RevalidateAssumptions(ctx context.Context, binary *Binary, request AssumptionRequest) (AssumptionRevalidation, error) {
	encoded, err := request.Encode()
	if err != nil {
		return AssumptionRevalidation{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "revalidate-assumptions"}, encoded)
	if err != nil {
		return AssumptionRevalidation{}, err
	}
	result, err := ParseAssumptions(stdout, request.Request)
	if err != nil {
		return AssumptionRevalidation{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return AssumptionRevalidation{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	switch result.Status {
	case "accepted":
		err = request.admits(result)
	case "rejected":
		err = request.admitsRefusal(result.Code)
	}
	if err != nil {
		return AssumptionRevalidation{}, err
	}
	return result, nil
}
