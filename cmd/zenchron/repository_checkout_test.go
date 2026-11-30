package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	checkoutProjectID = "cccccccccccccccccccccccccccccccc"
	checkoutHead      = "1111111111111111111111111111111111111111"
	createdGitHubID   = 12345
)

type checkoutFixture struct {
	t         *testing.T
	requests  *repositoryRequestStore
	products  *productStore
	gitHubID  int64
	lookupErr error
	id        string
}

func newCheckoutFixture(t *testing.T) *checkoutFixture {
	dir := t.TempDir()
	products, err := openProductStore(filepath.Join(dir, "products.json"))
	if err != nil {
		t.Fatal(err)
	}
	requests, err := openRepositoryRequestStore(filepath.Join(dir, "repository-requests.json"))
	if err != nil {
		t.Fatal(err)
	}
	f := &checkoutFixture{t: t, requests: requests, products: products, gitHubID: createdGitHubID, id: strings.Repeat("a", 32)}
	requests.registerProduct = products.registerCreatedRepository
	requests.repositoryID = func(context.Context, string, string) (int64, error) { return f.gitHubID, f.lookupErr }
	requests.items[f.id] = repositoryRequest{ID: f.id, Owner: "alice", Name: "shop", Private: true, WorkerID: testWorkerID,
		State: repositoryRequestCreated, GitHubID: createdGitHubID, CreatedBy: "alice", CreatedAt: time.Now().UTC()}
	return f
}

func (f *checkoutFixture) heartbeat(projects []projectRecord, results ...workerapi.CloneResult) []workerapi.CloneCommand {
	commands, _ := f.requests.checkouts(testWorkerID, projects, results)
	return commands
}

// success is the worker's result for the current attempt's successful clone.
func (f *checkoutFixture) success(head string) workerapi.CloneResult {
	return workerapi.CloneResult{RequestID: f.id, AttemptID: f.request().AttemptID, ProjectID: checkoutProjectID, Head: head}
}

func (f *checkoutFixture) request() repositoryRequest {
	f.requests.mu.Lock()
	defer f.requests.mu.Unlock()
	return f.requests.items[f.id]
}

// settled waits for the background identity check to leave the registering state.
func (f *checkoutFixture) settled() repositoryRequest {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.requests.mu.Lock()
		item, inFlight := f.requests.items[f.id], f.requests.registering[f.id]
		f.requests.mu.Unlock()
		if item.State != repositoryRequestRegistering && !inFlight {
			return item
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.t.Fatal("registration did not settle")
	return repositoryRequest{}
}

func (f *checkoutFixture) productCount() int {
	f.products.mu.Lock()
	defer f.products.mu.Unlock()
	return len(f.products.items)
}

var clonedCheckout = []projectRecord{{ID: checkoutProjectID, Name: "shop", GitRemote: "github.com/alice/shop", Head: checkoutHead, WorkerID: testWorkerID}}

func TestCreatedRepositoryIsDispatchedOnceAndNeverAdoptedFromAMatchingOrigin(t *testing.T) {
	f := newCheckoutFixture(t)
	commands := f.heartbeat(nil)
	if len(commands) != 1 || commands[0].RequestID != f.id || commands[0].Owner != "alice" || commands[0].Name != "shop" {
		t.Fatalf("first heartbeat commands = %#v", commands)
	}
	// A pre-existing checkout with the same origin is not a result of this request's clone.
	if commands := f.heartbeat(clonedCheckout); len(commands) != 0 {
		t.Fatalf("command resent: %#v", commands)
	}
	if got := f.request(); got.State != repositoryRequestCloning || got.ProductID != "" || f.productCount() != 0 {
		t.Fatalf("matching origin was adopted: %#v", got)
	}
}

func TestRequestBoundCloneIsRegisteredOnceAfterGitHubConfirmsItsID(t *testing.T) {
	f := newCheckoutFixture(t)
	f.heartbeat(nil)
	// The result can arrive before discovery reports its checkout; it waits instead of failing.
	f.heartbeat(nil, f.success(checkoutHead))
	if got := f.request(); got.State != repositoryRequestCloned || f.productCount() != 0 {
		t.Fatalf("result before its checkout: %#v", got)
	}
	f.heartbeat(clonedCheckout)
	got := f.settled()
	if got.State != repositoryRequestRegistered || got.ProjectID != checkoutProjectID || f.productCount() != 1 {
		t.Fatalf("after clone result: %#v, %d products", got, f.productCount())
	}
	f.products.mu.Lock()
	registered := f.products.items[got.ProductID]
	f.products.mu.Unlock()
	if registered.Name != "shop" || len(registered.RepositoryIDs) != 1 || registered.RepositoryIDs[0] != checkoutProjectID {
		t.Fatalf("registered product = %#v", registered)
	}
	// A crash after the product write but before the request write resumes without a duplicate product.
	f.requests.mu.Lock()
	crashed := f.requests.items[f.id]
	crashed.State = repositoryRequestRegistering
	f.requests.items[f.id] = crashed
	f.requests.mu.Unlock()
	f.heartbeat(nil)
	if got := f.settled(); got.State != repositoryRequestRegistered || got.ProductID != registered.ID || f.productCount() != 1 {
		t.Fatalf("after resumed registration: %#v, %d products", got, f.productCount())
	}
}

func TestCheckoutRegistrationFailsClosed(t *testing.T) {
	for _, test := range []struct {
		name      string
		gitHubID  int64
		lookupErr error
		head      string
		want      string
	}{
		{name: "recreated repository", gitHubID: 999, head: checkoutHead, want: "not the one that was created"},
		{name: "identity unavailable", lookupErr: errors.New("HTTP 404"), head: checkoutHead, want: "could not confirm"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newCheckoutFixture(t)
			f.gitHubID, f.lookupErr = test.gitHubID, test.lookupErr
			f.heartbeat(nil)
			f.heartbeat(clonedCheckout, f.success(test.head))
			got := f.settled()
			if got.State != repositoryRequestRegistrationFailed || !strings.Contains(got.Error, test.want) || f.productCount() != 0 {
				t.Fatalf("request = %#v, %d products", got, f.productCount())
			}
		})
	}
}

func TestCloneFailureWaitsForAnExplicitRetry(t *testing.T) {
	f := newCheckoutFixture(t)
	f.heartbeat(nil)
	f.heartbeat(nil, workerapi.CloneResult{RequestID: f.id, AttemptID: f.request().AttemptID, Error: "git clone failed: denied"})
	if got := f.request(); got.State != repositoryRequestCloneFailed || !strings.Contains(got.Error, "denied") {
		t.Fatalf("after failure: %#v", got)
	}
	if commands := f.heartbeat(nil); len(commands) != 0 {
		t.Fatalf("failed clone retried automatically: %#v", commands)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /retry/{id}", f.requests.retry)
	call := func(login string) int {
		request := httptest.NewRequest(http.MethodPost, "/retry/"+f.id, nil)
		request = withRequestAccess(request, requestAccess{user: login})
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response.Code
	}
	if code := call("bob"); code != http.StatusNotFound {
		t.Fatalf("another user's retry = HTTP %d", code)
	}
	if code := call("alice"); code != http.StatusOK {
		t.Fatalf("retry = HTTP %d", code)
	}
	if commands := f.heartbeat(nil); len(commands) != 1 {
		t.Fatalf("commands after retry = %#v", commands)
	}
	if code := call("alice"); code != http.StatusOK {
		t.Fatalf("retrying an uncertain clone = HTTP %d", code)
	}
}

func TestCloneEvidenceMustMatchTheReportedCheckout(t *testing.T) {
	f := newCheckoutFixture(t)
	f.heartbeat(nil)
	// The checkout's commit differs from the one the clone reported, so nothing is registered; the request keeps
	// its evidence and is checked again on later heartbeats.
	f.heartbeat(clonedCheckout, f.success(strings.Repeat("2", 40)))
	if got := f.request(); got.State != repositoryRequestCloned || f.productCount() != 0 {
		t.Fatalf("mismatched commit: %#v", got)
	}
}

func TestLateResultOfAnEarlierAttemptIsIgnored(t *testing.T) {
	f := newCheckoutFixture(t)
	f.heartbeat(nil)
	first := f.request().AttemptID
	f.requests.mu.Lock()
	retried := f.requests.items[f.id]
	retried.State = repositoryRequestCreated
	f.requests.items[f.id] = retried
	f.requests.mu.Unlock()
	if commands := f.heartbeat(nil); len(commands) != 1 || commands[0].AttemptID == first {
		t.Fatalf("retry commands = %#v", commands)
	}
	f.heartbeat(clonedCheckout, workerapi.CloneResult{RequestID: f.id, AttemptID: first, Error: "git clone failed: late"})
	if got := f.request(); got.State != repositoryRequestCloning {
		t.Fatalf("stale failure applied: %#v", got)
	}
	f.heartbeat(clonedCheckout, f.success(checkoutHead))
	if got := f.settled(); got.State != repositoryRequestRegistered || f.productCount() != 1 {
		t.Fatalf("new attempt after stale failure: %#v", got)
	}
}

func TestCheckoutStepsWaitForTheirStateToBeSaved(t *testing.T) {
	f := newCheckoutFixture(t)
	path := f.requests.path
	f.requests.path = filepath.Join(t.TempDir(), "missing", "repository-requests.json")
	if commands := f.heartbeat(nil); len(commands) != 0 || f.request().State != repositoryRequestCreated {
		t.Fatalf("dispatched without saving: %#v %#v", commands, f.request())
	}
	f.requests.path = path
	f.heartbeat(nil)
	f.requests.path = filepath.Join(t.TempDir(), "missing", "repository-requests.json")
	f.heartbeat(clonedCheckout, f.success(checkoutHead))
	if got := f.request(); got.State != repositoryRequestCloning || f.productCount() != 0 {
		t.Fatalf("registration started without saving: %#v", got)
	}
	// After a restart the saved state is still cloning, so the request is recovered only by an explicit retry.
	f.requests.path = path
	restarted, err := openRepositoryRequestStore(path)
	if err != nil || restarted.items[f.id].State != repositoryRequestCloning {
		t.Fatalf("saved state after failed writes = %#v %v", restarted.items[f.id], err)
	}
}

// A heartbeat must never acknowledge a published clone until its request's state has been
// persisted. Otherwise the worker deletes its recovery receipt after HTTP 200 and a
// control-plane restart loses the only successful clone evidence.
func TestWorkerHeartbeatDoesNotAcknowledgeUnpersistedCloneReceipt(t *testing.T) {
	f := newCheckoutFixture(t)
	if commands := f.heartbeat(nil); len(commands) != 1 {
		t.Fatalf("initial clone dispatch = %#v", commands)
	}
	result := f.success(checkoutHead)
	originalPath := f.requests.path
	f.requests.path = filepath.Join(t.TempDir(), "missing", "repository-requests.json")
	registry := newWorkerRegistry()
	registry.repositoryCheckouts = f.requests.checkouts
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/workers/{id}/heartbeat", registry.heartbeat)
	body, err := json.Marshal(workerapi.Heartbeat{
		Name: "dev-machine",
		Projects: []workerapi.Project{{
			ID: checkoutProjectID, Name: "shop", Branch: "main",
			Remote: "github.com/alice/shop", Head: checkoutHead,
		}},
		CloneResults: []workerapi.CloneResult{result},
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func() int {
		request := jsonRequest(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", strings.NewReader(string(body)))
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response.Code
	}
	if code := call(); code != http.StatusServiceUnavailable {
		t.Fatalf("unpersisted clone result was acknowledged with HTTP %d", code)
	}
	if got := f.request(); got.State != repositoryRequestCloning || got.ProjectID != "" || got.ProductID != "" {
		t.Fatalf("state was advanced without persistence: %#v", got)
	}
	f.requests.path = originalPath
	if code := call(); code != http.StatusOK {
		t.Fatalf("retry with restored persistence = HTTP %d", code)
	}
	if got := f.settled(); got.State != repositoryRequestRegistered || f.productCount() != 1 {
		t.Fatalf("replayed receipt was not registered: %#v, products=%d", got, f.productCount())
	}
}
