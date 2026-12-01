package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

const gitHubAPIURL = "https://api.github.com"

// withGitHubAccount adds the worker's own GitHub account to its configuration. Any failure leaves the account
// unset, which only means new clones need a worker.json entry; it never widens what the worker serves.
// A pinned github_account in worker.json must match, or no account is served by default.
func withGitHubAccount(ctx context.Context, config *workerConfig, apiURL string) *workerConfig {
	account, err := resolveGitHubAccount(ctx, apiURL)
	if err != nil {
		log.Printf("worker GitHub account: %v; new clones need a worker.json entry", err)
	}
	if config == nil {
		config = &workerConfig{unlisted: true}
	}
	if account != "" && config.GitHubAccount != "" && !strings.EqualFold(account, config.GitHubAccount) {
		log.Printf("worker GitHub account: Git is signed in as %s, but worker.json pins %s; serving neither by default",
			account, config.GitHubAccount)
		account = ""
	}
	config.account = account
	if account != "" {
		log.Printf("worker GitHub account: %s; its repositories are served without a worker.json entry", account)
	}
	return config
}

// resolveGitHubAccount returns the GitHub login of the credentials this worker's Git already uses for github.com,
// so the worker serves its own account's repositories without a worker.json entry. The token is read from Git's
// credential helper for one GET /user call and is never stored, logged, or sent anywhere else. It returns "" when
// Git has no GitHub sign-in; the worker then clones only what worker.json lists.
// ponytail: resolved once at startup; a different Git sign-in takes effect after a worker restart.
func resolveGitHubAccount(ctx context.Context, apiURL string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	fill := exec.CommandContext(ctx, "git", "credential", "fill")
	fill.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	// Never prompt: the worker runs unattended.
	fill.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=", "SSH_ASKPASS=")
	// A helper that leaves a child holding the pipes must not stall startup past the timeout.
	fill.WaitDelay = 2 * time.Second
	output, err := fill.Output()
	if err != nil {
		return "", nil // no stored GitHub credential
	}
	var token string
	for scanner := bufio.NewScanner(strings.NewReader(string(output))); scanner.Scan(); {
		if value, found := strings.CutPrefix(scanner.Text(), "password="); found {
			token = value
		}
	}
	if token == "" {
		return "", nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/user", nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", errors.New("could not reach GitHub to identify the worker's account")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", nil // the stored credential is not a valid GitHub token
	}
	var user struct {
		Login string `json:"login"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, response.Body, 1<<20)).Decode(&user); err != nil ||
		!cloneOwnerPattern.MatchString(user.Login) {
		return "", errors.New("GitHub returned an unusable account for the worker's credentials")
	}
	return user.Login, nil
}
