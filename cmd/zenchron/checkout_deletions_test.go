package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

type deletionFixture struct {
	t         *testing.T
	store     *checkoutDeletionStore
	products  *productStore
	activeRun bool
	mux       *http.ServeMux
}

const deletionProductID, deletionProjectID = "1111111111111111111111111111111a", "2222222222222222222222222222222b"

func newDeletionFixture(t *testing.T, archived bool) *deletionFixture {
	dir := t.TempDir()
	products, err := openProductStore(filepath.Join(dir, "products.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	item := product{ID: deletionProductID, Name: "Shop", RepositoryIDs: []string{deletionProjectID}, CreatedAt: now, UpdatedAt: now}
	if archived {
		item.ArchivedAt = &now
	}
	products.items[item.ID] = item
	store, err := openCheckoutDeletionStore(filepath.Join(dir, "checkout-deletions.json"))
	if err != nil {
		t.Fatal(err)
	}
	f := &deletionFixture{t: t, store: store, products: products, mux: http.NewServeMux()}
	store.products = products
	store.onlineProject = func(id string) (projectRecord, bool) {
		return projectRecord{ID: id, Name: "shop", WorkerID: testWorkerID, WorkerName: "Mac"}, id == deletionProjectID
	}
	store.activeRun = func(string) bool { return f.activeRun }
	f.mux.HandleFunc("POST /deletions", store.create)
	f.mux.HandleFunc("POST /deletions/{id}/retry", store.retry)
	return f
}

func (f *deletionFixture) post(path, body string) *httptest.ResponseRecorder {
	request := jsonRequest(http.MethodPost, path, strings.NewReader(body))
	request = withRequestAccess(request, requestAccess{user: "alice"})
	response := httptest.NewRecorder()
	f.mux.ServeHTTP(response, request)
	return response
}

func (f *deletionFixture) request(confirm string) *httptest.ResponseRecorder {
	return f.post("/deletions", `{"product_id":"`+deletionProductID+`","project_id":"`+deletionProjectID+`","confirm_name":"`+confirm+`"}`)
}

func TestCheckoutDeletionIsRefusedUnlessSafeAndConfirmed(t *testing.T) {
	if r := newDeletionFixture(t, false).request("shop"); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "remove the product") {
		t.Fatalf("active product = HTTP %d %s", r.Code, r.Body.String())
	}
	f := newDeletionFixture(t, true)
	if r := f.request("Shop"); r.Code != http.StatusBadRequest {
		t.Fatalf("wrong confirmation = HTTP %d", r.Code)
	}
	f.activeRun = true
	if r := f.request("shop"); r.Code != http.StatusConflict {
		t.Fatalf("active run = HTTP %d", r.Code)
	}
	f.activeRun = false
	now := time.Now().UTC()
	f.products.items["3333333333333333333333333333333c"] = product{ID: "3333333333333333333333333333333c", Name: "Other",
		RepositoryIDs: []string{deletionProjectID}, CreatedAt: now, UpdatedAt: now}
	if r := f.request("shop"); r.Code != http.StatusConflict {
		t.Fatalf("checkout linked to an active product = HTTP %d", r.Code)
	}
	if len(f.store.items) != 0 {
		t.Fatalf("refused requests were saved: %#v", f.store.items)
	}
}

func TestCheckoutDeletionIsSentOncePerAttemptAndAcceptsOnlyItsResult(t *testing.T) {
	f := newDeletionFixture(t, true)
	created := f.request("shop")
	var deletion checkoutDeletion
	if err := json.NewDecoder(created.Body).Decode(&deletion); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create = HTTP %d %v", created.Code, err)
	}
	if r := f.request("shop"); r.Code != http.StatusConflict {
		t.Fatalf("second deletion in progress = HTTP %d", r.Code)
	}
	commands, err := f.store.deletions(testWorkerID, nil)
	if err != nil || len(commands) != 1 || commands[0].ProjectID != deletionProjectID {
		t.Fatalf("commands = %#v %v", commands, err)
	}
	if again, _ := f.store.deletions(testWorkerID, nil); len(again) != 0 {
		t.Fatalf("command resent: %#v", again)
	}
	first := commands[0]
	f.store.deletions(testWorkerID, []workerapi.DeletionResult{{DeletionID: deletion.ID, AttemptID: first.AttemptID,
		Error: "the checkout has commits that are not on any remote; nothing was deleted"}})
	if got := f.store.items[deletion.ID]; got.State != checkoutDeletionRefused || !strings.Contains(got.Error, "not on any remote") {
		t.Fatalf("after refusal = %#v", got)
	}
	if r := f.post("/deletions/"+deletion.ID+"/retry", ""); r.Code != http.StatusOK {
		t.Fatalf("retry = HTTP %d", r.Code)
	}
	retried, _ := f.store.deletions(testWorkerID, nil)
	if len(retried) != 1 || retried[0].AttemptID == first.AttemptID {
		t.Fatalf("retry commands = %#v", retried)
	}
	// A late result of the first attempt does not settle the retry.
	f.store.deletions(testWorkerID, []workerapi.DeletionResult{{DeletionID: deletion.ID, AttemptID: first.AttemptID}})
	if got := f.store.items[deletion.ID]; got.State != checkoutDeletionSent {
		t.Fatalf("stale result applied: %#v", got)
	}
	f.store.deletions(testWorkerID, []workerapi.DeletionResult{{DeletionID: deletion.ID, AttemptID: retried[0].AttemptID}})
	if got := f.store.items[deletion.ID]; got.State != checkoutDeletionDeleted {
		t.Fatalf("after deletion = %#v", got)
	}
	if product, _ := f.products.get(deletionProductID); product.ArchivedAt == nil || len(product.RepositoryIDs) != 1 {
		t.Fatalf("product changed by checkout deletion: %#v", product)
	}
}

func TestCheckoutDeletionIsNotSentWhenItsStateCannotBeSaved(t *testing.T) {
	f := newDeletionFixture(t, true)
	if r := f.request("shop"); r.Code != http.StatusCreated {
		t.Fatalf("create = HTTP %d", r.Code)
	}
	path := f.store.path
	f.store.path = filepath.Join(t.TempDir(), "missing", "checkout-deletions.json")
	if commands, err := f.store.deletions(testWorkerID, nil); err == nil || len(commands) != 0 {
		t.Fatalf("sent without saving: %#v %v", commands, err)
	}
	f.store.path = path
	if commands, err := f.store.deletions(testWorkerID, nil); err != nil || len(commands) != 1 {
		t.Fatalf("after the store recovers: %#v %v", commands, err)
	}
}
