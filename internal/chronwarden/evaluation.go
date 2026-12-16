package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The evaluation score wire contract (chronwarden `evaluation score`, #43). Chronwarden is the only scorer: this file
// encodes a request, runs the command and checks that the scorecard is well formed and answers this request. It never
// recomputes a rate, so there is no second scoring implementation to drift from the Rust one.

const labelSchema = "1"

// EvaluationRequest is one reviewer run scored against one corpus. Kind is "fake" (a public development run, never
// measured) or "held-out", which also needs HeldOut.
type EvaluationRequest struct {
	Request, CorpusID, CorpusVersion, Reviewer, Kind, Source string
	HeldOut                                                  *HeldOutCustody
	Subjects                                                 []EvaluationSubject
	Labels                                                   []EvaluationLabel
	Observations                                             []EvaluationObservation
	Findings                                                 []EvaluationFinding
}

// HeldOutCustody is what a held-out run adds: the commitment to the labels, the nonce (given only when evaluation is
// complete) and the host's own custody assertions, which Chronwarden cannot observe.
type HeldOutCustody struct {
	LabelCommitment, LabelNonce string
	LabelsWithheld, NonceKept   bool
	RunProvenance               string
}

// EvaluationSubject is a reviewer-visible subject. Files are repository-relative.
type EvaluationSubject struct {
	ID, Task string
	Files    []string
}

// EvaluationLabel is the hidden truth for a subject: Defective names Severity ("low", "medium" or "high") and the
// defective Files; a clean label has neither. Pair names an opposite-kind twin, or is empty.
type EvaluationLabel struct {
	Subject   string
	Defective bool
	Severity  string
	Files     []string
	Pair      string
}

// EvaluationObservation is what the run did for a subject: a completed run that blocked or accepted, or a
// non-completed outcome ("failed", "cancelled", "timed-out", "no-progress", "inconclusive") with a Reason.
type EvaluationObservation struct {
	Subject string
	Outcome string
	Blocked bool
	Reason  string
}

// EvaluationFinding is a finding of a subject whose observation completed.
type EvaluationFinding struct {
	Subject, File string
	Line          uint64
	Title         string
}

// Rate is one exact ratio with its Wilson 95% bounds in parts per million; Known is false for a zero denominator.
type Rate struct {
	Name                         string
	Hits, Total                  uint64
	Known                        bool
	Value, WilsonLow, WilsonHigh uint64
}

// Scorecard is a validated evaluation response. Counts are in the order the core writes them.
type Scorecard struct {
	Status, Code                      string
	CorpusID, CorpusVersion, Reviewer string
	Kind                              string
	Measured                          bool
	LabelCommitment, RunProvenance    string
	Counts                            map[string]uint64
	Rates                             []Rate
	AlwaysPass, AlwaysBlock           bool
	Notes                             []string
}

var (
	evaluationSeverities = []string{"low", "medium", "high"}
	evaluationOutcomes   = []string{"failed", "cancelled", "timed-out", "no-progress", "inconclusive"}
	evaluationCounts     = []string{"subjects", "defective", "clean", "observed-completed", "observed-failed",
		"observed-cancelled", "observed-timed-out", "observed-no-progress", "observed-inconclusive", "observed-missing",
		"true-positives", "false-negatives", "false-positives", "true-negatives", "blocked-without-locating-defect"}
	evaluationRates = []string{"precision", "recall", "recall-all-subjects", "false-positive-rate",
		"false-positive-rate-all-subjects", "recall-low", "recall-medium", "recall-high"}
	// conditionalRates appear only for a severity with a completed defective label; the other five are always written.
	conditionalRates = map[string]bool{"recall-low": true, "recall-medium": true, "recall-high": true}
	hex64            = regexp.MustCompile("^[0-9a-f]{64}$")
)

const (
	maxEvaluationSubjects = 200
	maxEvaluationFiles    = 50
	maxFreeText           = 200
	maxReasonText         = 1000
	minNonceHexLength     = 32
)

// Encode renders the request in the canonical order. It refuses anything the core would refuse as a bound or shape
// error, so a host bug is caught before a process starts.
func (request EvaluationRequest) Encode() ([]byte, error) {
	if request.Request == "-" || request.Kind != "fake" && request.Kind != "held-out" {
		return nil, errors.New("chronwarden: an evaluation needs a request id and kind fake or held-out")
	}
	if (request.Kind == "held-out") != (request.HeldOut != nil) {
		return nil, errors.New("chronwarden: custody facts belong to a held-out run, and a held-out run needs them")
	}
	if len(request.Subjects) > maxEvaluationSubjects {
		return nil, fmt.Errorf("chronwarden: more than %d evaluation subjects", maxEvaluationSubjects)
	}
	fields := [][2]string{{"request", request.Request}, {"corpus-id", request.CorpusID},
		{"corpus-version", request.CorpusVersion}, {"label-schema", labelSchema}, {"reviewer", request.Reviewer},
		{"kind", request.Kind}, {"source", request.Source}}
	if custody := request.HeldOut; custody != nil {
		if !hex64.MatchString(custody.LabelCommitment) || !isHexAtLeast(custody.LabelNonce, minNonceHexLength) {
			return nil, errors.New("chronwarden: a held-out run needs a 64-hex commitment and a nonce of at least 32 hex characters")
		}
		fields = append(fields, [2]string{"label-commitment", custody.LabelCommitment}, [2]string{"label-nonce", custody.LabelNonce},
			[2]string{"custody-labels-withheld", yesNo(custody.LabelsWithheld)},
			[2]string{"custody-nonce-retained", yesNo(custody.NonceKept)}, [2]string{"run-provenance", dashIfEmpty(custody.RunProvenance)})
	}
	lines, err := request.lines()
	if err != nil {
		return nil, err
	}
	return encode(fields, lines)
}

func (request EvaluationRequest) lines() ([]string, error) {
	var lines []string
	add := func(tokens ...string) error {
		if slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
			return fmt.Errorf("chronwarden: invalid evaluation token in %q", strings.Join(tokens, " "))
		}
		lines = append(lines, strings.Join(tokens, " "))
		return nil
	}
	for _, subject := range request.Subjects {
		files, err := fileList(subject.Files)
		if err != nil {
			return nil, err
		}
		if err := add("subject", subject.ID, subject.Task, files); err != nil {
			return nil, err
		}
	}
	for _, label := range request.Labels {
		files, severity := "-", "-"
		if label.Defective {
			var err error
			if files, err = fileList(label.Files); err != nil {
				return nil, err
			}
			if !slices.Contains(evaluationSeverities, label.Severity) {
				return nil, fmt.Errorf("chronwarden: label severity %q is not low, medium or high", label.Severity)
			}
			severity = label.Severity
		} else if label.Severity != "" || len(label.Files) != 0 {
			return nil, errors.New("chronwarden: a clean label has no severity or files")
		}
		kind := "clean"
		if label.Defective {
			kind = "defective"
		}
		if err := add("label", label.Subject, kind, severity, files, dashIfEmpty(label.Pair)); err != nil {
			return nil, err
		}
	}
	for _, observation := range request.Observations {
		if err := request.observationLine(observation, &lines); err != nil {
			return nil, err
		}
	}
	for _, finding := range request.Findings {
		if !validToken(finding.Subject) || !validToken(finding.File) || !validText(finding.Title, maxFreeText) {
			return nil, fmt.Errorf("chronwarden: invalid evaluation finding for %q", finding.Subject)
		}
		lines = append(lines, "finding "+finding.Subject+" "+finding.File+" "+strconv.FormatUint(finding.Line, 10)+" "+finding.Title)
	}
	return lines, nil
}

func (EvaluationRequest) observationLine(observation EvaluationObservation, lines *[]string) error {
	if !validToken(observation.Subject) {
		return fmt.Errorf("chronwarden: invalid evaluation observation subject %q", observation.Subject)
	}
	if observation.Outcome == "completed" {
		if observation.Reason != "" {
			return errors.New("chronwarden: a completed observation has no reason")
		}
		*lines = append(*lines, "observation "+observation.Subject+" completed "+yesNo(observation.Blocked)+" -")
		return nil
	}
	if !slices.Contains(evaluationOutcomes, observation.Outcome) || observation.Blocked || !validText(observation.Reason, maxReasonText) {
		return fmt.Errorf("chronwarden: invalid non-completed observation for %q", observation.Subject)
	}
	*lines = append(*lines, "observation "+observation.Subject+" "+observation.Outcome+" - "+observation.Reason)
	return nil
}

func fileList(files []string) (string, error) {
	if len(files) == 0 || len(files) > maxEvaluationFiles || slices.ContainsFunc(files, func(file string) bool {
		return !validToken(file) || strings.Contains(file, ",")
	}) {
		return "", fmt.Errorf("chronwarden: an evaluation needs 1 to %d valid files", maxEvaluationFiles)
	}
	return strings.Join(files, ","), nil
}

// validText accepts visible ASCII and spaces, which the last token of an observation or finding may contain.
func validText(value string, limit int) bool {
	return value != "" && len(value) <= limit && strings.TrimSpace(value) == value &&
		!strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r > '~' })
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func dashIfEmpty(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func isHexAtLeast(value string, length int) bool {
	return len(value) >= length && len(value) <= maxTokenLength && len(value)%2 == 0 && isHex(value, len(value))
}

// ParseScorecard validates an evaluation response to the request with the given id. It checks form and order, not the
// scoring: the numbers are Chronwarden's.
func ParseScorecard(data []byte, request string) (Scorecard, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return Scorecard{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return Scorecard{Status: status, Code: code}, err
	}
	reader := &scorecardReader{lines: body}
	card := Scorecard{Status: status, Counts: map[string]uint64{}}
	card.CorpusID, card.CorpusVersion = reader.value("corpus-id"), reader.value("corpus-version")
	if schema := reader.value("label-schema"); schema != labelSchema && reader.err == nil {
		reader.err = fmt.Errorf("label schema %q is not %s", schema, labelSchema)
	}
	card.Reviewer, card.Kind = reader.value("reviewer"), reader.value("kind")
	measured := reader.value("measured")
	card.Measured = measured == "yes"
	if measured != "yes" && measured != "no" && reader.err == nil {
		reader.err = fmt.Errorf("measured %q is not yes or no", measured)
	}
	if card.Measured {
		card.LabelCommitment, card.RunProvenance = reader.value("label-commitment"), reader.value("run-provenance")
	}
	for _, name := range evaluationCounts {
		card.Counts[name] = reader.number(name)
	}
	for _, name := range evaluationRates {
		if rate, ok := reader.rate(name); ok {
			card.Rates = append(card.Rates, rate)
		} else if !conditionalRates[name] && reader.err == nil {
			// An unmeasurable rate is still written (as unknown), so an absent core rate is a malformed card.
			reader.err = fmt.Errorf("rate %s is missing", name)
		}
	}
	card.AlwaysPass, card.AlwaysBlock = reader.value("always-pass") == "yes", reader.value("always-block") == "yes"
	card.Notes = reader.rest()
	if reader.err != nil {
		return Scorecard{}, fmt.Errorf("chronwarden: malformed scorecard: %w", reader.err)
	}
	return card, card.checkShape()
}

// checkShape holds what every scorecard satisfies whatever the numbers are.
func (card Scorecard) checkShape() error {
	switch {
	case card.Kind != "fake" && card.Kind != "held-out":
		return fmt.Errorf("chronwarden: scorecard kind %q", card.Kind)
	case card.Measured && card.Kind != "held-out":
		return errors.New("chronwarden: a fake run is never measured")
	case !card.Measured && card.Kind == "held-out" && len(card.Notes) == 0:
		return errors.New("chronwarden: an unmeasured held-out scorecard must say why")
	case card.Measured && (!hex64.MatchString(card.LabelCommitment) || !validToken(card.RunProvenance)):
		return errors.New("chronwarden: a measured scorecard echoes its commitment and run provenance")
	case card.Counts["subjects"] != card.Counts["defective"]+card.Counts["clean"]:
		return errors.New("chronwarden: scorecard subject counts disagree")
	}
	outcomes := uint64(0)
	for _, name := range evaluationCounts[3:10] {
		outcomes += card.Counts[name]
	}
	if outcomes != card.Counts["subjects"] {
		return errors.New("chronwarden: scorecard observation counts do not cover the subjects")
	}
	return nil
}

type scorecardReader struct {
	lines []string
	err   error
}

func (reader *scorecardReader) next(key string) (string, bool) {
	if reader.err != nil {
		return "", false
	}
	if len(reader.lines) == 0 {
		reader.err = fmt.Errorf("missing %s", key)
		return "", false
	}
	value, ok := strings.CutPrefix(reader.lines[0], key+" ")
	if !ok || value == "" {
		reader.err = fmt.Errorf("expected %s, got %q", key, reader.lines[0])
		return "", false
	}
	reader.lines = reader.lines[1:]
	return value, true
}

func (reader *scorecardReader) value(key string) string {
	value, _ := reader.next(key)
	if value != "" && !validToken(value) {
		reader.err = fmt.Errorf("%s is not a token", key)
	}
	return value
}

func (reader *scorecardReader) number(key string) uint64 {
	value, _ := reader.next(key)
	count, err := strconv.ParseUint(value, 10, 32)
	if err != nil && reader.err == nil {
		reader.err = fmt.Errorf("%s %q is not a count", key, value)
	}
	return count
}

func (reader *scorecardReader) rate(name string) (Rate, bool) {
	if reader.err != nil {
		return Rate{}, false
	}
	if len(reader.lines) == 0 || !strings.HasPrefix(reader.lines[0], "rate "+name+" ") {
		// recall-low, recall-medium and recall-high appear only for a severity with a completed defective label.
		return Rate{}, false
	}
	fields := strings.Fields(reader.lines[0])
	reader.lines = reader.lines[1:]
	if len(fields) != 7 {
		reader.err = fmt.Errorf("rate %s has %d fields", name, len(fields)-2)
		return Rate{}, false
	}
	hits, total, hitsErr, totalErr := parseCount(fields[2]), parseCount(fields[3]), error(nil), error(nil)
	rate := Rate{Name: name, Hits: hits.value, Total: total.value}
	hitsErr, totalErr = hits.err, total.err
	known := fields[4] != "unknown"
	if known != (fields[5] != "unknown") || known != (fields[6] != "unknown") || known != (rate.Total != 0) {
		reader.err = fmt.Errorf("rate %s has unknown bounds for a nonzero denominator or the reverse", name)
		return Rate{}, false
	}
	if known {
		value, low, high := parseCount(fields[4]), parseCount(fields[5]), parseCount(fields[6])
		rate.Known, rate.Value, rate.WilsonLow, rate.WilsonHigh = true, value.value, low.value, high.value
		if err := errors.Join(value.err, low.err, high.err); err != nil {
			reader.err = err
		}
	}
	if err := errors.Join(hitsErr, totalErr); err != nil {
		reader.err = err
	}
	if rate.Hits > rate.Total || rate.WilsonLow > rate.Value || rate.Value > rate.WilsonHigh || rate.WilsonHigh > 1_000_000 {
		reader.err = fmt.Errorf("rate %s is out of range", name)
	}
	return rate, reader.err == nil
}

type counted struct {
	value uint64
	err   error
}

func parseCount(text string) counted {
	value, err := strconv.ParseUint(text, 10, 32)
	return counted{value, err}
}

// rest returns the remaining lines, which are the notes; each must be "note <text>".
func (reader *scorecardReader) rest() []string {
	var notes []string
	for _, line := range reader.lines {
		text, ok := strings.CutPrefix(line, "note ")
		if !ok || !validText(text, maxReasonText+maxFreeText) {
			reader.err = fmt.Errorf("unexpected scorecard line %q", line)
			return nil
		}
		notes = append(notes, text)
	}
	reader.lines = nil
	return notes
}

// Evaluate runs "binary evaluation score" once, under the same bounds and fail-closed rules as the other commands. A
// nil error with Status "accepted" means a well-formed scorecard for this request; it is not a measurement unless
// Measured is true, and Chronwarden alone decides that.
func Evaluate(ctx context.Context, binary *Binary, request EvaluationRequest) (Scorecard, error) {
	encoded, err := request.Encode()
	if err != nil {
		return Scorecard{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"evaluation", "score"}, encoded)
	if err != nil {
		return Scorecard{}, err
	}
	card, err := ParseScorecard(stdout, request.Request)
	if err != nil {
		return Scorecard{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[card.Status] != exitCode {
		return Scorecard{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, card.Status)
	}
	if card.Status == "accepted" {
		if err := request.admits(card); err != nil {
			return Scorecard{}, err
		}
	}
	return card, nil
}

// admits binds an accepted scorecard to the request: it must be for this corpus, reviewer and kind, count this many
// subjects, and be measured only when the request was a held-out run that Chronwarden's custody checks accepted.
func (request EvaluationRequest) admits(card Scorecard) error {
	if card.CorpusID != request.CorpusID || card.CorpusVersion != request.CorpusVersion ||
		card.Reviewer != request.Reviewer || card.Kind != request.Kind {
		return errors.New("chronwarden: scorecard is for another corpus, reviewer or kind")
	}
	if card.Counts["subjects"] != uint64(len(request.Subjects)) {
		return fmt.Errorf("chronwarden: scorecard counts %d subjects, the request sent %d", card.Counts["subjects"], len(request.Subjects))
	}
	if card.Measured && (request.HeldOut == nil || card.LabelCommitment != request.HeldOut.LabelCommitment ||
		card.RunProvenance != request.HeldOut.RunProvenance) {
		return errors.New("chronwarden: measured scorecard does not echo the request's commitment and provenance")
	}
	return nil
}
