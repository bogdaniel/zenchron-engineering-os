package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestProductUpdateRejectsStaleExpectedRevision(t *testing.T) {
	store, err := openProductStore(filepath.Join(t.TempDir(), "products.json"))
	if err != nil {
		t.Fatal(err)
	}
	repoID := strings.Repeat("a", 32)
	store.repositoryOf = func(id string) (string, bool) {
		return "github.com/acme/shop", id == repoID
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/products", store.create)
	mux.HandleFunc("PUT /api/v1/products/{id}", store.update)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := jsonRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		mux.ServeHTTP(rec, req)
		return rec
	}

	createResp := call(http.MethodPost, "/api/v1/products",
		`{"name":"Shop","description":"Before","repository_ids":[],"monthly_budget_cents":50000}`)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", createResp.Code, createResp.Body.String())
	}
	var created product
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.ConfigurationRevision != 1 || created.MonthlyBudgetCents != 50000 || len(created.RepositoryIDs) != 0 {
		t.Fatalf("created = %#v", created)
	}

	// B updates budget to $100 and links one repository from revision 1 -> revision 2.
	respB := call(http.MethodPut, "/api/v1/products/"+created.ID,
		`{"name":"Shop","description":"Before","repository_ids":["`+repoID+`"],"monthly_budget_cents":10000,"expected_revision":1}`)
	if respB.Code != http.StatusOK {
		t.Fatalf("update B = %d %s", respB.Code, respB.Body.String())
	}
	var updatedB product
	if err := json.NewDecoder(respB.Body).Decode(&updatedB); err != nil {
		t.Fatal(err)
	}
	if updatedB.ConfigurationRevision != 2 || updatedB.MonthlyBudgetCents != 10000 || !slices.Equal(updatedB.RepositoryIDs, []string{repoID}) {
		t.Fatalf("updatedB = %#v", updatedB)
	}

	// Stale A edits description only from revision 1 (with old $500 budget and empty repos) -> 409 Conflict.
	respA := call(http.MethodPut, "/api/v1/products/"+created.ID,
		`{"name":"Shop","description":"Edited by A","repository_ids":[],"monthly_budget_cents":50000,"expected_revision":1}`)
	if respA.Code != http.StatusConflict {
		t.Fatalf("stale update A = %d (%s), want 409 Conflict", respA.Code, respA.Body.String())
	}
	stored, ok := store.get(created.ID)
	if !ok || stored.ConfigurationRevision != 2 || stored.MonthlyBudgetCents != 10000 ||
		!slices.Equal(stored.RepositoryIDs, []string{repoID}) || stored.Description != "Before" {
		t.Fatalf("stale update mutated product: %#v", stored)
	}

	// After reloading revision 2, reapplying A's description keeps B's budget and repository link -> revision 3.
	reappliedResp := call(http.MethodPut, "/api/v1/products/"+created.ID,
		`{"name":"Shop","description":"Edited by A","repository_ids":["`+repoID+`"],"monthly_budget_cents":10000,"expected_revision":2}`)
	if reappliedResp.Code != http.StatusOK {
		t.Fatalf("reapplied update = %d %s", reappliedResp.Code, reappliedResp.Body.String())
	}
	var reapplied product
	if err := json.NewDecoder(reappliedResp.Body).Decode(&reapplied); err != nil {
		t.Fatal(err)
	}
	if reapplied.ConfigurationRevision != 3 || reapplied.Description != "Edited by A" ||
		reapplied.MonthlyBudgetCents != 10000 || !slices.Equal(reapplied.RepositoryIDs, []string{repoID}) {
		t.Fatalf("reapplied = %#v", reapplied)
	}

	// Concurrent updates from revision 3: exactly one wins (200) and one conflicts (409).
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			body := `{"name":"Shop","description":"Race","repository_ids":["` + repoID + `"],"monthly_budget_cents":10000,"expected_revision":3}`
			codes[idx] = call(http.MethodPut, "/api/v1/products/"+created.ID, body).Code
		}(i)
	}
	wg.Wait()
	if !((codes[0] == http.StatusOK && codes[1] == http.StatusConflict) || (codes[0] == http.StatusConflict && codes[1] == http.StatusOK)) {
		t.Fatalf("concurrent updates from rev 3 returned %v, want one 200 and one 409", codes)
	}
}
