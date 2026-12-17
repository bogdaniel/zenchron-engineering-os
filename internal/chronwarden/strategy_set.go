package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The review select-strategy-set wire contract (#38, #39, #57). Chronwarden says which of the five verification strategies a change's
// risk requires, and the verdict on each strategy's host-reported outcome for the exact head. The host runs the strategies and enforces
// the verdict. This file encodes the request, runs the command and admits only an answer that judges every strategy in canonical order,
// is internally consistent and blocks only when the request's mode allows it. The selection rules stay Chronwarden's.

// strategyOrder is the canonical order of the five strategies, which the answer always follows.
var strategyOrder = []string{"mutation", "fault-injection", "differential", "property", "fuzz"}

var (
	setVerdicts    = []string{"sufficient", "insufficient", "unable"}
	setReasons     = []string{"passed", "failed", "not-tested", "counterexample-confirmed", "no-counterexample-found", "no-result", "catalogue-mismatch", "head-mismatch"}
	setOmitReasons = []string{"mode-off", "no-risk-domain", "not-selected"}
	setOutcomes    = []string{"pass", "fail", "not-tested", "counterexample", "no-counterexample"}
	setErrors      = []string{"invalid-field", "unknown-field", "duplicate-field", "malformed", "missing-field", "too-large", "missing-end",
		"trailing-data", "not-utf8", "unsupported-version"}
	// setReasonVerdict is the verdict each reason gives, so a reason and its verdict cannot disagree.
	setReasonVerdict = map[string]string{"passed": "sufficient", "no-counterexample-found": "sufficient",
		"failed": "insufficient", "not-tested": "insufficient", "counterexample-confirmed": "insufficient", "no-result": "insufficient",
		"catalogue-mismatch": "unable", "head-mismatch": "unable"}
)

// StrategyResult is the host's outcome for one strategy. Catalogue is the version the host ran, Head the commit it ran for. Outcome is
// one of pass, fail, not-tested (mutation and fault-injection), or counterexample with Digest, no-counterexample or not-tested
// (differential, property and fuzz). Digest is set only for a counterexample.
type StrategyResult struct{ Strategy, Catalogue, Head, Outcome, Digest string }

// StrategySetRequest is one change's risk and the host's results for the head. ImpactStatus is empty when the host has no
// classification, which is unknown risk. Impacts are the risk domains of a classified impact.
type StrategySetRequest struct {
	Request, Head, MutationGuard, ImpactStatus string
	Impacts                                    []string
	Results                                    []StrategyResult
}

// StrategyJudgement is one strategy's line in canonical order. An omitted strategy carries only its Reason; a required one carries
// Risk, Verdict, Blocks and Reason.
type StrategyJudgement struct {
	Name, Catalogue, Risk, Verdict, Reason string
	Omitted, Blocks                        bool
}

// StrategySetVerdict is a validated response. Status is "accepted" or "error"; Code is set unless accepted. An accepted answer has five
// judgements in canonical order and an overall verdict, the worst of the required ones, which blocks when any required one blocks.
type StrategySetVerdict struct {
	Status, Code, OverallVerdict string
	OverallBlocks                bool
	Judgements                   []StrategyJudgement
}

// Encode renders the request exactly as the protocol specifies. Only token shape is checked here; semantic refusals come from the core.
func (request StrategySetRequest) Encode() ([]byte, error) {
	if request.Request == "-" || !validToken(request.Request) {
		return nil, errors.New("chronwarden: select-strategy-set needs a request id other than \"-\"")
	}
	fields := [][2]string{{"request", request.Request}, {"head", request.Head}, {"mutation-guard", request.MutationGuard}}
	if request.ImpactStatus != "" {
		fields = append(fields, [2]string{"impact-status", request.ImpactStatus})
	}
	var lines []string
	for _, domain := range request.Impacts {
		line, err := traceLine("impact", domain)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, result := range request.Results {
		line, err := result.line()
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return encode(fields, lines)
}

// line renders "result <strategy> <catalogue> <head> <outcome>", with the digest after a counterexample outcome only.
func (result StrategyResult) line() (string, error) {
	if result.Outcome != "counterexample" {
		if result.Digest != "" {
			return "", fmt.Errorf("chronwarden: only a counterexample carries a digest, got %q", result.Digest)
		}
		return traceLine("result", result.Strategy, result.Catalogue, result.Head, result.Outcome)
	}
	return traceLine("result", result.Strategy, result.Catalogue, result.Head, result.Outcome, result.Digest)
}

// ParseStrategySet validates a select-strategy-set response to the request with the given id.
func ParseStrategySet(data []byte, request string) (StrategySetVerdict, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return StrategySetVerdict{}, err
	}
	switch status {
	case "accepted":
		verdict, err := parseStrategySetBody(body)
		verdict.Status = status
		return verdict, err
	case "error":
		code, err := failureCodeIn(body, setErrors)
		return StrategySetVerdict{Status: status, Code: code}, err
	}
	return StrategySetVerdict{}, fmt.Errorf("chronwarden: select-strategy-set cannot answer status %q", status)
}

// parseStrategySetBody reads five strategy-or-omitted lines in canonical order and then the overall line, and requires the overall
// verdict and blocking to be the worst and any of the required judgements.
func parseStrategySetBody(body []string) (StrategySetVerdict, error) {
	if len(body) != len(strategyOrder)+1 {
		return StrategySetVerdict{}, fmt.Errorf("chronwarden: select-strategy-set answers %d lines, want %d", len(body), len(strategyOrder)+1)
	}
	var result StrategySetVerdict
	for index, name := range strategyOrder {
		judgement, err := parseJudgement(body[index], name)
		if err != nil {
			return StrategySetVerdict{}, err
		}
		result.Judgements = append(result.Judgements, judgement)
	}
	overall := strings.Fields(body[len(body)-1])
	if len(overall) != 4 || overall[0] != "overall" || !slices.Contains(setVerdicts, overall[1]) || !isYesNo(overall[3]) {
		return StrategySetVerdict{}, fmt.Errorf("chronwarden: malformed overall line %q", body[len(body)-1])
	}
	result.OverallVerdict, result.OverallBlocks = overall[1], overall[3] == "yes"
	worst, blocks := worstVerdict(result.Judgements)
	if result.OverallVerdict != worst || result.OverallBlocks != blocks {
		return StrategySetVerdict{}, fmt.Errorf("chronwarden: overall %s/%t contradicts the strategies (%s/%t)",
			result.OverallVerdict, result.OverallBlocks, worst, blocks)
	}
	return result, nil
}

// parseJudgement reads "strategy <name> <risk> catalogue <c> verdict <v> blocks <b> reason <r>" or
// "omitted <name> catalogue <c> reason <r>" for the strategy the position names.
func parseJudgement(text, name string) (StrategyJudgement, error) {
	fields := strings.Fields(text)
	if len(fields) == 6 && fields[0] == "omitted" && fields[1] == name && fields[2] == "catalogue" && isCanonicalDecimal(fields[3]) &&
		fields[4] == "reason" && slices.Contains(setOmitReasons, fields[5]) {
		return StrategyJudgement{Name: name, Catalogue: fields[3], Reason: fields[5], Omitted: true}, nil
	}
	valid := len(fields) == 11 && fields[0] == "strategy" && fields[1] == name && slices.Contains(discoverRisks, fields[2]) &&
		fields[3] == "catalogue" && isCanonicalDecimal(fields[4]) && fields[5] == "verdict" && slices.Contains(setVerdicts, fields[6]) &&
		fields[7] == "blocks" && isYesNo(fields[8]) && fields[9] == "reason" && slices.Contains(setReasons, fields[10])
	if !valid || setReasonVerdict[fields[10]] != fields[6] || (fields[8] == "yes" && fields[6] == "sufficient") {
		return StrategyJudgement{}, fmt.Errorf("chronwarden: malformed or inconsistent strategy line %q", text)
	}
	return StrategyJudgement{Name: name, Catalogue: fields[4], Risk: fields[2], Verdict: fields[6], Reason: fields[10], Blocks: fields[8] == "yes"}, nil
}

// worstVerdict is the overall verdict over the required strategies: insufficient over unable over sufficient, and blocking when any
// required strategy blocks. With nothing required the answer is sufficient and does not block.
func worstVerdict(judgements []StrategyJudgement) (string, bool) {
	worst, blocks := "sufficient", false
	for _, judgement := range judgements {
		if judgement.Omitted {
			continue
		}
		worst = worseOf(worst, judgement.Verdict)
		blocks = blocks || judgement.Blocks
	}
	return worst, blocks
}

func worseOf(a, b string) string {
	rank := map[string]int{"sufficient": 0, "unable": 1, "insufficient": 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func isYesNo(value string) bool {
	return value == "yes" || value == "no"
}

// admits requires the answer to honour the mode the request sent: a blocking verdict only under required, and an omission for mode off
// only when the request turned the guard off.
// ponytail: shape-and-coverage admission only; the core's classification rules are not re-derived here, so re-derive them before a host acts on the status.
func (request StrategySetRequest) admits(verdict StrategySetVerdict) error {
	for _, judgement := range verdict.Judgements {
		if judgement.Blocks && request.MutationGuard != "required" {
			return fmt.Errorf("chronwarden: %s blocks under mutation-guard %s", judgement.Name, request.MutationGuard)
		}
		if judgement.Omitted && (judgement.Reason == "mode-off") != (request.MutationGuard == "off") {
			return fmt.Errorf("chronwarden: %s omitted as %s under mutation-guard %s", judgement.Name, judgement.Reason, request.MutationGuard)
		}
	}
	return nil
}

// SelectStrategySet runs "binary review select-strategy-set" once, under the shared bounds and fail-closed rules. A nil error does not
// make a change safe: an accepted answer is the verdict on the host's results, and the host still enforces it.
func SelectStrategySet(ctx context.Context, binary *Binary, request StrategySetRequest) (StrategySetVerdict, error) {
	encoded, err := request.Encode()
	if err != nil {
		return StrategySetVerdict{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "select-strategy-set"}, encoded)
	if err != nil {
		return StrategySetVerdict{}, err
	}
	result, err := ParseStrategySet(stdout, request.Request)
	if err != nil {
		return StrategySetVerdict{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return StrategySetVerdict{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := request.admits(result); err != nil {
			return StrategySetVerdict{}, err
		}
	}
	return result, nil
}
