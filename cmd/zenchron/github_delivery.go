package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// GitHub reads and writes used by the issue-to-pull-request delivery path.

// ponytail: caps review/check history at 10,000 records; increase if a pull request exceeds that history.
const maxGitHubPages = 100

type gitHubIssueComment struct {
	Body              string `json:"body"`
	AuthorAssociation string `json:"author_association"`
	User              struct {
		Login string `json:"login"`
	} `json:"user"`
}

type gitHubReview struct {
	ID                int64     `json:"id"`
	State             string    `json:"state"`
	CommitID          string    `json:"commit_id"`
	Body              string    `json:"body"`
	AuthorAssociation string    `json:"author_association"`
	SubmittedAt       time.Time `json:"submitted_at"`
	User              struct {
		Login string `json:"login"`
	} `json:"user"`
}

type gitHubCheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
	HeadSHA    string `json:"head_sha"`
}

// trustedGitHubAuthor reports whether GitHub says the author can push to or belongs to the repository.
// Issue, comment, and review text from anyone else is never placed into an agent prompt.
func trustedGitHubAuthor(association string) bool {
	return association == "OWNER" || association == "MEMBER" || association == "COLLABORATOR"
}

func (client gitHubClient) get(ctx context.Context, path string, query url.Values, target any) error {
	body, err := client.requestBytes(ctx, http.MethodGet, path, "application/vnd.github+json", query, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, target)
}

func (client gitHubClient) getEscapedPath(ctx context.Context, path string, query url.Values, target any) error {
	body, err := client.requestBytesWithEscapedPath(ctx, http.MethodGet, path, "application/vnd.github+json", query, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, target)
}

func (client gitHubClient) issueComments(
	ctx context.Context, owner, repository string, number, total int,
) ([]gitHubIssueComment, bool, error) {
	const perPage = 100
	// ponytail: read at most two adjacent comment pages to retain the newest 100; the
	// issue's comment count selects the final page, with one forward probe if that page is full.
	path := "/repos/" + owner + "/" + repository + "/issues/" + strconv.Itoa(number) + "/comments"
	page := max(1, (max(0, total)-1)/perPage+1)
	readPage := func(number int) ([]gitHubIssueComment, error) {
		var result []gitHubIssueComment
		query := url.Values{"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(number)}}
		if err := client.get(ctx, path, query, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	comments, err := readPage(page)
	if err != nil {
		return nil, false, err
	}
	if len(comments) == perPage {
		next, err := readPage(page + 1)
		if err != nil {
			return nil, false, err
		}
		if len(next) > 0 {
			comments, page = next, page+1
		}
	}
	if page > 1 && len(comments) < perPage {
		previous, err := readPage(page - 1)
		if err != nil {
			return nil, false, err
		}
		needed := perPage - len(comments)
		if len(previous) > needed {
			previous = previous[len(previous)-needed:]
		}
		comments = append(previous, comments...)
	}
	return comments, page > 1 || total > len(comments), nil
}

func (client gitHubClient) pullRequestReviews(ctx context.Context, owner, repository string, number int) ([]gitHubReview, error) {
	reviews := make([]gitHubReview, 0)
	path := "/repos/" + owner + "/" + repository + "/pulls/" + strconv.Itoa(number) + "/reviews"
	for page := 1; page <= maxGitHubPages; page++ {
		var current []gitHubReview
		query := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		if err := client.get(ctx, path, query, &current); err != nil {
			return nil, err
		}
		reviews = append(reviews, current...)
		if len(current) < 100 {
			return reviews, nil
		}
	}
	return nil, errors.New("GitHub pull request reviews exceeded the bounded pagination limit")
}

func (client gitHubClient) commitCheckRuns(ctx context.Context, owner, repository, commit string) ([]gitHubCheckRun, error) {
	var checks []gitHubCheckRun
	path := "/repos/" + owner + "/" + repository + "/commits/" + commit + "/check-runs"
	for page := 1; page <= maxGitHubPages; page++ {
		var result struct {
			CheckRuns json.RawMessage `json:"check_runs"`
		}
		query := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		if err := client.get(ctx, path, query, &result); err != nil {
			return nil, err
		}
		if len(result.CheckRuns) == 0 {
			return nil, errors.New("GitHub check runs response omitted check_runs")
		}
		var current []gitHubCheckRun
		if err := json.Unmarshal(result.CheckRuns, &current); err != nil {
			return nil, fmt.Errorf("decode GitHub check runs: %w", err)
		}
		if current == nil {
			return nil, errors.New("GitHub check runs response has null check_runs")
		}
		checks = append(checks, current...)
		if len(current) < 100 {
			return checks, nil
		}
	}
	return nil, errors.New("GitHub pull request checks exceeded the bounded pagination limit")
}

func (client gitHubClient) createIssue(ctx context.Context, owner, repository, title, body string) (gitHubIssue, error) {
	var issue gitHubIssue
	if !client.authConfigured() {
		return issue, fmt.Errorf("GitHub authentication is not configured")
	}
	payload, err := json.Marshal(struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}{Title: title, Body: body})
	if err != nil {
		return issue, err
	}
	response, err := client.requestBytes(ctx, http.MethodPost, "/repos/"+owner+"/"+repository+"/issues",
		"application/vnd.github+json", nil, payload)
	if err != nil {
		return issue, err
	}
	err = json.Unmarshal(response, &issue)
	return issue, err
}

func (registry *workerRegistry) createGitHubIssue(w http.ResponseWriter, r *http.Request) {
	if !localOrAuthorizedClient(r) {
		http.Error(w, "GitHub issue creation is available only from a local client", http.StatusForbidden)
		return
	}
	owner, repository, ok := registry.projectRepository(w, r)
	if !ok {
		return
	}
	var input struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Title, input.Body = strings.TrimSpace(input.Title), strings.TrimSpace(input.Body)
	if input.Title == "" || len(input.Title) > 256 || len(input.Body) > 20_000 {
		http.Error(w, "issue title must be 1 to 256 bytes and the body at most 20000 bytes", http.StatusBadRequest)
		return
	}
	if !registry.github.authConfigured() {
		http.Error(w, "GitHub authentication is not configured on the control plane", http.StatusServiceUnavailable)
		return
	}
	issue, err := registry.github.createIssue(r.Context(), owner, repository, input.Title, input.Body)
	if err != nil || issue.Number < 1 {
		http.Error(w, "GitHub could not create this issue; verify token permissions and provider access", http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusCreated, issue)
}
