package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRemovingAProductArchivesItWithoutLosingHistory(t *testing.T) {
	harness := newGraphHarness(t)
	productID := strings.Repeat("d", 32)
	products := harness.store.graphs.objectives.products
	products.mu.Lock()
	products.items[productID] = product{ID: productID, Name: "Shop", Description: "Storefront", RepositoryIDs: []string{},
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	products.mu.Unlock()
	response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"Orders","product_id":"`+productID+`"}`)
	var linked objective
	if err := json.NewDecoder(response.Body).Decode(&linked); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create linked objective: HTTP %d, %v", response.Code, err)
	}
	harness.objectiveID = linked.ID
	graph := harness.start(harness.twoProducerPlan())

	archivePath := "/api/v1/products/" + productID + "/archive"
	if response := harness.call(http.MethodPost, archivePath, ""); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "still running") {
		t.Fatalf("archiving with a running graph = HTTP %d %q", response.Code, response.Body.String())
	}
	if response := harness.call(http.MethodPost, "/api/v1/work-graphs/"+graph.ID+"/cancel", ""); response.Code != http.StatusOK {
		t.Fatalf("cancel graph = HTTP %d %s", response.Code, response.Body.String())
	}
	if response := harness.call(http.MethodPost, archivePath, ""); response.Code != http.StatusNoContent {
		t.Fatalf("archive = HTTP %d %s", response.Code, response.Body.String())
	}
	if listed := decodeList[product](t, harness.call(http.MethodGet, "/api/v1/products", "")); len(listed) != 0 {
		t.Fatalf("archived product is still listed: %#v", listed)
	}
	// The record and its history stay readable, and the objective keeps its link.
	if response := harness.call(http.MethodGet, "/api/v1/products/"+productID+"/environment", ""); response.Code != http.StatusOK {
		t.Fatalf("environment of an archived product = HTTP %d", response.Code)
	}
	if stored, _ := products.get(productID); stored.ArchivedAt == nil || stored.Name != "Shop" {
		t.Fatalf("stored product after archive = %#v", stored)
	}
	// Historical objectives remain editable even if the form repeats their archived product ID.
	if response := harness.call(http.MethodPatch, "/api/v1/objectives/"+linked.ID,
		`{"title":"Orders (historical)","product_id":"`+productID+`"}`); response.Code != http.StatusOK {
		t.Fatalf("editing objective with its retained archived link = HTTP %d %s", response.Code, response.Body.String())
	}
	// No plan or approval can start new work for an archived product.
	if _, _, _, _, allowed := harness.store.graphs.productContext(productID, requestAccess{}, ""); allowed {
		t.Fatal("archived product still supplies context for a new plan")
	}
	if response := harness.call(http.MethodPost, "/api/v1/objectives/"+linked.ID+"/plans/1/approve", ""); response.Code != http.StatusConflict {
		t.Fatalf("approval after archive = HTTP %d %s", response.Code, response.Body.String())
	}
	// Archived products accept no new links or edits, and archiving twice is not found.
	if response := harness.call(http.MethodPost, "/api/v1/objectives", `{"title":"More","product_id":"`+productID+`"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("objective linked to an archived product = HTTP %d", response.Code)
	}
	if response := harness.call(http.MethodPut, "/api/v1/products/"+productID, `{"name":"Shop","repository_ids":[]}`); response.Code != http.StatusNotFound {
		t.Fatalf("editing an archived product = HTTP %d", response.Code)
	}
	if response := harness.call(http.MethodPost, archivePath, ""); response.Code != http.StatusNotFound {
		t.Fatalf("archiving twice = HTTP %d", response.Code)
	}
	// Its name is free for a new product.
	if response := harness.call(http.MethodPost, "/api/v1/products", `{"name":"Shop","repository_ids":[]}`); response.Code != http.StatusCreated {
		t.Fatalf("reusing an archived product's name = HTTP %d %s", response.Code, response.Body.String())
	}
}

func TestRestoringAnArchivedProductReturnsItUnlessItsNameIsTaken(t *testing.T) {
	server, err := newPersistentMux(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		server.ServeHTTP(response, jsonRequest(method, path, strings.NewReader(body)))
		return response
	}
	create := func(name string) product {
		response := call(http.MethodPost, "/api/v1/products", `{"name":"`+name+`","repository_ids":[]}`)
		var item product
		if err := json.NewDecoder(response.Body).Decode(&item); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create %s: HTTP %d %v", name, response.Code, err)
		}
		return item
	}
	shop := create("Shop")
	if response := call(http.MethodPost, "/api/v1/products/"+shop.ID+"/archive", ""); response.Code != http.StatusNoContent {
		t.Fatalf("archive = HTTP %d %s", response.Code, response.Body.String())
	}
	if archived := decodeList[product](t, call(http.MethodGet, "/api/v1/products?archived=true", "")); len(archived) != 1 ||
		archived[0].ID != shop.ID {
		t.Fatalf("archived list = %#v", archived)
	}
	replacement := create("Shop")
	restorePath := "/api/v1/products/" + shop.ID + "/restore"
	if response := call(http.MethodPost, restorePath, ""); response.Code != http.StatusConflict {
		t.Fatalf("restore over a taken name = HTTP %d", response.Code)
	}
	if response := call(http.MethodPut, "/api/v1/products/"+replacement.ID, `{"name":"Shop 2","repository_ids":[]}`); response.Code != http.StatusOK {
		t.Fatalf("rename the replacement = HTTP %d", response.Code)
	}
	if response := call(http.MethodPost, restorePath, ""); response.Code != http.StatusNoContent {
		t.Fatalf("restore = HTTP %d %s", response.Code, response.Body.String())
	}
	if listed := decodeList[product](t, call(http.MethodGet, "/api/v1/products", "")); len(listed) != 2 {
		t.Fatalf("restored product not listed: %#v", listed)
	}
	if archived := decodeList[product](t, call(http.MethodGet, "/api/v1/products?archived=true", "")); len(archived) != 0 {
		t.Fatalf("restored product still archived: %#v", archived)
	}
	if response := call(http.MethodPost, restorePath, ""); response.Code != http.StatusNotFound {
		t.Fatalf("restoring an active product = HTTP %d", response.Code)
	}
}
