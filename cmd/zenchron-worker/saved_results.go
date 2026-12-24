package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// savedResult names the file that keeps one finished attempt's encoded result: <run id>-<attempt>.json.
type savedResult struct {
	runID string
	path  string
}

// claim asks for the next run, unless an earlier result still waits for the control plane: until that is settled, the
// control plane may hand out the same finished work to be executed and paid for again (#938).
func (runner *agentRunner) claim(ctx context.Context) (workerapi.AgentRunCommand, bool, error) {
	if settled, err := runner.resultsSettled(ctx); err != nil || !settled {
		return workerapi.AgentRunCommand{}, false, err
	}
	return claimAgentRun(ctx, runner.client, runner.baseURL, runner.workerID)
}

// resultsSettled reports whether no result waits for delivery. When some do, it starts one delivery of each in the
// background, so heartbeats continue; a later claim finds them settled or tries again.
func (runner *agentRunner) resultsSettled(ctx context.Context) (bool, error) {
	if !runner.delivering.TryLock() {
		return false, nil // A result is being delivered now.
	}
	saved, err := runner.savedResults()
	if err != nil || len(saved) == 0 {
		runner.delivering.Unlock()
		return err == nil, err
	}
	runner.running.Go(func() {
		defer runner.delivering.Unlock()
		for _, result := range saved {
			body, err := os.ReadFile(result.path)
			if err == nil {
				_, err = runner.sendResult(ctx, result, body)
			}
			if err != nil {
				log.Printf("deliver the saved result of agent run %s: %v", result.runID, err)
			}
		}
	})
	return false, nil
}

func (runner *agentRunner) savedResults() ([]savedResult, error) {
	entries, err := os.ReadDir(runner.results)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list saved agent run results: %w", err)
	}
	var saved []savedResult
	for _, entry := range entries {
		// Anything else is not a result, such as the temporary file of an interrupted save.
		runID, attempt, found := strings.Cut(entry.Name(), "-")
		if found && validID(runID) && strings.HasSuffix(attempt, ".json") {
			saved = append(saved, savedResult{runID: runID, path: filepath.Join(runner.results, entry.Name())})
		}
	}
	return saved, nil
}

// sendResult delivers a result once. It reports true, and removes the saved copy, when the control plane accepted the
// result, now or before, or refused it for good; the error then says why it was refused.
func (runner *agentRunner) sendResult(ctx context.Context, saved savedResult, body []byte) (bool, error) {
	// The control plane may create the pull request while handling the result.
	client := *runner.client
	client.Timeout = time.Minute
	status, reply, err := putJSON(ctx, &client, agentRunEndpoint(runner.baseURL, runner.workerID, saved.runID, ""), body)
	if err != nil {
		return false, err
	}
	reply = strings.TrimSpace(reply)
	accepted := status == http.StatusOK || status == http.StatusConflict && reply == workerapi.AgentRunResultAlreadyAccepted
	if !accepted {
		err = fmt.Errorf("agent run result returned HTTP %d: %s", status, reply)
		if !refusedForGood(status) {
			return false, err
		}
	}
	if removeErr := os.Remove(saved.path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		log.Printf("could not remove the settled result of agent run %s: %v", saved.runID, removeErr)
	}
	return true, err
}

// refusedForGood reports whether sending the same result again cannot succeed. A missing or replaced worker token is
// the operator's to correct, so the result is kept for it.
func refusedForGood(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	}
	return status >= http.StatusBadRequest && status < http.StatusInternalServerError
}

// writePrivateFile replaces a file only this user can read, whole or not at all, creating its directory when missing.
func writePrivateFile(path string, data []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".zenchron-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(data); err != nil {
		return errors.Join(err, temporary.Close())
	}
	if err := temporary.Sync(); err != nil {
		return errors.Join(err, temporary.Close())
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}
