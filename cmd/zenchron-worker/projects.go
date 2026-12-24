package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
)

type discoveredProject struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Branch string `json:"branch"`
	Remote string `json:"git_remote,omitempty"`
	// Head is the source baseline a plan proposed against this checkout records (see planningHead).
	Head string `json:"head,omitempty"`
	Path string `json:"-"`
}

// ponytail: Git metadata is capped at 1 KiB; raise the bound if Git expands the HEAD format.
const maxGitMetadataSize = 1024

func stableID(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:16])
}

// discoveryConcurrency bounds how many checkouts are queried at once.
const discoveryConcurrency = 8

func discoverProjects(root, workerID string) ([]discoveredProject, error) {
	return discoverServedProjects(root, workerID, nil)
}

// discoverServedProjects returns the checkouts this worker may advertise and execute work for. Nothing is cached, so
// every scan sees the checkouts as they are.
func discoverServedProjects(root, workerID string, config *workerConfig) ([]discoveredProject, error) {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	var paths []string
	if isGitCheckout(absoluteRoot) {
		paths = []string{absoluteRoot}
	} else {
		entries, err := os.ReadDir(absoluteRoot)
		if err != nil {
			return nil, fmt.Errorf("read projects root: %w", err)
		}
		for _, entry := range entries {
			// Clones being published and checkouts being deleted sit in Zenchron's own dot folders and are never served.
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), cloneStagingPrefix) ||
				strings.HasPrefix(entry.Name(), deletionStagingPrefix) {
				continue
			}
			if path := filepath.Join(absoluteRoot, entry.Name()); isGitCheckout(path) {
				paths = append(paths, path)
			}
		}
	}
	// Indexed results keep directory order; an unserved checkout leaves its slot empty.
	projects := make([]discoveredProject, len(paths))
	slots := make(chan struct{}, discoveryConcurrency)
	var queries sync.WaitGroup
	for i, path := range paths {
		slots <- struct{}{}
		queries.Go(func() {
			defer func() { <-slots }()
			// The origin is read first: an unserved checkout needs no further Git process.
			if remote := gitRemote(path); config.serves(remote) {
				projects[i] = describeCheckout(path, workerID, remote)
			}
		})
	}
	queries.Wait()
	return slices.DeleteFunc(projects, func(project discoveredProject) bool { return project.Path == "" }), nil
}

func isGitCheckout(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

func projectAt(path, workerID string) discoveredProject {
	return describeCheckout(path, workerID, gitRemote(path))
}

func describeCheckout(path, workerID, remote string) discoveredProject {
	branch := currentBranch(path)
	return discoveredProject{
		ID: stableID(workerID + "\x00" + path), Name: filepath.Base(path),
		Branch: branch, Remote: remote, Head: planningHead(path, branch), Path: path,
	}
}

// planningHead is the commit work on this checkout builds from, which plans record as their source: the checked-out
// commit, or origin's last fetched commit of the branch when the checkout is strictly behind it, since runs then start
// from origin's verified commit and never move the local branch (#722).
func planningHead(path, branch string) string {
	if branch == "" || branch == "Unknown" || branch == "Detached HEAD" {
		return gitHead(path)
	}
	// One process answers both. The closing "--" keeps a missing ref from being read as a file name.
	output, err := gitOutput(context.Background(), "-C", path, "rev-parse", "HEAD^{commit}",
		"refs/remotes/origin/"+branch+"^{commit}", "--")
	revisions := strings.Fields(output)
	if err != nil || len(revisions) != 3 {
		// Usually origin has no such branch.
		return gitHead(path)
	}
	head, origin := revisions[0], revisions[1]
	if origin == head {
		return head
	}
	// Not an ancestor (ahead or diverged) and a Git failure both keep the checkout's own head: never a guess.
	// ponytail: a behind, ahead or diverged checkout costs a second process per scan; batch if that becomes common.
	if _, err := gitOutput(context.Background(), "-C", path, "merge-base", "--is-ancestor", head, origin); err != nil {
		return head
	}
	return origin
}

func gitHead(path string) string {
	head, err := gitOutput(context.Background(), "-C", path, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(head)
}

func gitRemote(path string) string {
	// The configured URL is the repository's identity; url.<base>.insteadOf only changes transport.
	remote, err := gitOutput(context.Background(), "-C", path, "config", "--get", "remote.origin.url")
	if err != nil {
		return ""
	}
	return repositoryLocator(remote)
}

func repositoryLocator(remote string) string {
	remote = strings.TrimSpace(remote)
	var host, path string
	if strings.Contains(remote, "://") {
		parsed, err := url.Parse(remote)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http" && parsed.Scheme != "ssh") {
			return ""
		}
		host = parsed.Hostname()
		if host == "" {
			return ""
		}
		if port := parsed.Port(); port != "" {
			host = net.JoinHostPort(host, port)
		}
		path = parsed.Path
	} else {
		remoteHost, remotePath, ok := strings.Cut(remote, ":")
		if !ok {
			return ""
		}
		if userAt := strings.LastIndex(remoteHost, "@"); userAt >= 0 {
			remoteHost = remoteHost[userAt+1:]
		}
		host, path = remoteHost, remotePath
	}
	host = strings.ToLower(host)
	if host == "" || strings.ContainsAny(host, "@/?#\\\r\n ") {
		return ""
	}
	if parsedHost, err := url.Parse("https://" + host); err != nil || parsedHost.Hostname() == "" {
		return ""
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return ""
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "@?#\\\r\n \t") {
			return ""
		}
	}
	locator := host + "/" + strings.Join(parts, "/")
	if len(locator) > 512 {
		return ""
	}
	return locator
}

func currentBranch(path string) string {
	metadata := filepath.Join(path, ".git")
	info, err := os.Lstat(metadata)
	if err != nil {
		return "Unknown"
	}
	gitDir := metadata
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return "Unknown"
		}
		pointer, err := readGitMetadata(metadata, info.Size())
		if err != nil {
			return "Unknown"
		}
		directive, target, ok := strings.Cut(strings.TrimSpace(string(pointer)), "gitdir: ")
		if !ok || directive != "" || target == "" {
			return "Unknown"
		}
		gitDir = target
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(path, gitDir)
		}
		gitDir = filepath.Clean(gitDir)
		if filepath.Base(filepath.Dir(gitDir)) != "worktrees" ||
			filepath.Base(filepath.Dir(filepath.Dir(gitDir))) != ".git" {
			return "Unknown"
		}
	}
	gitInfo, err := os.Lstat(gitDir)
	if err != nil || !gitInfo.IsDir() {
		return "Unknown"
	}
	headPath := filepath.Join(gitDir, "HEAD")
	headInfo, err := os.Lstat(headPath)
	if err != nil || !headInfo.Mode().IsRegular() {
		return "Unknown"
	}
	head, err := readGitMetadata(headPath, headInfo.Size())
	if err != nil {
		return "Unknown"
	}
	value := strings.TrimSpace(string(head))
	if branch, ok := strings.CutPrefix(value, "ref: refs/heads/"); ok && validBranchName(branch) {
		return branch
	}
	if revision, err := hex.DecodeString(value); err == nil && len(revision) >= 20 {
		return "Detached HEAD"
	}
	return "Unknown"
}

func readGitMetadata(path string, size int64) ([]byte, error) {
	if size < 0 || size > maxGitMetadataSize {
		return nil, fmt.Errorf("git metadata is too large")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, maxGitMetadataSize+1))
}

func validBranchName(branch string) bool {
	if branch == "" || len(branch) > 255 || strings.Contains(branch, "..") || strings.Contains(branch, "//") ||
		strings.HasPrefix(branch, ".") || strings.HasSuffix(branch, ".") || strings.Contains(branch, "@{") {
		return false
	}
	for _, character := range branch {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}
