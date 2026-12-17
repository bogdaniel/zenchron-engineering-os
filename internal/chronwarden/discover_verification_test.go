package chronwarden

import (
	"strings"
	"testing"
)

const discoverFixtureDir = "review-discover-verification"

// discoverCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type discoverCheck struct {
	name    string
	request DiscoverRequest
}

func sharedDiscoveries() []discoverCheck {
	const guard, inventory = "required", "7"
	return []discoverCheck{
		{"renamed-test-is-reported", DiscoverRequest{Request: "renamed-test-is-reported", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"pkg/b_test.go", "pkg/x_test.go"},
			Changes: []VerificationChange{{"rename", "pkg/a_test.go", "pkg/b_test.go"}}}},
		{"go-concurrency-requires-fault-injection", DiscoverRequest{Request: "go-concurrency", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"pkg/worker.go", "pkg/worker_test.go"},
			Changes: []VerificationChange{{"modify", "pkg/worker.go", ""}}, GoLines: []GoChangeLine{{1, "go worker(ch)"}}}},
		{"deleted-test-is-reported", DiscoverRequest{Request: "deleted-test-is-reported", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"pkg/y_test.go"},
			Changes: []VerificationChange{{"delete", "pkg/old_test.go", ""}}}},
		{"no-changes-is-full-suite", DiscoverRequest{Request: "no-changes", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"pkg/x.go"}}},
		{"mapped-rule-covers-source", DiscoverRequest{Request: "mapped-rule-covers-source", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"web/App.tsx"},
			Rules:   []PathRule{{"web/", "dashboard-e2e"}},
			Changes: []VerificationChange{{"modify", "web/App.tsx", ""}}}},
		{"test-file-selects-itself", DiscoverRequest{Request: "test-file-selects-itself", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"pkg/x_test.go", "pkg/y_test.go"},
			Changes: []VerificationChange{{"modify", "pkg/x_test.go", ""}}}},
		{"unmapped-path-is-never-covered", DiscoverRequest{Request: "unmapped-path", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"pkg/lonely.go", "other/w_test.go"},
			Changes: []VerificationChange{{"modify", "pkg/lonely.go", ""}}}},
		{"over-bound-listing-is-unknown", DiscoverRequest{Request: "listing-over-bound", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "over-bound", Changes: []VerificationChange{{"modify", "pkg/x.go", ""}}}},
		{"path-outside-listing-is-unknown", DiscoverRequest{Request: "path-outside-listing", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete", Files: []string{"pkg/x_test.go"},
			Changes: []VerificationChange{{"modify", "pkg/new.go", ""}}}},
		{"rust-crate-tests-with-inline-note", DiscoverRequest{Request: "rust-crate-tests", MutationGuard: guard,
			InventoryVersion: inventory, ListingStatus: "complete",
			Files:   []string{"crates/app/src/lib.rs", "crates/app/tests/api.rs", "crates/other/tests/x.rs"},
			Changes: []VerificationChange{{"modify", "crates/app/src/lib.rs", ""}}}},
	}
}

func TestDiscoveryEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedDiscoveries() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, discoverFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenDiscoveryResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, discoverFixtureDir, func(response []byte, id string) error {
		_, err := ParseDiscovery(response, id)
		return err
	})
}

func TestDiscoveryAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedDiscoveries() {
		result, err := ParseDiscovery(goldenFixture(t, discoverFixtureDir, shared.name, ".response"), shared.request.Request)
		if err == nil {
			err = shared.request.admits(result)
		}
		if err != nil {
			t.Errorf("%s: %v", shared.name, err)
		}
	}
}

// discoveryTrace frames an accepted answer for request d-1 around body; the cases break one line of a valid body.
func discoveryTrace(body ...string) []byte {
	lines := append([]string{"chronwarden/1", "request d-1", "status accepted", "index-version 1", "inventory-version 7"}, body...)
	return []byte(strings.Join(append(lines, "end"), "\n") + "\n")
}

func TestDiscoveryRefusesHostileResponses(t *testing.T) {
	valid := []string{"scope selective", "change modify pkg/x.go covered", "strategy pkg/x.go mutation unknown-risk",
		"select pkg/x.go pkg/x_test.go convention", "selected-count 1"}
	if _, err := ParseDiscovery(discoveryTrace(valid...), "d-1"); err != nil {
		t.Fatalf("the valid base answer is refused: %v", err)
	}
	with := func(index int, line string) []string {
		body := append([]string{}, valid...)
		body[index] = line
		return body
	}
	for name, response := range map[string][]byte{
		"truncated before end":             []byte("chronwarden/1\nrequest d-1\nstatus accepted\nindex-version 1\n"),
		"extra line after end":             append(discoveryTrace(valid...), []byte("extra\n")...),
		"wrong request id":                 []byte(strings.Replace(string(discoveryTrace(valid...)), "request d-1", "request other", 1)),
		"non-canonical inventory":          []byte(strings.Replace(string(discoveryTrace(valid...)), "inventory-version 7", "inventory-version 07", 1)),
		"unknown change status":            discoveryTrace(with(1, "change modify pkg/x.go pending")...),
		"unknown strategy name":            discoveryTrace(with(2, "strategy pkg/x.go pass unknown-risk")...),
		"strategy for another path":        discoveryTrace(with(2, "strategy pkg/y.go mutation unknown-risk")...),
		"note for another path":            discoveryTrace("scope selective", "change modify pkg/x.go covered", "note pkg/y.go rust-inline-tests-unseen", valid[2], valid[3], valid[4]),
		"selected-count mismatch":          discoveryTrace(with(4, "selected-count 2")...),
		"unmapped line not in status":      discoveryTrace(append(valid[:4], "unmapped pkg/x.go", valid[4])...),
		"full reason with selective scope": discoveryTrace(append([]string{"scope selective", "full-reason unknown"}, valid[1:]...)...),
		"full scope without a reason":      discoveryTrace(append([]string{"scope full"}, valid[1:]...)...),
		"missing selected count":           discoveryTrace(valid[:4]...),
		"undocumented error code":          []byte("chronwarden/1\nrequest d-1\nstatus error\ncode made-up\nend\n"),
		"rejected status":                  []byte("chronwarden/1\nrequest d-1\nstatus rejected\ncode invalid-field\nend\n"),
	} {
		if result, err := ParseDiscovery(response, "d-1"); err == nil {
			t.Errorf("%s: accepted %+v", name, result)
		}
	}
}

func TestDiscoveryAdmitsOnlyTheRequestedChanges(t *testing.T) {
	shared := sharedDiscoveries()[4] // mapped rule: web/App.tsx
	result, err := ParseDiscovery(goldenFixture(t, discoverFixtureDir, shared.name, ".response"), shared.request.Request)
	if err != nil {
		t.Fatal(err)
	}
	wrongInventory := shared.request
	wrongInventory.InventoryVersion = "8"
	if err := wrongInventory.admits(result); err == nil {
		t.Error("answer for another inventory admitted")
	}
	extra := shared.request
	extra.Changes = append(extra.Changes, VerificationChange{Kind: "modify", Path: "web/Other.tsx"})
	if err := extra.admits(result); err == nil {
		t.Error("answer missing a requested change admitted")
	}
	truncated := shared.request
	truncated.ListingStatus = "truncated"
	if err := truncated.admits(result); err == nil {
		t.Error("covered change admitted against a truncated listing")
	}
}
