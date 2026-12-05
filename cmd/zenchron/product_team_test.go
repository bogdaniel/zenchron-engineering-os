package main

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
)

// Product team references come only from the access policy, disclose no hidden repositories, follow revocation at once
// and never stand in for action authority.
func TestProductTeamReferencesFollowTheAccessPolicy(t *testing.T) {
	harness := newAccessHarness(t)
	if harness.heartbeat(aliceWorkerID, aliceToken, projectJSON(projectA, repositoryA)) != http.StatusOK {
		t.Fatal("heartbeat failed")
	}
	response := harness.user("alice", http.MethodPost, "/api/v1/products", `{"name":"Shop","description":"","repository_ids":["`+projectA+`"]}`)
	var created product
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create product: HTTP %d %v", response.Code, err)
	}
	path := "/api/v1/products/" + created.ID + "/team"
	read := func(login string) (int, productTeam) {
		recorder := harness.user(login, http.MethodGet, path, "")
		var team productTeam
		_ = json.NewDecoder(recorder.Body).Decode(&team)
		return recorder.Code, team
	}
	code, team := read("alice")
	if code != http.StatusOK || !team.Available || len(team.Members) != 1 || team.Members[0].Login != "alice" ||
		len(team.Members[0].Repositories) != 1 || team.Members[0].Repositories[0] != repositoryA || team.Note == "" {
		t.Fatalf("alice's view = %d %#v", code, team)
	}
	// Bob holds no grant on the product's repository: the product, its team and its grants stay hidden from him.
	if code, _ := read("bob"); code != http.StatusNotFound {
		t.Fatalf("bob's view = %d, want 404", code)
	}
	// Revoking alice's grant removes her reference immediately, and with it her view of the product.
	if err := os.WriteFile(harness.path, []byte(`{"workers":[`+enrolledWorkers()+`],"users":{"bob":["`+repositoryC+`"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := read("alice"); code != http.StatusNotFound {
		t.Fatalf("revoked alice's view = %d, want 404", code)
	}
}
