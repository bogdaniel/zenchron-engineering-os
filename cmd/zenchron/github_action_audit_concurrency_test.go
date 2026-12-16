package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type blockingAuditLogFile struct {
	*auditLogFileWrapper
	entered chan<- struct{}
	release <-chan struct{}
}

type auditLogFileWrapper struct{ file *os.File }

func (file *auditLogFileWrapper) Stat() (os.FileInfo, error) { return file.file.Stat() }

func (file *auditLogFileWrapper) Write(data []byte) (int, error) {
	return file.file.Write(data)
}

func (file *blockingAuditLogFile) Write(data []byte) (int, error) {
	written, err := file.file.Write(data[:len(data)/2])
	file.entered <- struct{}{}
	<-file.release
	return written, errors.Join(err, errors.New("write failed after partial append"))
}

func (file *auditLogFileWrapper) Sync() error               { return file.file.Sync() }
func (file *auditLogFileWrapper) Truncate(size int64) error { return file.file.Truncate(size) }
func (file *auditLogFileWrapper) Close() error              { return file.file.Close() }

func TestGitHubActionAuditSerializesFailedRollbackAndAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	previous := []byte("{\"operation\":\"prior\"}\n")
	if err := os.WriteFile(path, previous, 0o600); err != nil {
		t.Fatal(err)
	}
	registry := &workerRegistry{actionAuditPath: path}
	firstWrite, releaseFirst := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	defer release()
	secondOpened := make(chan struct{}, 1)
	var opens atomic.Int32
	open := func(path string) (auditLogFile, error) {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		if opens.Add(1) == 1 {
			return &blockingAuditLogFile{auditLogFileWrapper: &auditLogFileWrapper{file: file}, entered: firstWrite,
				release: releaseFirst}, nil
		}
		secondOpened <- struct{}{}
		return &auditLogFileWrapper{file: file}, nil
	}

	firstResult := make(chan error, 1)
	go func() {
		firstResult <- registry.appendGitHubActionAuditWith(gitHubActionAudit{Operation: "first"}, open)
	}()
	select {
	case <-firstWrite:
	case <-time.After(5 * time.Second):
		t.Fatal("first append did not reach its partial write")
	}
	secondResult := make(chan error, 1)
	secondStarted := make(chan struct{})
	go func() {
		close(secondStarted)
		secondResult <- registry.appendGitHubActionAuditWith(gitHubActionAudit{Operation: "second"}, open)
	}()
	select {
	case <-secondStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("second append did not start")
	}
	select {
	case <-secondOpened:
		t.Fatal("second append opened the audit while the failed append could still roll it back")
	case <-time.After(250 * time.Millisecond):
	}
	release()
	if err := <-firstResult; err == nil {
		t.Fatal("partial first append succeeded")
	}
	if err := <-secondResult; err != nil {
		t.Fatalf("second append failed: %v", err)
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) <= len(previous) || string(contents[:len(previous)]) != string(previous) {
		t.Fatalf("audit prefix after rollback = %q, want %q", contents, previous)
	}
	var record gitHubActionAudit
	if err := json.Unmarshal(contents[len(previous):len(contents)-1], &record); err != nil || record.Operation != "second" {
		t.Fatalf("audit record after rollback = %q, %v", contents[len(previous):], err)
	}
}
