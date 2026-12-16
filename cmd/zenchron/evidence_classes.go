package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// Evidence classes (#1022, #1003 §19): what Zenchron's own records establish about a claim on an exact commit. A class
// is derived here from worker receipts and a person's finding evidence, never read from a model, and is kept apart from
// severity (the claimant's label) and blocking (an open #1025 obligation). No record derives PROVEN or
// EXTERNAL_ASSUMPTION yet; see docs/features/finding-evidence-classes.md.
const (
	classConfirmed        = "CONFIRMED"
	classUnverified       = "UNVERIFIED"
	classDisproven        = "DISPROVEN"
	classNotTested        = "NOT_TESTED"
	classNoCounterexample = "NO_COUNTEREXAMPLE_FOUND"
)

// reportFinding is one finding message with the class its records support on its subject: the integrated candidate
// for a finding obligation, the commit it names otherwise.
type reportFinding struct {
	MessageID     string `json:"message_id"`
	Lineage       string `json:"lineage"`
	Origin        string `json:"origin"`
	From          string `json:"from"`
	Title         string `json:"title"`
	Severity      string `json:"severity,omitempty"`
	Commit        string `json:"commit,omitempty"`
	Subject       string `json:"subject,omitempty"`
	EvidenceClass string `json:"evidence_class"`
	// Basis names the record that decided the class, or why none could.
	Basis string `json:"basis"`
	// Blocking says the finding is an obligation still open on the integrated candidate (#1025).
	Blocking bool `json:"blocking"`
	// History is the class on every commit a person's finding evidence names, so a confirmation outlives its head.
	History []findingSubject `json:"history,omitempty"`
}

type findingSubject struct {
	Commit        string `json:"commit"`
	EvidenceClass string `json:"evidence_class"`
	By            string `json:"by"`
}

// findingEvidence classes every finding of graph. Missing or unbound records only ever leave a finding UNVERIFIED.
func findingEvidence(graph workGraph, runs map[string]agentRun) []reportFinding {
	var current, every []runEvidence
	candidate := ""
	if integrate := graph.integrateUnit(); integrate != nil {
		for _, id := range integrate.RunIDs {
			every = append(every, effectiveEvidence(runs[id].Evidence)...)
		}
		if run, exists := graph.current(integrate, runs); exists {
			current, candidate = effectiveEvidence(run.Evidence), integrate.Candidate
		}
	}
	open, _ := graph.openObligationLineages(candidate)
	findings := []reportFinding{}
	for _, message := range graph.Messages {
		if message.Type != messageFinding {
			continue
		}
		finding := reportFinding{MessageID: message.ID, Lineage: message.lineage(), From: message.From, Title: message.Title,
			Severity: message.Severity, Commit: message.Commit, Subject: message.Commit}
		if graph.obligationOrigin(message) == "" {
			finding.Origin, finding.EvidenceClass, finding.Basis = graph.receiptClass(message, runs)
			findings = append(findings, finding)
			continue
		}
		finding.Origin, finding.Blocking = obligationOrigin(message), slices.Contains(open, finding.Lineage)
		finding.History = subjectClasses(every, finding.Lineage, message.Commit)
		finding.Subject = cmp.Or(candidate, message.Commit)
		finding.EvidenceClass, finding.Basis = classUnverified, "no finding evidence on "+shortCommit(finding.Subject)
		for _, subject := range subjectClasses(current, finding.Lineage, message.Commit) {
			if subject.Commit == candidate {
				finding.EvidenceClass, finding.Basis = subject.EvidenceClass, subject.basis()
			}
		}
		findings = append(findings, finding)
	}
	return findings
}

func obligationOrigin(message graphMessage) string {
	switch {
	case message.Lineage != "":
		return "carried"
	case message.From == "operator":
		return "operator"
	case strings.HasPrefix(message.From, "github:"):
		return "github"
	}
	return "review"
}

// subjectClasses classes a finding on each commit that effective finding evidence citing lineage names. Failed evidence
// confirms the finding there. Passed evidence disproves it on the commit it named and finds no counterexample on a later
// one; it never outweighs failed evidence on the same commit.
func subjectClasses(records []runEvidence, lineage, named string) []findingSubject {
	var subjects []findingSubject
	for _, record := range records {
		if record.Kind != evidenceFinding || !slices.Contains(record.Findings, lineage) {
			continue
		}
		var class string
		switch {
		case record.Result == "failed":
			class = classConfirmed
		case record.Result != "passed":
			continue
		case record.CommitSHA == named:
			class = classDisproven
		default:
			class = classNoCounterexample
		}
		index := slices.IndexFunc(subjects, func(subject findingSubject) bool { return subject.Commit == record.CommitSHA })
		if index < 0 {
			subjects = append(subjects, findingSubject{Commit: record.CommitSHA, EvidenceClass: class, By: record.By})
			continue
		}
		if class == classConfirmed {
			subjects[index] = findingSubject{Commit: record.CommitSHA, EvidenceClass: class, By: record.By}
		}
	}
	return subjects
}

func (subject findingSubject) basis() string {
	result := "passed"
	if subject.EvidenceClass == classConfirmed {
		result = "failed"
	}
	return fmt.Sprintf("%s finding evidence on %s by %s", result, shortCommit(subject.Commit), subject.By)
}

// receiptClass classes a finding that is not an obligation from the worker receipt of the attempt that raised it:
// Zenchron's verification and missing-result findings, and the integration's merge-conflict finding. A finding no receipt explains, or one whose receipt is not bound to it, stays UNVERIFIED.
func (graph workGraph) receiptClass(message graphMessage, runs map[string]agentRun) (origin, class, basis string) {
	integration := graph.unit(message.From)
	switch {
	case message.From == zenchronSender && message.Title == verificationFindingTitle:
		origin = "verification"
	case message.From == zenchronSender && message.Title == admissibleResultMissingTitle:
		origin = "protocol_failure"
	case integration != nil && integration.Kind == unitIntegrate && message.Title == mergeConflictFindingTitle:
		origin = "merge_conflict"
	default:
		// A finding no receipt explains, for example a producer's upstream conflict, claims nothing verified.
		return "unit", classUnverified, "no receipt classifies this finding"
	}
	run, attempt, problem := graph.boundAttempt(message, runs)
	if problem == "" {
		problem = receiptProblem(origin, message, run, attempt)
	}
	if problem != "" {
		return origin, classUnverified, "receipt not bound: " + problem
	}
	switch origin {
	case "verification":
		return origin, classConfirmed, fmt.Sprintf("run %s attempt %d failed verification of %s, output sha256 %s", run.ID,
			attempt.Attempt, shortCommit(message.Commit), message.OutputDigest[:min(12, len(message.OutputDigest))])
	case "merge_conflict":
		return origin, classConfirmed, fmt.Sprintf("run %s attempt %d stopped on a merge conflict", run.ID, attempt.Attempt)
	}
	// A protocol failure is not a defect: the attempt produced nothing that could be tested.
	return origin, classNotTested, fmt.Sprintf("run %s attempt %d ended without an admissible result", run.ID, attempt.Attempt)
}

// boundAttempt returns the attempt of this graph's repository that raised message, or why there is none.
func (graph workGraph) boundAttempt(message graphMessage, runs map[string]agentRun) (agentRun, agentRunAttempt, string) {
	run, exists := runs[message.RunID]
	switch {
	case !exists:
		return run, agentRunAttempt{}, "run " + message.RunID + " has no record"
	case run.GraphID != graph.ID || run.Repository != graph.Repository:
		return run, agentRunAttempt{}, "run " + run.ID + " belongs to another work graph or repository"
	}
	index := slices.IndexFunc(run.AttemptLog, func(attempt agentRunAttempt) bool { return attempt.Attempt == message.Attempt })
	if index < 0 {
		return run, agentRunAttempt{}, fmt.Sprintf("run %s has no record of attempt %d", run.ID, message.Attempt)
	}
	return run, run.AttemptLog[index], ""
}

// receiptProblem says why attempt's receipt does not support a finding of origin, or returns "".
func receiptProblem(origin string, message graphMessage, run agentRun, attempt agentRunAttempt) string {
	switch origin {
	case "merge_conflict":
		if attempt.TerminationReason != workerapi.TerminationMergeConflict {
			return fmt.Sprintf("attempt %d did not stop on a merge conflict", attempt.Attempt)
		}
		return ""
	case "protocol_failure":
		return ""
	}
	environment, required := attempt.VerificationEnvironment, run.VerificationPreference
	switch {
	case attempt.TerminationReason != workerapi.TerminationVerification:
		return fmt.Sprintf("attempt %d did not fail verification", attempt.Attempt)
	case attempt.CommitSHA != message.Commit:
		return fmt.Sprintf("attempt %d verified %s, not %s", attempt.Attempt, shortCommit(attempt.CommitSHA), shortCommit(message.Commit))
	case message.OutputDigest == "":
		return "the finding records no output digest"
	case required == verificationHost || required == verificationVM:
		if environment == nil {
			return fmt.Sprintf("verification environment is missing, but the policy required %s", required)
		}
		if environment.Kind != required {
			return fmt.Sprintf("verification ran in %s, but the policy required %s", environment.Kind, required)
		}
	}
	return ""
}

// Review outcomes beside the verdicts accept, block and unable: what a review run returned when it gave no verdict.
const (
	reviewCancelled       = "cancelled"
	reviewProviderFailure = "provider_failure"
	reviewRunFailure      = "run_failure"
	reviewModifiedSubject = "modified_subject"
	reviewStaleSubject    = "stale_subject"
	reviewProtocolFailure = "protocol_failure"
)

// reviewOutcome says what a finished review run returned, in the order admission judges it, so a provider or protocol
// failure never reads as a verdict. It is "" while the run is active.
func (graph workGraph) reviewOutcome(run agentRun) string {
	switch {
	case activeRun(run):
		return ""
	case run.Status == "cancelled":
		return reviewCancelled
	case run.Status != "succeeded" && reviewInvocationRecoverable(run):
		return reviewProviderFailure
	case run.Status != "succeeded":
		return reviewRunFailure
	case run.CommitSHA != "":
		return reviewModifiedSubject
	case slices.ContainsFunc(graph.Messages, func(message graphMessage) bool {
		return message.Type == messageStateUpdate && message.RunID == run.ID && message.Attempt == run.Attempts &&
			message.Body == discardedReviewNote
	}):
		return reviewStaleSubject
	}
	result, err := parseUnitResult(run.Result)
	if err == nil {
		err = result.kindProblem(unitReview)
	}
	if err != nil || result.Review == nil {
		return reviewProtocolFailure
	}
	return result.Review.Verdict
}

// criterionEvidenceClass classes one evidence item of a criterion by what was executed against that criterion. The
// repository's verification commands are not linked to any criterion, so they did not test it; a provider's or a
// reviewer's word is unverified; only a recorded check of the criterion confirms it or finds no counterexample.
func criterionEvidenceClass(item reportEvidence) string {
	switch {
	case item.Kind == evidenceBrowser && item.Result == "failed":
		return classConfirmed
	case item.Kind == evidenceBrowser && item.Result == "passed":
		return classNoCounterexample
	case item.Kind == evidenceBrowser || item.Kind == evidenceZenchronVerified:
		return classNotTested
	}
	return classUnverified
}
