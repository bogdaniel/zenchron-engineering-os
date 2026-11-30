package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Repository creation (#540, step 2): the owner authorizes on GitHub, the callback exchanges the code for a user
// access token, checks the token belongs to the request's owner, creates the repository once, and discards the token.
// Nothing here stores the token, adopts an existing repository, clones, or registers a product.
const (
	repositoryRequestCreating = "creating"
	repositoryRequestCreated  = "created"
	repositoryRequestFailed   = "failed"
	repositoryCreateCallback  = "/api/v1/repository-requests/callback"
	// repositoryStatePrefix marks a repository authorization's state so the app's single registered callback,
	// /auth/github/callback, can hand it to repositoryCreateCallback. GitHub needs no second callback URL.
	repositoryStatePrefix  = "repo." // "." never occurs in a base64url sign-in state
	repositoryAuthorizeTTL = 10 * time.Minute
)

type pendingRepositoryAuthorization struct {
	requestID string
	user      string
	expires   time.Time
}

// authorize starts the owner's GitHub authorization for one request and returns the URL to open.
func (store *repositoryRequestStore) authorize(w http.ResponseWriter, r *http.Request) {
	if store.oauth == nil {
		http.Error(w, "repository creation needs GitHub sign-in to be configured", http.StatusServiceUnavailable)
		return
	}
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	token, err := randomToken(32)
	state := repositoryStatePrefix + token
	if err != nil {
		http.Error(w, "could not start authorization", http.StatusInternalServerError)
		return
	}
	store.mu.Lock()
	item, exists := store.items[id]
	if !exists || access.user == "" || !strings.EqualFold(item.CreatedBy, access.user) {
		store.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if item.State != repositoryRequestAwaitingAuthorization {
		store.mu.Unlock()
		http.Error(w, "this request is no longer awaiting authorization", http.StatusConflict)
		return
	}
	now := time.Now()
	// ponytail: in-memory states; a restart only means the owner clicks Authorize again.
	for key, pending := range store.pending {
		// Only one currently usable authorization link per request; repeated clicks cannot
		// accumulate unbounded pending states or race to claim the same creation.
		if !now.Before(pending.expires) || pending.requestID == id {
			delete(store.pending, key)
		}
	}
	store.pending[state] = pendingRepositoryAuthorization{requestID: id, user: access.user, expires: now.Add(repositoryAuthorizeTTL)}
	store.mu.Unlock()
	query := url.Values{"client_id": {store.oauth.clientID}, "state": {state},
		"redirect_uri": {store.oauth.publicURL.String() + githubOAuthCallback}}
	writeJSON(w, http.StatusOK, map[string]string{"url": store.oauth.githubURL + "/login/oauth/authorize?" + query.Encode()})
}

// callback completes one authorization. The state is single-use and bound to the signed-in user.
func (store *repositoryRequestStore) callback(w http.ResponseWriter, r *http.Request) {
	if store.oauth == nil {
		http.Error(w, "repository creation needs GitHub sign-in to be configured", http.StatusServiceUnavailable)
		return
	}
	access := accessFor(r)
	state := r.URL.Query().Get("state")
	store.mu.Lock()
	pending, found := store.pending[state]
	delete(store.pending, state)
	item, exists := store.items[pending.requestID]
	if !found || time.Now().After(pending.expires) || !strings.EqualFold(pending.user, access.user) || !exists ||
		item.State != repositoryRequestAwaitingAuthorization {
		store.mu.Unlock()
		http.Error(w, "invalid or expired repository authorization; start it again from the dashboard", http.StatusBadRequest)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" || len(code) > 512 {
		if err := store.finishLocked(item, repositoryRequestFailed, "", "GitHub authorization was declined or returned no code"); err != nil {
			store.mu.Unlock()
			http.Error(w, "could not persist the declined authorization", http.StatusInternalServerError)
			return
		}
		store.mu.Unlock()
		http.Redirect(w, r, "/#workspace", http.StatusSeeOther)
		return
	}
	// Check live worker state and user dispatch grants again at the actual authorization boundary.
	// The worker and policy may have changed since the request was first recorded.
	worker, online := store.onlineWorker(item.WorkerID)
	if !online || worker.ID != item.WorkerID || !access.mayDispatchTo(item.WorkerID) ||
		!strings.EqualFold(item.Owner, access.user) {
		store.mu.Unlock()
		http.Error(w, "worker, account, or dispatch authority changed; restore access and authorize again", http.StatusConflict)
		return
	}
	// Claim the request before calling GitHub so a second callback cannot create twice. A crash leaves it
	// "creating", which honestly means the outcome is unknown until checked on GitHub.
	if err := store.finishLocked(item, repositoryRequestCreating, "", ""); err != nil {
		store.mu.Unlock()
		http.Error(w, "could not persist the repository request", http.StatusInternalServerError)
		return
	}
	store.mu.Unlock()
	repositoryURL, gitHubID, problem := store.createOnGitHub(r, item, code)
	next := repositoryRequestCreated
	if problem != "" {
		next = repositoryRequestFailed
	}
	store.mu.Lock()
	current := store.items[item.ID]
	current.GitHubID = gitHubID
	err := store.finishLocked(current, next, repositoryURL, problem)
	store.mu.Unlock()
	if err != nil {
		http.Error(w, "the repository outcome could not be saved; check GitHub before retrying", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/#workspace", http.StatusSeeOther)
}

func (store *repositoryRequestStore) finishLocked(item repositoryRequest, state, repositoryURL, problem string) error {
	previous := item
	item.State, item.RepositoryURL, item.Error = state, repositoryURL, problem
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = previous
		log.Printf("could not persist repository request: %v", err)
		return err
	}
	return nil
}

// createOnGitHub returns the new repository's URL and immutable GitHub ID, or a message saying why nothing was created.
func (store *repositoryRequestStore) createOnGitHub(r *http.Request, item repositoryRequest, code string) (string, int64, string) {
	token, err := exchangeGitHubCode(r.Context(), store.oauth, code, store.oauth.publicURL.String()+githubOAuthCallback)
	if err != nil {
		log.Printf("repository authorization exchange failed: %v", err)
		return "", 0, "GitHub authorization could not be completed"
	}
	user, err := lookupGitHubUser(r.Context(), store.oauth, token)
	if err != nil {
		return "", 0, "GitHub did not confirm which account authorized"
	}
	if !strings.EqualFold(user.Login, item.Owner) {
		return "", 0, fmt.Sprintf("GitHub authorized %s, not %s; nothing was created", user.Login, item.Owner)
	}
	body, _ := json.Marshal(map[string]any{"name": item.Name, "private": item.Private, "auto_init": true})
	request, err := gitHubUserRequest(r.Context(), store.oauth, http.MethodPost, "/user/repos", token, bytes.NewReader(body))
	if err != nil {
		return "", 0, "could not build the GitHub request"
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := store.oauth.httpClient().Do(request)
	if err != nil {
		// The request may have reached GitHub; say so instead of claiming nothing happened.
		return "", 0, "GitHub did not answer; check whether the repository exists before retrying"
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusCreated:
	case http.StatusUnprocessableEntity:
		return "", 0, "a repository with this name already exists or the name was refused; it was not adopted"
	case http.StatusForbidden, http.StatusNotFound, http.StatusUnauthorized:
		return "", 0, "GitHub refused: the app lacks the Repository creation permission or was not authorized"
	default:
		return "", 0, fmt.Sprintf("GitHub returned HTTP %d; nothing was recorded as created", response.StatusCode)
	}
	var created struct {
		ID       int64  `json:"id"`
		Name     string `json:"name"`
		FullName string `json:"full_name"`
		HTMLURL  string `json:"html_url"`
		Private  *bool  `json:"private"`
		Owner    struct {
			Login string `json:"login"`
		} `json:"owner"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&created); err != nil {
		return "", 0, "GitHub created the repository but its response could not be verified; inspect GitHub"
	}
	// A 201 alone is not sufficient authority for later cloning or product registration.
	// Bind the stored URL to GitHub's exact repository identity and requested visibility.
	u, err := url.Parse(created.HTMLURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!strings.EqualFold(u.Path, "/"+item.Owner+"/"+item.Name) ||
		created.ID <= 0 || !strings.EqualFold(created.Owner.Login, item.Owner) ||
		!strings.EqualFold(created.Name, item.Name) ||
		!strings.EqualFold(created.FullName, item.Owner+"/"+item.Name) ||
		created.Private == nil || *created.Private != item.Private {
		return "", 0, "GitHub may have created a repository, but its owner, name, visibility or URL did not match; inspect GitHub"
	}
	return created.HTMLURL, created.ID, ""
}
