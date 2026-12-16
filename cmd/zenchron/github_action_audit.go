package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"time"
)

// gitHubActionAuditFile is the append-only record of privileged GitHub actions, next to the control plane's state.
const gitHubActionAuditFile = "github-actions.audit.jsonl"

// Outcomes of an audited GitHub action. unknown means the request may have reached GitHub without an answer. For a
// review, the unknown record written before the POST is its intent (operation_id) and is reconciled against GitHub's
// reviews before anything else is published on that pull request (github_review_intents.go); for a merge, an unknown
// record with no later record is an interrupted merge to check on GitHub.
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
	// OperationID names a review publication's intent and its receipt; refusals before the intent carry none.
	OperationID string `json:"operation_id,omitempty"`
}

// appendGitHubActionAudit appends one record through the access audit's writer, which truncates a partial line. Appends
// are serialized, since that truncation is to a size read before the write and reviews read the audit back as an outbox.
func (registry *workerRegistry) appendGitHubActionAudit(record gitHubActionAudit) error {
	return registry.appendGitHubActionAuditWith(record, func(path string) (auditLogFile, error) {
		return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	})
}

// appendGitHubActionAuditWith takes the file opener so a test can stop an append between its partial write and its
// rollback; the audit is a filesystem boundary (§6(b)).
func (registry *workerRegistry) appendGitHubActionAuditWith(
	record gitHubActionAudit, open func(string) (auditLogFile, error),
) error {
	registry.actionAuditMu.Lock()
	defer registry.actionAuditMu.Unlock()
	if registry.actionAuditPath == "" {
		return errors.New("the GitHub action audit has no file")
	}
	if err := cutUnterminatedRecord(registry.actionAuditPath); err != nil {
		return err
	}
	record.Time = time.Now().UTC()
	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := open(registry.actionAuditPath)
	if err != nil {
		return err
	}
	return appendAuditEntry(file, registry.actionAuditPath, append(line, '\n'))
}

// cutUnterminatedRecord removes a record a crash left without its newline. It was never acted on, since every GitHub
// action follows a completed append; left in place, the next record would be glued to it and both would be unreadable.
func cutUnterminatedRecord(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	last := make([]byte, 1)
	if _, err := file.ReadAt(last, info.Size()-1); err != nil || last[0] == '\n' {
		return err
	}
	contents, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	return os.Truncate(path, int64(bytes.LastIndexByte(contents, '\n')+1))
}

// gitHubActionActor names the identity an action was performed as, in an API answer.
type gitHubActionActor struct {
	Role       string `json:"role"`
	ActorLogin string `json:"actor_login,omitempty"`
}

// audit starts the record of operation by actor on candidate of repository ("owner/name") through this binding.
func (binding gitHubBinding) audit(actor, operation, repository string, number int, candidate string) gitHubActionAudit {
	record := gitHubActionAudit{Actor: actor, Role: binding.role, Operation: operation, Repository: repository,
		Number: number, CandidateSHA: candidate}
	if auth := binding.client.appAuth; auth != nil && binding.client.token == "" {
		record.AppID, record.InstallationID = canonicalGitHubID(auth.appID), canonicalGitHubID(auth.installationID)
	}
	return record
}

func (registry *workerRegistry) auditOrLog(record gitHubActionAudit) {
	if err := registry.appendGitHubActionAudit(record); err != nil {
		log.Printf("GitHub %s outcome %s could not be audited: %v", record.Operation, record.Outcome, err)
	}
}

// refuseGitHubAction answers status and audits the refusal; a refusal that cannot be audited is still refused. A 502
// means GitHub could not be read, so it is audited as failed.
func (registry *workerRegistry) refuseGitHubAction(w http.ResponseWriter, record *gitHubActionAudit, status int, message string) {
	record.Outcome, record.Reason = gitHubActionRefused, message
	if status == http.StatusBadGateway {
		record.Outcome = gitHubActionFailed
	}
	if err := registry.appendGitHubActionAudit(*record); err != nil {
		log.Printf("GitHub %s refusal could not be audited: %v", record.Operation, err)
	}
	http.Error(w, message, status)
}
