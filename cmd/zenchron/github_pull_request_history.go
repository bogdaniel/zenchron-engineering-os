package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type gitHubPullRequestHistoryItem struct {
	CreatedAt time.Time  `json:"created_at"`
	ClosedAt  *time.Time `json:"closed_at"`
	MergedAt  *time.Time `json:"merged_at"`
}

type gitHubPullRequestHistory struct {
	Items    []gitHubPullRequestHistoryItem `json:"items"`
	Complete bool                           `json:"complete"`
}

const maxPullRequestHistoryPages = 20

// pagePullRequests visits the repository's pull requests in the given state, newest update first, one page of 100 at a
// time. visit returns false to stop early. The result is incomplete only when maxPages full pages were read and GitHub
// has more; reading that probe page is one extra request.
func (client gitHubClient) pagePullRequests(
	ctx context.Context, owner, repository, state string, maxPages int, visit func([]gitHubPullRequest) bool,
) (bool, error) {
	for page := 1; page <= maxPages+1; page++ {
		query := make(url.Values)
		query.Set("state", state)
		query.Set("per_page", "100")
		query.Set("sort", "updated")
		query.Set("direction", "desc")
		query.Set("page", strconv.Itoa(page))
		body, err := client.requestBytes(ctx, http.MethodGet,
			"/repos/"+owner+"/"+repository+"/pulls", "application/vnd.github+json", query, nil)
		if err != nil {
			return false, err
		}
		var pulls []gitHubPullRequest
		if err := json.Unmarshal(body, &pulls); err != nil {
			return false, err
		}
		if len(pulls) == 0 {
			return true, nil
		}
		if page > maxPages {
			return false, nil
		}
		if !visit(pulls) || len(pulls) < 100 {
			return true, nil
		}
	}
	return true, nil
}

func (client gitHubClient) pullRequestHistory(ctx context.Context, owner, repository string, since time.Time) (gitHubPullRequestHistory, error) {
	items := make([]gitHubPullRequestHistoryItem, 0)
	// ponytail: caps one report at 2,000 PRs per repository; add incremental sync if larger histories are needed.
	complete, err := client.pagePullRequests(ctx, owner, repository, "all", maxPullRequestHistoryPages,
		func(pulls []gitHubPullRequest) bool {
			for _, pull := range pulls {
				items = append(items, gitHubPullRequestHistoryItem{
					CreatedAt: pull.CreatedAt, ClosedAt: pull.ClosedAt, MergedAt: pull.MergedAt,
				})
			}
			lastUpdated := pulls[len(pulls)-1].UpdatedAt
			return since.IsZero() || lastUpdated.IsZero() || !lastUpdated.Before(since)
		})
	if err != nil {
		return gitHubPullRequestHistory{}, err
	}
	return gitHubPullRequestHistory{Items: items, Complete: complete}, nil
}

func (registry *workerRegistry) listGitHubPullRequestHistory(w http.ResponseWriter, r *http.Request) {
	owner, repository, ok := registry.projectRepository(w, r)
	if !ok {
		return
	}
	since, err := reportSince(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	history, err := registry.github.pullRequestHistory(r.Context(), owner, repository, since)
	if err != nil {
		http.Error(w, "GitHub pull-request history is unavailable", http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, history)
}
