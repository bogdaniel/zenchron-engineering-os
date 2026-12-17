package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The artifact validate-disposition wire contract (#42). Chronwarden decides whether a proposed disposition of a test or
// counterexample artifact is a valid transition, and with which typed reason it is refused. The host verifies receipts, runs the
// secret, licence and unsafe-payload scan, decides publication authority and supplies every actor fact. A disposition never
// changes what an artifact proved. This file encodes the transition rules the request itself can show and admits only an accepted
// answer those rules support.

const (
	maxDispositionHistory   = 50
	maxDispositionReceipts  = 32
	constraintFixIntegrated = "requires-fix-integrated"
)

var (
	artifactKinds       = []string{"independent-test", "counterexample"}
	dispositions        = []string{"promoted", "duplicate", "fixture-only", "sensitive", "invalid", "not-applicable", "awaiting-authority"}
	receiptKinds        = []string{"independent-execution", "person-observation", "static-proof", "producer-claim", "no-counterexample"}
	receiptOutcomes     = []string{"fail", "pass", "not-tested"}
	dispositionReasons  = []string{"not-tested", "does-not-detect-defect", "fails-after-fix", "validation-unproven", "scan-flagged", "target-absent"}
	dispositionRefusals = []string{"promotion-final", "self-disposition", "sensitive-content", "no-publication-authority",
		"no-production-path", "not-tested", "does-not-detect-defect", "fails-after-fix", "validation-unproven", "no-equivalence-fact",
		"scan-not-flagged", "target-present"}
	dispositionErrors = []string{"invalid-field", "missing-field", "unknown-field", "duplicate-field", "too-large", "malformed",
		"missing-end", "trailing-data", "not-utf8"}
	dispositionOrder = []string{"disposition", "reason", "duplicate-of", "constraint", "relied"}
)

// DispositionReceipt is one receipt the host admitted for the artifact. Subject is a full commit and Digest the artifact digest.
type DispositionReceipt struct {
	Kind, Outcome, Subject, Digest, Check string
}

// DispositionRequest is a validate-disposition request. History lists the artifact's earlier dispositions, oldest first.
type DispositionRequest struct {
	Request, Kind, ArtifactDigest, Author, Actor, ActorAuthority, Proposed, Scan, Target   string
	DefectiveSubject, FixedSubject, IntegrationSubject, Check, ProductionPath, DuplicateOf string
	History                                                                                []string
	Receipts                                                                               []DispositionReceipt
}

// Reliance is one receipt the validation relied on: the defective-subject failure or the fixed-subject pass.
type Reliance struct {
	Outcome, Subject string
}

// Disposition is a validated validate-disposition response. Disposition, Reason, DuplicateOf and Constraint are set when accepted
// and empty when absent; Code is set for a refusal or an error.
type Disposition struct {
	Status, Code, Disposition, Reason, DuplicateOf, Constraint string
	Relied                                                     []Reliance
}

// Encode renders the request exactly as the protocol specifies, refusing what the core would refuse before anything runs.
func (request DispositionRequest) Encode() ([]byte, error) {
	if err := request.check(); err != nil {
		return nil, err
	}
	fields := [][2]string{{"request", request.Request}, {"kind", request.Kind}, {"artifact-digest", request.ArtifactDigest},
		{"author", request.Author}, {"actor", request.Actor}, {"actor-authority", request.ActorAuthority},
		{"proposed", request.Proposed}, {"scan", request.Scan}, {"target", request.Target},
		{"defective-subject", request.DefectiveSubject}, {"fixed-subject", request.FixedSubject},
		{"integration-subject", request.IntegrationSubject}, {"check", request.Check}, {"production-path", request.ProductionPath}}
	if request.DuplicateOf != "" {
		fields = append(fields, [2]string{"duplicate-of", request.DuplicateOf})
	}
	var lines []string
	for _, disposition := range request.History {
		lines = append(lines, "history "+disposition)
	}
	for _, receipt := range request.Receipts {
		lines = append(lines, "receipt "+receipt.Kind+" "+receipt.Outcome+" "+receipt.Subject+" "+receipt.Digest+" "+receipt.Check)
	}
	return encode(fields, lines)
}

func (request DispositionRequest) check() error {
	valid := slices.Contains(artifactKinds, request.Kind) && isHex(request.ArtifactDigest, 64) &&
		validToken(request.Author) && validToken(request.Actor) && validToken(request.Check) &&
		slices.Contains([]string{"granted", "none"}, request.ActorAuthority) && slices.Contains(dispositions, request.Proposed) &&
		slices.Contains([]string{"clean", "flagged"}, request.Scan) && slices.Contains([]string{"present", "absent"}, request.Target) &&
		isHex(request.DefectiveSubject, 40) && isHex(request.FixedSubject, 40) && isHex(request.IntegrationSubject, 40) &&
		slices.Contains([]string{"yes", "no"}, request.ProductionPath) && (request.DuplicateOf == "" || isHex(request.DuplicateOf, 64)) &&
		len(request.History) <= maxDispositionHistory && len(request.Receipts) <= maxDispositionReceipts
	if !valid {
		return errors.New("chronwarden: validate-disposition has an unknown or malformed field")
	}
	for index, disposition := range request.History {
		if !slices.Contains(dispositions, disposition) || disposition == "promoted" && index != len(request.History)-1 {
			return fmt.Errorf("chronwarden: history entry %q is unknown or a promotion that is not last", disposition)
		}
	}
	for _, receipt := range request.Receipts {
		if !receipt.valid() {
			return fmt.Errorf("chronwarden: receipt for subject %q is malformed", receipt.Subject)
		}
	}
	return nil
}

func (receipt DispositionReceipt) valid() bool {
	return slices.Contains(receiptKinds, receipt.Kind) && slices.Contains(receiptOutcomes, receipt.Outcome) &&
		isHex(receipt.Subject, 40) && isHex(receipt.Digest, 64) && validToken(receipt.Check)
}

// ParseDisposition validates a validate-disposition response to the request with the given id.
func ParseDisposition(data []byte, request string) (Disposition, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return Disposition{}, err
	}
	switch status {
	case "accepted":
		return parseAcceptedDisposition(body)
	case "rejected":
		code, err := failureCodeIn(body, dispositionRefusals)
		return Disposition{Status: status, Code: code}, err
	case "error":
		code, err := failureCodeIn(body, dispositionErrors)
		return Disposition{Status: status, Code: code}, err
	}
	return Disposition{}, fmt.Errorf("chronwarden: validate-disposition cannot answer status %q", status)
}

// parseAcceptedDisposition reads the lines in their fixed order: disposition, at most one reason, duplicate-of, constraint, and
// then up to two relied receipts.
func parseAcceptedDisposition(body []string) (Disposition, error) {
	result := Disposition{Status: "accepted"}
	last := -1
	for _, line := range body {
		key, value, _ := strings.Cut(line, " ")
		rank := slices.Index(dispositionOrder, key)
		if rank < last || rank == last && key != "relied" {
			return Disposition{}, fmt.Errorf("chronwarden: disposition line %q is unknown or out of order", line)
		}
		last = rank
		if err := result.addLine(key, value); err != nil {
			return Disposition{}, err
		}
	}
	if result.Disposition == "" || len(result.Relied) > 2 {
		return Disposition{}, errors.New("chronwarden: accepted disposition lacks a disposition or names too many receipts")
	}
	return result, nil
}

func (result *Disposition) addLine(key, value string) error {
	switch key {
	case "disposition":
		if !slices.Contains(dispositions, value) {
			break
		}
		result.Disposition = value
		return nil
	case "reason":
		if !slices.Contains(dispositionReasons, value) {
			break
		}
		result.Reason = value
		return nil
	case "duplicate-of":
		if !isHex(value, 64) {
			break
		}
		result.DuplicateOf = value
		return nil
	case "constraint":
		if value != constraintFixIntegrated {
			break
		}
		result.Constraint = value
		return nil
	case "relied":
		outcome, subject, _ := strings.Cut(value, " ")
		if !slices.Contains([]string{"fail", "pass"}, outcome) || !isHex(subject, 40) {
			break
		}
		result.Relied = append(result.Relied, Reliance{Outcome: outcome, Subject: subject})
		return nil
	}
	return fmt.Errorf("chronwarden: malformed disposition line %q", key+" "+value)
}

// validationCode is "" for a valid artifact. Otherwise it is the first code the rules give: not-tested, does-not-detect-defect,
// fails-after-fix, or validation-unproven. Only independent-execution receipts of this digest and check on one of the two
// subjects count.
func (request DispositionRequest) validationCode() string {
	var counted []DispositionReceipt
	for _, receipt := range request.Receipts {
		onSubject := receipt.Subject == request.DefectiveSubject || receipt.Subject == request.FixedSubject
		if receipt.Kind == "independent-execution" && receipt.Digest == request.ArtifactDigest && receipt.Check == request.Check && onSubject {
			counted = append(counted, receipt)
		}
	}
	defective := func(outcome string) func(DispositionReceipt) bool {
		return func(receipt DispositionReceipt) bool {
			return receipt.Subject == request.DefectiveSubject && receipt.Outcome == outcome
		}
	}
	fixed := func(outcome string) func(DispositionReceipt) bool {
		return func(receipt DispositionReceipt) bool {
			return receipt.Subject == request.FixedSubject && receipt.Outcome == outcome
		}
	}
	switch {
	case slices.ContainsFunc(counted, func(receipt DispositionReceipt) bool { return receipt.Outcome == "not-tested" }):
		return "not-tested"
	case slices.ContainsFunc(counted, defective("pass")):
		return "does-not-detect-defect"
	case slices.ContainsFunc(counted, fixed("fail")):
		return "fails-after-fix"
	case slices.ContainsFunc(counted, defective("fail")) && slices.ContainsFunc(counted, fixed("pass")):
		return ""
	}
	return "validation-unproven"
}

// admits requires an accepted answer to be a transition the request supports. The refusal codes are the core's and are not
// re-derived here; a refusal is never a usable disposition.
func (request DispositionRequest) admits(result Disposition) error {
	if result.Disposition != request.Proposed {
		return fmt.Errorf("chronwarden: disposition %s, the request proposed %s", result.Disposition, request.Proposed)
	}
	if request.Actor == request.Author || lastOf(request.History) == "promoted" {
		return errors.New("chronwarden: a self-disposition or a change after promotion cannot be accepted")
	}
	code := request.validationCode()
	if err := request.admitsTransition(code == ""); err != nil {
		return err
	}
	return request.admitsEvidence(result, code)
}

// admitsTransition holds each proposed disposition to its prerequisites, the table of the protocol.
func (request DispositionRequest) admitsTransition(valid bool) error {
	scanClean := request.Scan == "clean"
	supported := false
	switch request.Proposed {
	case "promoted":
		supported = scanClean && valid && request.ActorAuthority == "granted" && request.ProductionPath == "yes"
	case "fixture-only", "awaiting-authority":
		supported = scanClean && valid
	case "duplicate":
		supported = scanClean && request.DuplicateOf != ""
	case "sensitive":
		supported = request.Scan == "flagged"
	case "not-applicable":
		supported = request.Target == "absent"
	case "invalid":
		supported = true
	}
	if !supported {
		return fmt.Errorf("chronwarden: %s is not supported by this request", request.Proposed)
	}
	return nil
}

// admitsEvidence checks the reason, duplicate, constraint and reliance lines against what the request implies.
func (request DispositionRequest) admitsEvidence(result Disposition, code string) error {
	wantReason := map[string]string{"invalid": code, "sensitive": "scan-flagged", "not-applicable": "target-absent"}[request.Proposed]
	wantDuplicate := ""
	if request.Proposed == "duplicate" {
		wantDuplicate = request.DuplicateOf
	}
	wantConstraint := ""
	if request.Proposed == "promoted" && request.IntegrationSubject != request.FixedSubject {
		wantConstraint = constraintFixIntegrated
	}
	if result.Reason != wantReason || result.DuplicateOf != wantDuplicate || result.Constraint != wantConstraint {
		return fmt.Errorf("chronwarden: reason %q, duplicate %q and constraint %q do not match the request", result.Reason,
			result.DuplicateOf, result.Constraint)
	}
	if len(result.Relied) == 0 {
		return nil
	}
	want := []Reliance{{Outcome: "fail", Subject: request.DefectiveSubject}, {Outcome: "pass", Subject: request.FixedSubject}}
	if code != "" || !slices.Equal(result.Relied, want) {
		return fmt.Errorf("chronwarden: relied receipts %+v are not the defective failure and fixed pass", result.Relied)
	}
	return nil
}

func lastOf(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

// ValidateDisposition runs "binary artifact validate-disposition" once, under the same bounds and fail-closed rules as Decide.
// A nil error does not make the disposition usable: callers must require Status "accepted".
func ValidateDisposition(ctx context.Context, binary *Binary, request DispositionRequest) (Disposition, error) {
	encoded, err := request.Encode()
	if err != nil {
		return Disposition{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"artifact", "validate-disposition"}, encoded)
	if err != nil {
		return Disposition{}, err
	}
	result, err := ParseDisposition(stdout, request.Request)
	if err != nil {
		return Disposition{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return Disposition{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := request.admits(result); err != nil {
			return Disposition{}, err
		}
	}
	return result, nil
}
