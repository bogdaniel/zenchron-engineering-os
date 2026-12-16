package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// refusedRoute serves one oracle route as the given access, the way the auth chain would.
func refusedRoute(handler func(http.ResponseWriter, *http.Request), pattern, path string, access requestAccess,
	body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc(pattern, handler)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, withRequestAccess(jsonRequest(http.MethodPost, path, strings.NewReader(body)), access))
	return response
}

func TestRefusedOracleRoutesWriteDenialRecords(t *testing.T) {
	store := newOracleStore()
	enforced := requestAccess{enforced: true, user: "alice"}
	if got := refusedRoute(store.serveCreateOracle, "POST /api/v1/oracles", "/api/v1/oracles", requestAccess{enforced: true},
		oracleBody(nil)); got.Code != http.StatusForbidden {
		t.Fatalf("an anonymous author: HTTP %d, want 403", got.Code)
	}
	id := strings.Repeat("a", 32)
	if got := refusedRoute(store.serveFinalizeOracle, "POST /api/v1/oracles/{id}/finalize", "/api/v1/oracles/"+id+"/finalize", enforced,
		"{}"); got.Code != http.StatusForbidden {
		t.Fatalf("a non-administrator finalized: HTTP %d, want 403", got.Code)
	}
	draft, err := store.create("carol", decodeDraft(t, oracleBody(nil)))
	if err != nil {
		t.Fatal(err)
	}
	self := requestAccess{enforced: true, admin: true, user: "carol"}
	if got := refusedRoute(store.serveFinalizeOracle, "POST /api/v1/oracles/{id}/finalize", "/api/v1/oracles/"+draft.ID+"/finalize", self,
		"{}"); got.Code != http.StatusForbidden {
		t.Fatalf("an author finalized own oracle: HTTP %d, want 403", got.Code)
	}
	want := []struct{ operation, actor, rule string }{
		{"oracle.create", "", "identified-user"},
		{"oracle.finalize", "alice", "enforced-administrator"},
		{"oracle.finalize", "carol", "independent-finalizer"},
	}
	if len(store.denials) != len(want) {
		t.Fatalf("denial log = %+v, want %d records", store.denials, len(want))
	}
	for index, expected := range want {
		denial := store.denials[index]
		if denial.Sequence != index+1 || denial.At.IsZero() || denial.Operation != expected.operation ||
			denial.Actor != expected.actor || denial.Rule != expected.rule {
			t.Errorf("record %d = %+v, want %+v", index+1, denial, expected)
		}
	}
}

func TestDenialRecordsSurviveRestartAndTamperingStopsStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json.oracles")
	store, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.recordDenial(denialRecord{Operation: "oracle.finalize", Actor: "alice", Subject: "abc",
		Rule: "enforced-administrator"}); err != nil {
		t.Fatal(err)
	}
	reopened, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.denials) != 1 || reopened.denials[0].Actor != "alice" || reopened.denials[0].Sequence != 1 ||
		reopened.denials[0].At.IsZero() {
		t.Fatalf("restart lost the denial: %+v", reopened.denials)
	}
	if err := reopened.recordDenial(denialRecord{Operation: "oracle.create", Rule: "identified-user"}); err != nil {
		t.Fatal(err)
	}
	again, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.denials) != 2 || again.denials[1].Sequence != 2 {
		t.Fatalf("second denial did not continue the sequence: %+v", again.denials)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(string) string{
		"renumbered": func(s string) string { return strings.Replace(s, `"sequence":2`, `"sequence":5`, 1) },
		"no rule":    func(s string) string { return strings.Replace(s, `"rule":"identified-user"`, `"rule":""`, 1) },
	} {
		tampered := edit(string(original))
		if tampered == string(original) {
			t.Fatalf("%s: the edit changed nothing", name)
		}
		if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openOracleStore(path); err == nil {
			t.Errorf("%s: startup accepted an altered denial log", name)
		}
	}
}
