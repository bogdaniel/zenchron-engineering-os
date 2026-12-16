package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/updater"
)

type trustedBranch struct {
	Name      string `json:"name"`
	Protected bool   `json:"protected"`
	Commit    struct {
		SHA    string `json:"sha"`
		Commit struct {
			Tree struct {
				SHA string `json:"sha"`
			} `json:"tree"`
		} `json:"commit"`
	} `json:"commit"`
}

type requiredChecks struct {
	Contexts []string `json:"contexts"`
	Checks   []struct {
		Context string `json:"context"`
		AppID   int    `json:"app_id"`
	} `json:"checks"`
}

type branchRules []struct {
	Type       string `json:"type"`
	Parameters struct {
		RequiredStatusChecks []struct {
			Context       string `json:"context"`
			IntegrationID int    `json:"integration_id"`
		} `json:"required_status_checks"`
	} `json:"parameters"`
}

const githubUpdatePageSize, githubUpdateMaxPages = 100, 100

// errRequiredCheckFailed marks a required check that completed without success. Any other verification error (a check
// still running, cancelled or missing, an unreadable answer, no required checks) is not a verdict yet.
var errRequiredCheckFailed = errors.New("a required check failed")

func (client gitHubClient) trustedMain(ctx context.Context, repository string) (updater.Candidate, error) {
	candidate := updater.Candidate{Repository: repository}
	if err := updater.ValidateRepository(repository); err != nil {
		return updater.Candidate{}, err
	}
	if !client.authConfigured() {
		return updater.Candidate{}, errors.New("GitHub authentication is required to verify protected main")
	}
	base := "/repos/" + repository
	var branch trustedBranch
	if err := client.getJSON(ctx, base+"/branches/main", &branch); err != nil {
		return updater.Candidate{}, fmt.Errorf("read trusted main: %w", err)
	}
	if branch.Name != "main" || branch.Commit.SHA == "" || branch.Commit.Commit.Tree.SHA == "" {
		return updater.Candidate{}, errors.New("GitHub returned an incomplete main revision")
	}
	candidate.Commit, candidate.Tree = strings.ToLower(branch.Commit.SHA), strings.ToLower(branch.Commit.Commit.Tree.SHA)
	if err := candidate.Validate(); err != nil {
		return updater.Candidate{}, fmt.Errorf("GitHub returned an invalid main revision: %w", err)
	}
	var commit struct {
		SHA    string `json:"sha"`
		Commit struct {
			Tree struct {
				SHA string `json:"sha"`
			} `json:"tree"`
			Verification struct {
				Verified bool `json:"verified"`
			} `json:"verification"`
		} `json:"commit"`
	}
	if err := client.getJSON(ctx, base+"/commits/"+candidate.Commit, &commit); err != nil {
		return updater.Candidate{}, fmt.Errorf("verify main commit metadata: %w", err)
	}
	if strings.ToLower(commit.SHA) != candidate.Commit || strings.ToLower(commit.Commit.Tree.SHA) != candidate.Tree ||
		!commit.Commit.Verification.Verified {
		return updater.Candidate{}, errors.New("GitHub cannot verify the exact main commit, tree and signature")
	}
	checks, err := client.requiredChecksFor(ctx, base, "main", branch.Protected)
	if err != nil {
		return updater.Candidate{}, err
	}
	if err := client.verifyRequiredChecks(ctx, base, candidate.Commit, checks); err != nil {
		return updater.Candidate{}, err
	}
	var pulls []struct {
		MergedAt *string `json:"merged_at"`
		Base     struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := client.getJSON(ctx, base+"/commits/"+candidate.Commit+"/pulls", &pulls); err != nil {
		return updater.Candidate{}, fmt.Errorf("verify merged pull request for main: %w", err)
	}
	for _, pull := range pulls {
		if pull.MergedAt != nil && pull.Base.Ref == "main" {
			return candidate, nil
		}
	}
	return updater.Candidate{}, errors.New("trusted main revision is not associated with a merged PR targeting main")
}

// requiredChecksFor reads the status checks that rulesets and classic protection require on branch. protected is
// GitHub's protected flag for the branch, so an unreadable classic record is reported instead of read as "none".
func (client gitHubClient) requiredChecksFor(ctx context.Context, base, branch string, protected bool) (requiredChecks, error) {
	var rules branchRules
	for page := 1; page <= githubUpdateMaxPages; page++ {
		var pageRules branchRules
		query := url.Values{"per_page": {strconv.Itoa(githubUpdatePageSize)}, "page": {strconv.Itoa(page)}}
		rulesErr := client.getJSONQuery(ctx, base+"/rules/branches/"+url.PathEscape(branch), query, &pageRules)
		if rulesErr != nil {
			if page == 1 && githubNotFound(rulesErr) {
				break
			}
			return requiredChecks{}, fmt.Errorf("verify %s rulesets: %w", branch, rulesErr)
		}
		rules = append(rules, pageRules...)
		if len(pageRules) < githubUpdatePageSize {
			break
		}
		if page == githubUpdateMaxPages {
			return requiredChecks{}, fmt.Errorf("%s branch rules exceeded the bounded pagination limit", branch)
		}
	}
	checks := requiredChecks{}
	for _, rule := range rules {
		if rule.Type != "required_status_checks" {
			continue
		}
		for _, check := range rule.Parameters.RequiredStatusChecks {
			if check.Context != "" {
				checks.Checks = append(checks.Checks, struct {
					Context string `json:"context"`
					AppID   int    `json:"app_id"`
				}{Context: check.Context, AppID: check.IntegrationID})
			}
		}
	}
	var protection struct {
		Required requiredChecks `json:"required_status_checks"`
	}
	protectionErr := client.getJSON(ctx, base+"/branches/"+url.PathEscape(branch)+"/protection", &protection)
	if protectionErr != nil && !githubNotFound(protectionErr) {
		return requiredChecks{}, fmt.Errorf("verify %s branch protection: %w", branch, protectionErr)
	}
	// Ruleset-only protection has no classic record (404); its required checks were read above.
	if protectionErr != nil && protected && len(checks.Checks) == 0 {
		return requiredChecks{}, fmt.Errorf("%s is protected but its branch-protection checks are unreadable; grant the GitHub App Administration: read permission", branch)
	}
	checks.Contexts = append(checks.Contexts, protection.Required.Contexts...)
	checks.Checks = append(checks.Checks, protection.Required.Checks...)
	return checks, nil
}

// governancePaths are the files that decide what makes a revision trusted: CI and repository settings, agent policy and
// the file-size gate. A candidate that changes one cannot authorize its own adoption (#1027).
var governancePaths = []string{".github/", "AGENTS.md", "CLAUDE.md", "file-size-exceptions.tsv", "scripts/check_file_sizes.py"}

// maxComparedFiles is the most changed files GitHub lists in one comparison.
const maxComparedFiles = 300

// changedGovernancePath returns the first governance file that candidate changes relative to running, or "" when none.
// It fails when GitHub cannot show every changed file of a fast-forward from running to candidate.
func (client gitHubClient) changedGovernancePath(ctx context.Context, repository, running, candidate string) (string, error) {
	var comparison struct {
		Status string `json:"status"`
		Files  []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
		} `json:"files"`
	}
	// Changed files are listed on the first page only; one commit per page keeps the response small.
	query := url.Values{"per_page": {"1"}, "page": {"1"}}
	if err := client.getJSONQuery(ctx, "/repos/"+repository+"/compare/"+running+"..."+candidate, query, &comparison); err != nil {
		return "", fmt.Errorf("compare the running revision with the candidate: %w", err)
	}
	if comparison.Status != "ahead" {
		return "", fmt.Errorf("the candidate is not a fast-forward of the running revision (%q)", comparison.Status)
	}
	if len(comparison.Files) >= maxComparedFiles {
		return "", errors.New("the candidate changes too many files for GitHub to list them all")
	}
	for _, changed := range comparison.Files {
		for _, name := range []string{changed.Filename, changed.PreviousFilename} {
			for _, path := range governancePaths {
				if name != "" && (name == path || strings.HasSuffix(path, "/") && strings.HasPrefix(name, path)) {
					return name, nil
				}
			}
		}
	}
	return "", nil
}

func verifyCurrentTrustedCandidate(ctx context.Context, client gitHubClient, candidate updater.Candidate) error {
	latest, err := client.trustedMain(ctx, candidate.Repository)
	if err != nil {
		return fmt.Errorf("trusted main is no longer verifiable: %w", err)
	}
	if latest.Commit != candidate.Commit || latest.Tree != candidate.Tree {
		return errors.New("trusted main advanced during release preparation")
	}
	return nil
}

func (client gitHubClient) gitFetchCredential(ctx context.Context) (string, error) {
	if client.token != "" {
		return client.token, nil
	}
	if client.appAuth == nil || !client.appAuth.configured() {
		return "", errors.New("GitHub authentication is required to fetch the trusted source")
	}
	return client.appAuth.accessToken(ctx, client)
}

// checkVerdict orders a required check's results from best to worst, so combining results keeps the worst.
type checkVerdict int

const (
	checkSucceeded checkVerdict = iota
	checkUnfinished
	checkFailed
)

func statusVerdict(state string) checkVerdict {
	switch state {
	case "success":
		return checkSucceeded
	case "pending":
		return checkUnfinished
	}
	return checkFailed
}

// runVerdict reads a cancelled or stale run as no verdict: CI cancels a superseded run, which says nothing about the commit.
func runVerdict(status, conclusion string) checkVerdict {
	switch {
	case status != "completed" || conclusion == "cancelled" || conclusion == "stale":
		return checkUnfinished
	case conclusion == "success":
		return checkSucceeded
	}
	return checkFailed
}

// verifyRequiredChecks returns nil only when every required check succeeded on commit. A completed required check that
// did not succeed wraps errRequiredCheckFailed; every other error means no verdict yet.
func (client gitHubClient) verifyRequiredChecks(ctx context.Context, base, commit string, required requiredChecks) error {
	type checkKey struct {
		name  string
		appID int
	}
	type checkResult struct {
		updated time.Time
		verdict checkVerdict
	}
	checks := make(map[checkKey]struct{}, len(required.Contexts)+len(required.Checks))
	for _, context := range required.Contexts {
		checks[checkKey{name: context, appID: -1}] = struct{}{}
	}
	for _, check := range required.Checks {
		appID := check.AppID
		if appID == 0 {
			appID = -1
		}
		checks[checkKey{name: check.Context, appID: appID}] = struct{}{}
	}
	if len(checks) == 0 {
		return errors.New("the branch has no required status checks configured")
	}
	// ponytail: caps this commit-scoped verification at 10,000 results; increase only for repositories that exceed it.
	statuses := make(map[checkKey]checkResult)
	for page := 1; page <= githubUpdateMaxPages; page++ {
		var pageStatuses []struct {
			Context   string    `json:"context"`
			State     string    `json:"state"`
			UpdatedAt time.Time `json:"updated_at"`
		}
		query := url.Values{"per_page": {strconv.Itoa(githubUpdatePageSize)}, "page": {strconv.Itoa(page)}}
		if err := client.getJSONQuery(ctx, base+"/commits/"+commit+"/statuses", query, &pageStatuses); err != nil {
			return fmt.Errorf("read commit statuses: %w", err)
		}
		for _, status := range pageStatuses {
			key := checkKey{name: status.Context, appID: -1}
			if _, required := checks[key]; !required {
				continue
			}
			// The newest status wins; at the same time the worse one does.
			previous, seen := statuses[key]
			verdict := statusVerdict(status.State)
			if seen && (status.UpdatedAt.Before(previous.updated) || status.UpdatedAt.Equal(previous.updated) && verdict < previous.verdict) {
				continue
			}
			statuses[key] = checkResult{updated: status.UpdatedAt, verdict: verdict}
		}
		if len(pageStatuses) < githubUpdatePageSize {
			break
		}
		if page == githubUpdateMaxPages {
			return errors.New("commit statuses exceeded the bounded pagination limit")
		}
	}
	runs := make(map[checkKey]checkResult)
	for page := 1; page <= githubUpdateMaxPages; page++ {
		var pageResult struct {
			CheckRuns []struct {
				Name        string    `json:"name"`
				Status      string    `json:"status"`
				Conclusion  string    `json:"conclusion"`
				StartedAt   time.Time `json:"started_at"`
				CompletedAt time.Time `json:"completed_at"`
				App         struct {
					ID int `json:"id"`
				} `json:"app"`
			} `json:"check_runs"`
		}
		query := url.Values{"per_page": {strconv.Itoa(githubUpdatePageSize)}, "page": {strconv.Itoa(page)}, "filter": {"all"}}
		if err := client.getJSONQuery(ctx, base+"/commits/"+commit+"/check-runs", query, &pageResult); err != nil {
			return fmt.Errorf("read commit check runs: %w", err)
		}
		for _, check := range pageResult.CheckRuns {
			for key := range checks {
				if key.name != check.Name || (key.appID != -1 && key.appID != check.App.ID) {
					continue
				}
				verdict := runVerdict(check.Status, check.Conclusion)
				updated := check.CompletedAt
				if updated.IsZero() {
					updated = check.StartedAt
				}
				previous, seen := runs[key]
				if !seen || updated.After(previous.updated) || updated.Equal(previous.updated) && verdict > previous.verdict {
					runs[key] = checkResult{updated: updated, verdict: verdict}
				}
			}
		}
		if len(pageResult.CheckRuns) < githubUpdatePageSize {
			break
		}
		if page == githubUpdateMaxPages {
			return errors.New("commit check runs exceeded the bounded pagination limit")
		}
	}
	var failed, unfinished []string
	for key := range checks {
		status, hasStatus := statuses[key]
		run, hasRun := runs[key]
		verdict := status.verdict
		if hasRun {
			verdict = max(verdict, run.verdict)
		}
		switch {
		case !hasStatus && !hasRun:
			unfinished = append(unfinished, key.name)
		case verdict == checkFailed:
			failed = append(failed, key.name)
		case verdict == checkUnfinished:
			unfinished = append(unfinished, key.name)
		}
	}
	slices.Sort(failed)
	slices.Sort(unfinished)
	if len(failed) > 0 {
		return fmt.Errorf("required check %q did not succeed: %w", failed[0], errRequiredCheckFailed)
	}
	if len(unfinished) > 0 {
		return fmt.Errorf("required check %q has not finished successfully", unfinished[0])
	}
	return nil
}

func (client gitHubClient) getJSON(ctx context.Context, path string, target any) error {
	return client.getJSONQuery(ctx, path, nil, target)
}

func (client gitHubClient) getJSONQuery(ctx context.Context, path string, query url.Values, target any) error {
	body, err := client.requestBytes(ctx, http.MethodGet, path, "application/vnd.github+json", query, nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("decode GitHub response: %w", err)
	}
	return nil
}

func githubNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "GitHub returned HTTP 404")
}
