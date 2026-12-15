package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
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

// #972: the verified files are the commit's files, whatever export rules the repository sets for distribution archives.
func TestCandidateArchiveIgnoresExportAttributes(t *testing.T) {
	repository := t.TempDir()
	runGit(t, repository, "init", "-q", "-b", "main")
	files := map[string]string{
		"testdata/golden.txt": "gold\n",
		"version.txt":         "v=$Format:%H$\n",
		".gitattributes":      "testdata export-ignore\nversion.txt export-subst\n",
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Join(repository, filepath.Dir(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repository, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, repository, "add", ".")
	runGit(t, repository, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "c")
	commit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
	gitDir := filepath.Join(repository, ".git")
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writeCandidateArchive(context.Background(), writer, gitDir, commit); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	reader := tar.NewReader(&archive)
	for header, err := reader.Next(); err != io.EOF; header, err = reader.Next() {
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		got[header.Name] = string(content)
	}
	for name, content := range files {
		if got["candidate/"+name] != content {
			t.Errorf("candidate/%s = %q, want the committed %q", name, got["candidate/"+name], content)
		}
	}
	if _, err := os.Stat(filepath.Join(gitDir, "info", "attributes")); !os.IsNotExist(err) {
		t.Errorf("the attribute override was left in the Git directory: %v", err)
	}
}

// #972: the worker's own Git configuration must not change the guest's working tree (export rules are covered by
// TestCandidateArchiveIgnoresExportAttributes), and the archive leaves nothing in the guest's Git directory, so the
// guest's Git status is clean and its files, modes and links are the commit's.
func TestCandidateArchiveIsTheCommittedTree(t *testing.T) {
	repository := t.TempDir()
	files := map[string]string{
		".gitattributes": "crlf.txt text eol=crlf\n",
		"plain.txt":      "a\n",
		"crlf.txt":       "one\ntwo\n",
		"run.sh":         "#!/bin/sh\n",
	}
	for name, content := range files {
		path := filepath.Join(repository, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(repository, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside", filepath.Join(repository, "link")); err != nil {
		t.Fatal(err)
	}
	runGit(t, repository, "init", "-q", "-b", "main")
	runGit(t, repository, "add", ".")
	runGit(t, repository, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "candidate")
	commit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
	// Set only after the commit, so the host's autocrlf affects the archive and not what was committed.
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[core]\n\tautocrlf = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)

	input := filepath.Join(t.TempDir(), "input.tar")
	gitDir := filepath.Join(repository, ".git")
	manifest := vmManifest{Run: verificationRunID, Commit: commit}
	if err := writeVMInput(context.Background(), input, t.TempDir(), gitDir, &verificationVM{}, manifest,
		runWorkspace{}); err != nil {
		t.Fatal(err)
	}
	extracted := t.TempDir()
	if output, err := exec.Command("tar", "-xf", input, "-C", extracted).CombinedOutput(); err != nil {
		t.Fatalf("tar -xf: %v: %s", err, output)
	}
	candidate := filepath.Join(extracted, "candidate")
	for name := range files {
		if name == "crlf.txt" {
			continue // Its own eol=crlf applies as in a checkout; the clean status below covers it.
		}
		got, err := os.ReadFile(filepath.Join(candidate, name))
		if err != nil {
			t.Errorf("%s is missing from the guest's working tree: %v", name, err)
			continue
		}
		if want := runGit(t, repository, "cat-file", "blob", commit+":"+name); string(got) != want {
			t.Errorf("%s = %q, want the committed %q", name, got, want)
		}
	}
	if got, err := os.ReadFile(filepath.Join(candidate, "crlf.txt")); err != nil || string(got) != "one\r\ntwo\r\n" {
		t.Errorf("crlf.txt = %q, %v; want it checked out with its eol=crlf", got, err)
	}
	if info, err := os.Stat(filepath.Join(candidate, "run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh lost its executable mode: %v, %v", info, err)
	}
	if target, err := os.Readlink(filepath.Join(candidate, "link")); err != nil || target != "../../outside" {
		t.Errorf("link = %q, %v; want the symbolic link itself", target, err)
	}
	for _, leftover := range []string{filepath.Join(gitDir, "info", "attributes"), filepath.Join(candidate, ".git", "info")} {
		if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists after the archive: %v", leftover, err)
		}
	}
	status := exec.Command("git", "-C", candidate, "status", "--porcelain")
	status.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	output, err := status.CombinedOutput()
	if err != nil || len(bytes.TrimSpace(output)) != 0 {
		t.Errorf("the guest's git status = %q, %v; want clean", output, err)
	}
}

// #972: an attributes file the worker did not write is neither replaced nor removed.
func TestCandidateArchiveKeepsAnExistingAttributesFile(t *testing.T) {
	repository := t.TempDir()
	runGit(t, repository, "init", "-q", "-b", "main")
	runGit(t, repository, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "c")
	attributes := filepath.Join(repository, ".git", "info", "attributes")
	if err := os.WriteFile(attributes, []byte("owner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeCandidateArchive(context.Background(), tar.NewWriter(io.Discard), filepath.Join(repository, ".git"),
		"HEAD"); err == nil {
		t.Fatal("the archive overrode an existing info/attributes")
	}
	if got, err := os.ReadFile(attributes); err != nil || string(got) != "owner\n" {
		t.Errorf("info/attributes = %q, %v; want it untouched", got, err)
	}
}
