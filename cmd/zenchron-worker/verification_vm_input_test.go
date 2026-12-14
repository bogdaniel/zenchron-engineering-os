package main

import (
	"archive/tar"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// #973: a writer failure (full input archive or disk) must still reap git archive.
func TestCandidateArchiveReapsGitWhenTheWriterFails(t *testing.T) {
	repository := t.TempDir()
	runGit(t, repository, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repository, "big"), make([]byte, 4<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repository, "add", ".")
	runGit(t, repository, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "big")
	commit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
	for name, remaining := range map[string]int64{"header": 100, "mid-file": 1024} {
		writer := tar.NewWriter(&cappedWriter{writer: &strings.Builder{}, remaining: remaining})
		err := writeCandidateArchive(context.Background(), writer, filepath.Join(repository, ".git"), commit)
		if err == nil || !strings.Contains(err.Error(), "rejected") {
			t.Fatalf("%s: err = %v, want the cap rejection", name, err)
		}
		if children := gitChildren(t); children != "" {
			t.Fatalf("%s: git children remain after return: %s", name, children)
		}
	}
}

// gitChildren lists this process's git children, including zombies.
func gitChildren(t *testing.T) string {
	t.Helper()
	output, err := exec.Command("ps", "-A", "-o", "ppid=,pid=,stat=,comm=").Output()
	if err != nil {
		t.Fatal(err)
	}
	var children []string
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 4 && fields[0] == strconv.Itoa(os.Getpid()) && strings.Contains(fields[3], "git") {
			children = append(children, line)
		}
	}
	return strings.Join(children, "; ")
}
