package main

import (
	"cmp"
	"slices"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
)

// chronwardenFrame is the review frame a work graph cannot derive (#1087): the subject facts the decision is about, the
// host's observed readings of the repository for the candidate, the compiled policy, the roles and their identities.
// Whoever supplies it owns those facts; the graph supplies the obligations and the candidate.
type chronwardenFrame struct {
	Subject        chronwarden.Subject
	Policy         chronwarden.Policy
	RequiredRoles  []string
	CompletedRoles []string
	// UnknownBlocksAt and DefectBlocksAt are the policy thresholds the decision is taken at.
	UnknownBlocksAt string
	DefectBlocksAt  string
	Producer        *chronwarden.Actor
	Reviewers       []chronwarden.RoleIdentity
}

// obligationRole is the protocol role every obligation is raised under. ponytail: the graph does not model which
// role raised a finding (review units carry none), so every obligation names the generic specialist; upgrade to the
// reviewer's compiled role once policy compilation (#1053/#1096) names one per unit.
const obligationRole = "specialist"

// protocolFailureTitle names the finding Zenchron raises when an attempt ends without an admissible result.
const protocolFailureTitle = "The attempt ended without an admissible result"

// obligationOrigin says whether message is a finding obligation and, if so, which origin raised it (#1025, #1087).
// Review-role, person-raised and external-reviewer findings bind every later candidate until evidence resolves them,
// and so does a lineage carried from a recovered graph. Zenchron's host gates are origins of their own, not obligations:
// the gates that raised them run again on every candidate.
func (graph *workGraph) obligationOrigin(message graphMessage) string {
	if message.Type != messageFinding {
		return ""
	}
	switch {
	case message.Lineage != "":
		return "carried-lineage"
	case message.From == "operator":
		return "person-raised"
	case strings.HasPrefix(message.From, "github:"):
		return "external-reviewer"
	}
	if unit := graph.unit(message.From); unit != nil && unit.Kind == unitReview {
		return "review-role"
	}
	return ""
}

// hostGateOrigin names the gate behind a Zenchron-raised finding, or "" for a message no host gate raised.
func hostGateOrigin(message graphMessage) string {
	switch {
	case message.Type != messageFinding || message.From != zenchronSender:
		return ""
	case message.Title == verificationFindingTitle:
		return "verification-failure"
	case strings.HasPrefix(message.Title, "Merge conflict"):
		return "merge-conflict"
	}
	return "protocol-failure"
}

// obligationReview maps the graph's facts about candidate onto a review-decide request (#1087). Obligations are the
// candidate's new findings, claimed on it, or the carried lineages of earlier candidates. Host gates are origins. Executions,
// proofs and observations stay empty: agent-run evidence is not an authenticated execution receipt, and a person's passed
// finding evidence never clears an obligation. The subject's head is the candidate, whatever the frame says.
func obligationReview(graph *workGraph, candidate string, frame chronwardenFrame) chronwarden.Review {
	subject := frame.Subject
	subject.Head = candidate
	review := chronwarden.Review{Subject: subject, RequiredRoles: frame.RequiredRoles, CompletedRoles: frame.CompletedRoles,
		UnknownBlocksAt: frame.UnknownBlocksAt, DefectBlocksAt: frame.DefectBlocksAt, Policy: frame.Policy,
		Producer: frame.Producer, Reviewers: frame.Reviewers}
	for _, message := range graph.Messages {
		if kind := hostGateOrigin(message); kind != "" {
			// ponytail: the receipt is the message's own identity when no output digest exists; the binary only needs a token.
			review.Origins = append(review.Origins, chronwarden.OriginEvidence{ID: message.lineage(), Commit: message.Commit,
				Kind: kind, Receipt: cmp.Or(message.OutputDigest, message.ID)})
			review.Claims = append(review.Claims, chronwarden.Claim{ID: message.lineage(), Commit: message.Commit})
			continue
		}
		origin := graph.obligationOrigin(message)
		if origin == "" {
			continue
		}
		// ponytail: a finding without a severity counts as high, so the decision fails closed rather than trusting a default.
		finding := chronwarden.Finding{ID: message.lineage(), Role: obligationRole, Severity: cmp.Or(message.Severity, "high"),
			Classification: "unverified", Origin: origin}
		// Only an earlier decision's obligation can be cleared (Chronwarden admits clearances for carried ids alone), so a
		// finding raised on an earlier candidate is carried, and one raised on this candidate is a new finding that is claimed.
		if origin == "carried-lineage" || message.Commit != candidate {
			finding.Origin = "carried-lineage"
			if !slices.ContainsFunc(review.Carried, func(carried chronwarden.Finding) bool { return carried.ID == finding.ID }) {
				review.Carried = append(review.Carried, finding)
			}
			continue
		}
		review.Findings = append(review.Findings, finding)
		review.Claims = append(review.Claims, chronwarden.Claim{ID: finding.ID, Commit: candidate})
	}
	return review
}

// missingFrameFact names the first fact the review frame lacks, or "" when the frame can ask a decision. A decision
// cannot be asked without them, so the candidate stays blocked and the reason says which one is missing.
func missingFrameFact(frame chronwardenFrame) string {
	facts := []struct{ name, value string }{
		{"request", frame.Subject.Request}, {"repository", frame.Subject.Repository}, {"target", frame.Subject.Target},
		{"mode", frame.Subject.Mode}, {"base", frame.Subject.Base}, {"merge-base", frame.Subject.MergeBase},
		{"tree", frame.Subject.Tree}, {"observed repository", frame.Subject.ObservedRepository},
		{"observed target", frame.Subject.ObservedTarget}, {"observed head", frame.Subject.ObservedHead},
		{"observed base", frame.Subject.ObservedBase}, {"observed merge-base", frame.Subject.ObservedMergeBase},
		{"observed tree", frame.Subject.ObservedTree}, {"policy digest", frame.Policy.PinnedSHA256},
		{"unknown-blocks-at", frame.UnknownBlocksAt}, {"defect-blocks-at", frame.DefectBlocksAt},
	}
	for _, fact := range facts {
		if fact.value == "" {
			return fact.name
		}
	}
	if frame.Producer == nil || len(frame.Reviewers) == 0 {
		return "producer and reviewer identities"
	}
	return ""
}
