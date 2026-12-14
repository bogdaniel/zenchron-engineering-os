package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"time"
)

// gitHubActionAuditFile is the append-only record of privileged GitHub actions, next to the control plane's state.
const gitHubActionAuditFile = "github-actions.audit.jsonl"

// Outcomes of an audited GitHub action. unknown means the request may have reached GitHub without an answer; an
// unknown record with no later record for the same action is an interrupted publication to reconcile on GitHub.
const (
	gitHubActionSucceeded = "succeeded"
	gitHubActionRefused   = "refused"
	gitHubActionFailed    = "failed"
	gitHubActionUnknown   = "unknown"
)

// gitHubActionAudit records who did what as which GitHub identity, on which exact candidate, under what authority and
// with what result. It never holds a token, JWT, key path or GitHub response body.
type gitHubActionAudit struct {
	Time           time.Time `json:"time"`
	Actor          string    `json:"actor"`
	Role           string    `json:"role"`
	AppID          string    `json:"app_id,omitempty"`
	ActorLogin     string    `json:"actor_login,omitempty"`
	InstallationID string    `json:"installation_id,omitempty"`
	Operation      string    `json:"operation"`
	Repository     string    `json:"repository"`
	Number         int       `json:"number"`
	CandidateSHA   string    `json:"candidate_sha,omitempty"`
	Authorization  string    `json:"authorization"`
	Outcome        string    `json:"outcome"`
	ObjectID       string    `json:"object_id,omitempty"`
	Reason         string    `json:"reason,omitempty"`
}

// appendGitHubActionAudit appends one record through the access audit's writer, which truncates a partial line.
func (registry *workerRegistry) appendGitHubActionAudit(record gitHubActionAudit) error {
	if registry.actionAuditPath == "" {
		return errors.New("the GitHub action audit has no file")
	}
	record.Time = time.Now().UTC()
	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(registry.actionAuditPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return appendAuditEntry(file, registry.actionAuditPath, append(line, '\n'))
}

// refuseGitHubAction answers status and audits the refusal; a refusal that cannot be audited is still refused.
func (registry *workerRegistry) refuseGitHubAction(w http.ResponseWriter, record *gitHubActionAudit, status int, message string) {
	record.Outcome, record.Reason = gitHubActionRefused, message
	if err := registry.appendGitHubActionAudit(*record); err != nil {
		log.Printf("GitHub %s refusal could not be audited: %v", record.Operation, err)
	}
	http.Error(w, message, status)
}
