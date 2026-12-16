package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubActionAuditCutsUnterminatedTailBeforeAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), gitHubActionAuditFile)
	previous := "{\"operation\":\"prior\"}\n"
	partial := "{\"operation\":\"interrupted"
	if err := os.WriteFile(path, []byte(previous+partial), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := &workerRegistry{actionAuditPath: path}
	if err := registry.appendGitHubActionAudit(gitHubActionAudit{Operation: "recovered"}); err != nil {
		t.Fatal(err)
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(contents), "\n"), "\n")
	if len(lines) != 2 || lines[0] != strings.TrimSuffix(previous, "\n") {
		t.Fatalf("audit lines after recovery = %q", lines)
	}
	var recovered gitHubActionAudit
	if err := json.Unmarshal([]byte(lines[1]), &recovered); err != nil || recovered.Operation != "recovered" {
		t.Fatalf("recovered audit record = %q, %v", lines[1], err)
	}
}
