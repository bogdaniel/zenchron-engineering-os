package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"
)

// What became of a finalized oracle (#1040). Every valuable reproducible test is promoted into a maintained test or kept
// with an explicit disposition; none is silently discarded, so a disposition is appended to a history and never
// overwrites one, and nothing deletes the oracle whatever its disposition.
const (
	dispositionPromoted          = "promoted"
	dispositionDuplicate         = "duplicate"
	dispositionFixtureOnly       = "fixture-only"
	dispositionSensitive         = "sensitive"
	dispositionInvalid           = "invalid"
	dispositionNotApplicable     = "not-applicable"
	dispositionAwaitingAuthority = "awaiting-authority"

	maxOracleDispositions      = 50
	maxDispositionReasonBytes  = 1 << 10
	maxDispositionPromotedRefs = 200
)

var (
	oracleDispositions = []string{dispositionPromoted, dispositionDuplicate, dispositionFixtureOnly, dispositionSensitive,
		dispositionInvalid, dispositionNotApplicable, dispositionAwaitingAuthority}

	errOracleNotFinalized     = errors.New("only a finalized oracle can be given a disposition")
	errOracleDispositionFinal = errors.New("a promoted oracle's disposition is final")
	errOracleSelfDisposition  = errors.New("an oracle's disposition cannot be set by its author")
	errOracleDispositionLimit = errors.New("the oracle's disposition history is full")

	// promotedReference names where the oracle now lives: a pull request (owner/repo#123) or a commit (owner/repo@sha).
	promotedReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}/[A-Za-z0-9._-]{1,100}(#[0-9]{1,9}|@[0-9a-f]{40})$`)
)

// oracleDisposition is one entry of the append-only history. PromotedTo is set for a promotion and nowhere else.
type oracleDisposition struct {
	Disposition string    `json:"disposition"`
	By          string    `json:"by"`
	At          time.Time `json:"at"`
	Reason      string    `json:"reason"`
	PromotedTo  string    `json:"promoted_to,omitempty"`
}

// oracleDispositionInput is what a reviewer supplies; who and when are the host's.
type oracleDispositionInput struct {
	Disposition string `json:"disposition"`
	Reason      string `json:"reason"`
	PromotedTo  string `json:"promoted_to,omitempty"`
}

func validDispositionInput(input oracleDispositionInput) bool {
	if !slices.Contains(oracleDispositions, input.Disposition) || !validOracleText(input.Reason, maxDispositionReasonBytes) {
		return false
	}
	if input.Disposition != dispositionPromoted {
		return input.PromotedTo == ""
	}
	return len(input.PromotedTo) <= maxDispositionPromotedRefs && utf8.ValidString(input.PromotedTo) &&
		promotedReference.MatchString(input.PromotedTo)
}

// current is the latest disposition. A finalized oracle nobody has dispositioned yet is awaiting authority, so no
// finalized oracle is ever without one.
func (oracle frozenOracle) current() string {
	if len(oracle.Dispositions) == 0 {
		return dispositionAwaitingAuthority
	}
	return oracle.Dispositions[len(oracle.Dispositions)-1].Disposition
}

// runnable reports whether protected execution may still be dispatched against the oracle. An oracle found invalid, or
// holding sensitive content, is retained but never run again; a pending expectation for one is not claimed.
func (oracle frozenOracle) runnable() bool {
	current := oracle.current()
	return current != dispositionInvalid && current != dispositionSensitive
}

// validStoredDispositions checks a loaded history: only a finalized oracle has one, every entry is by someone other than
// the author, and nothing follows a promotion.
func validStoredDispositions(oracle frozenOracle) bool {
	if len(oracle.Dispositions) == 0 {
		return true
	}
	if oracle.State != oracleFinalized || len(oracle.Dispositions) > maxOracleDispositions {
		return false
	}
	for index, entry := range oracle.Dispositions {
		if !validDispositionInput(oracleDispositionInput{entry.Disposition, entry.Reason, entry.PromotedTo}) ||
			!githubLoginPattern.MatchString(entry.By) || entry.By == oracle.Author || entry.At.IsZero() ||
			(index > 0 && oracle.Dispositions[index-1].Disposition == dispositionPromoted) {
			return false
		}
	}
	return true
}

// dispose appends a disposition to a finalized oracle. The caller must have established that the reviewer is an
// administrator of an enforced access policy; the author can never set it, so a producer cannot approve its own test's
// fate. A promotion is final, because the original independent evidence stays immutable even when the maintained copy
// evolves.
func (store *oracleStore) dispose(id, reviewer string, input oracleDispositionInput) (frozenOracle, error) {
	if !githubLoginPattern.MatchString(reviewer) || !validDispositionInput(input) {
		return frozenOracle{}, errOracleInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	oracle, found := store.items[id]
	switch {
	case !found:
		return frozenOracle{}, errOracleNotFound
	case oracle.State != oracleFinalized:
		return frozenOracle{}, errOracleNotFinalized
	case reviewer == oracle.Author:
		return frozenOracle{}, errOracleSelfDisposition
	case oracle.current() == dispositionPromoted:
		return frozenOracle{}, errOracleDispositionFinal
	case len(oracle.Dispositions) >= maxOracleDispositions:
		return frozenOracle{}, errOracleDispositionLimit
	}
	before := oracle
	oracle.Dispositions = append(slices.Clone(oracle.Dispositions), oracleDisposition{Disposition: input.Disposition,
		By: reviewer, At: time.Now().UTC(), Reason: input.Reason, PromotedTo: input.PromotedTo})
	store.items[id] = oracle
	if err := store.persistLocked(); err != nil {
		store.items[id] = before
		return frozenOracle{}, fmt.Errorf("persist oracle disposition: %w", err)
	}
	return oracle.clone(), nil
}
