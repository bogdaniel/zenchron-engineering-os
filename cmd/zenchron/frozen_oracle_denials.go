package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"
)

// maxDenialRecords bounds the denial log. ponytail: one list in the oracle state file, so refusals beyond the bound are
// answered 500 rather than dropped; move the log to its own append-only file if it is ever reached.
const maxDenialRecords = 10000

var errDenialLogFull = errors.New("the denial record log is full")

// denialRecord is the durable answer to who was refused which operation and by which rule (#1040). It lives in the oracle
// state file, the durable owner of oracle and independent-execution authority. Nothing deletes a record, and Sequence is
// its position in the log, so the numbering survives restart. Subject is the oracle ID (a prefix of its digest) or the
// worker ID the operation named.
type denialRecord struct {
	Sequence  int       `json:"sequence"`
	At        time.Time `json:"at"`
	Operation string    `json:"operation"`
	Actor     string    `json:"actor,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	Rule      string    `json:"rule"`
	// Repeats counts the refusals after the first that named the same operation, actor, subject and rule, and LastAt is the
	// latest of them, so a worker that keeps polling a refused endpoint is one record, not a flood.
	Repeats int       `json:"repeats,omitempty"`
	LastAt  time.Time `json:"last_at,omitzero"`
}

// validStoredDenials refuses a log that was edited or truncated: sequences run 1..n, and every record names its operation
// and rule.
func validStoredDenials(denials []denialRecord) error {
	if len(denials) > maxDenialRecords {
		return errors.New("denial log exceeds its bound")
	}
	for index, denial := range denials {
		if denial.Sequence != index+1 || denial.Operation == "" || denial.Rule == "" || denial.At.IsZero() {
			return fmt.Errorf("denial record %d is invalid or was altered", index+1)
		}
	}
	return nil
}

// recordDenial appends a denial and persists it before returning, so a refusal that returns an error was recorded. A repeat
// of an earlier refusal updates that record instead.
func (store *oracleStore) recordDenial(denial denialRecord) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	now := time.Now().UTC()
	// ponytail: linear scan, fine below the 10k bound; index by key if the bound is ever raised.
	for index := range store.denials {
		seen := &store.denials[index]
		if seen.Operation != denial.Operation || seen.Actor != denial.Actor || seen.Subject != denial.Subject || seen.Rule != denial.Rule {
			continue
		}
		before := *seen
		seen.Repeats, seen.LastAt = seen.Repeats+1, now
		if err := store.persistLocked(); err != nil {
			*seen = before
			return fmt.Errorf("persist denial record: %w", err)
		}
		return nil
	}
	if len(store.denials) >= maxDenialRecords {
		return errDenialLogFull
	}
	denial.Sequence, denial.At = len(store.denials)+1, now
	store.denials = append(store.denials, denial)
	if err := store.persistLocked(); err != nil {
		store.denials = store.denials[:len(store.denials)-1]
		return fmt.Errorf("persist denial record: %w", err)
	}
	return nil
}

// refuseAndRecord answers a refused request. The refusal is recorded before the caller sees the status; when the record
// cannot be stored the request is still refused, but with 500 so the failed write is never silent.
func (store *oracleStore) refuseAndRecord(w http.ResponseWriter, denial denialRecord, status int, message string) {
	if err := store.recordDenial(denial); err != nil {
		log.Printf("could not record denial of %s: %v", denial.Operation, err)
		http.Error(w, "the refusal could not be recorded", http.StatusInternalServerError)
		return
	}
	http.Error(w, message, status)
}
