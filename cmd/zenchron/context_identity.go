package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// recordContext stores the identity of what the worker receives as context for attempt: the task prompt and the agent
// profile (system and goal prompts, instruction packs, persona), as serialized in the command. A failure to record is
// logged, not fatal: the worker already holds the lease, and the measurement is reported as missing rather than invented.
func (store *agentRunStore) recordContext(runID string, attempt int, prompt string, profile workerapi.AgentProfile) {
	content, err := json.Marshal(struct {
		Prompt  string                 `json:"prompt"`
		Profile workerapi.AgentProfile `json:"profile"`
	}{prompt, profile})
	if err != nil {
		log.Printf("record context identity of run %s attempt %d: %v", runID, attempt, err)
		return
	}
	sum := sha256.Sum256(content)
	_, status, message := store.update(runID, func(item *agentRun) (int, string) {
		last := len(item.AttemptLog) - 1
		if last < 0 || item.AttemptLog[last].Attempt != attempt {
			return http.StatusConflict, "the attempt is no longer current"
		}
		item.AttemptLog[last].ContextDigest, item.AttemptLog[last].ContextBytes = hex.EncodeToString(sum[:]), len(content)
		return 0, ""
	})
	if status != 0 {
		log.Printf("record context identity of run %s attempt %d: %s", runID, attempt, message)
	}
}

// sumContext measures the context Zenchron itself compiled for a graph's attempts: bytes sent, how many attempts have a
// recorded identity, and how many received exactly the context an earlier attempt of the same unit already received.
// Provider-side reading is not in it; it is the part of the input Zenchron controls.
func (measured *deliveryMeasurements) sumContext(graph workGraph, runs map[string]agentRun) {
	attempts := 0
	for _, unit := range graph.Units {
		seen := map[string]bool{}
		for _, id := range unit.RunIDs {
			for _, attempt := range runs[id].AttemptLog {
				attempts++
				if attempt.ContextDigest == "" {
					continue
				}
				measured.AttemptsWithContext++
				if measured.ContextBytes == nil {
					measured.ContextBytes = new(int64)
				}
				*measured.ContextBytes += int64(attempt.ContextBytes)
				if seen[attempt.ContextDigest] {
					measured.RepeatedContexts++
				}
				seen[attempt.ContextDigest] = true
			}
		}
	}
	if measured.ContextBytes == nil {
		measured.Unknown = append(measured.Unknown, "context_bytes")
	} else if measured.AttemptsWithContext < attempts {
		measured.Unknown = append(measured.Unknown, "context_bytes_for_some_attempts")
	}
}
