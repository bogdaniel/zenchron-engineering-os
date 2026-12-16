package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	oracleSource  = "package guard\n\nimport \"testing\"\n\nfunc TestGuardRejectsEmptyInput(t *testing.T) {}\n\nfunc TestGuardKeepsOrder(t *testing.T) {}\n"
	oracleLineage = "finding-7"
)

// newOracleHarness is the authenticated control plane with Alice (repository A), Bob (repository C) and two
// administrators, Carol and Dave, so the author/finalizer separation is exercised through the real auth chain.
func newOracleHarness(t *testing.T) *accessHarness {
	t.Helper()
	harness := newAccessHarness(t)
	content := fmt.Sprintf(`{"admins":["carol","dave"],"workers":[%s],"users":{"alice":[%q],"bob":[%q]}}`,
		enrolledWorkers(), repositoryA, repositoryC)
	if err := os.WriteFile(harness.path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	harness.config.allowedUsers = []string{"alice", "bob", "carol", "dave"}
	return harness
}

func oracleBody(mutate func(map[string]any)) string {
	body := map[string]any{"repository": repositoryA, "check_id": "protected-guard", "finding_lineage": oracleLineage,
		"runner": "go-test", "path": "internal/guard/guard_oracle_test.go", "intent": "A guard rejects empty input and keeps order.",
		"tests": []string{"TestGuardRejectsEmptyInput", "TestGuardKeepsOrder"}, "content": []byte(oracleSource)}
	if mutate != nil {
		mutate(body)
	}
	encoded, _ := json.Marshal(body)
	return string(encoded)
}

func decodeOracle(t *testing.T, response *httptest.ResponseRecorder, status int) frozenOracle {
	t.Helper()
	if response.Code != status {
		t.Fatalf("HTTP %d, want %d: %s", response.Code, status, response.Body.String())
	}
	var oracle frozenOracle
	if err := json.Unmarshal(response.Body.Bytes(), &oracle); err != nil {
		t.Fatal(err)
	}
	return oracle
}

func decodeDraft(t *testing.T, body string) oracleDraftInput {
	t.Helper()
	var input oracleDraftInput
	if err := json.Unmarshal([]byte(body), &input); err != nil {
		t.Fatal(err)
	}
	return input
}

func TestOracleDigestMatchesAnIndependentlyWrittenEncoding(t *testing.T) {
	// The canonical encoding, written out by hand rather than produced by oracleDigest.
	canonical := "zenchron/frozen-oracle/1\n" +
		`{"repository":"github.com/acme/project-a","check_id":"protected-guard","finding_lineage":"finding-7",` +
		`"runner":"go-test","path":"internal/guard/guard_oracle_test.go",` +
		`"intent":"A guard rejects empty input and keeps order.",` +
		`"tests":["TestGuardRejectsEmptyInput","TestGuardKeepsOrder"],"content":"` +
		base64.StdEncoding.EncodeToString([]byte(oracleSource)) + `"}`
	sum := sha256.Sum256([]byte(canonical))
	harness := newOracleHarness(t)
	oracle := decodeOracle(t, harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(nil)), http.StatusCreated)
	if oracle.Digest != hex.EncodeToString(sum[:]) || oracle.ID != oracle.Digest[:32] {
		t.Fatalf("digest %s, id %s; want %s", oracle.Digest, oracle.ID, hex.EncodeToString(sum[:]))
	}
	if oracle.State != oracleDraft || oracle.Author != "alice" || oracle.Version != 1 {
		t.Fatalf("unexpected draft %+v", oracle)
	}
}

func TestOracleCreationRefusesEveryUnsafeOrIncompleteDraft(t *testing.T) {
	harness := newOracleHarness(t)
	cases := map[string]func(map[string]any){
		"path traversal":      func(b map[string]any) { b["path"] = "../escape_test.go" },
		"absolute path":       func(b map[string]any) { b["path"] = "/etc/escape_test.go" },
		"not a test file":     func(b map[string]any) { b["path"] = "internal/guard/guard.go" },
		"git metadata":        func(b map[string]any) { b["path"] = ".git/hooks/x_test.go" },
		"git metadata nested": func(b map[string]any) { b["path"] = "a/.GIT/x_test.go" },
		"backslash":           func(b map[string]any) { b["path"] = "a\\b_test.go" },
		"unclean path":        func(b map[string]any) { b["path"] = "a//b_test.go" },
		"empty intent":        func(b map[string]any) { b["intent"] = "" },
		"control in intent":   func(b map[string]any) { b["intent"] = "bad\x1b[31m" },
		"empty content":       func(b map[string]any) { b["content"] = []byte{} },
		"nul in content":      func(b map[string]any) { b["content"] = []byte("func TestGuardKeepsOrder() {\x00}") },
		"oversized content":   func(b map[string]any) { b["content"] = []byte(strings.Repeat("x", maxOracleContentBytes+1)) },
		"unknown runner":      func(b map[string]any) { b["runner"] = "shell" },
		"no tests":            func(b map[string]any) { b["tests"] = []string{} },
		"duplicate tests":     func(b map[string]any) { b["tests"] = []string{"TestGuardKeepsOrder", "TestGuardKeepsOrder"} },
		"not a test name":     func(b map[string]any) { b["tests"] = []string{"Testguard"} },
		"undefined test":      func(b map[string]any) { b["tests"] = []string{"TestGuardRejectsEmptyInput", "TestMissing"} },
		"bad repository":      func(b map[string]any) { b["repository"] = "not a remote" },
		"empty lineage":       func(b map[string]any) { b["finding_lineage"] = "" },
		"unknown field":       func(b map[string]any) { b["state"] = "finalized" },
	}
	for name, mutate := range cases {
		response := harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(mutate))
		if response.Code != http.StatusBadRequest && response.Code != http.StatusForbidden {
			t.Errorf("%s: HTTP %d, want a refusal: %s", name, response.Code, response.Body.String())
		}
	}
}

func TestOracleAuthoringAndReadingFollowRepositoryAccess(t *testing.T) {
	harness := newOracleHarness(t)
	oracle := decodeOracle(t, harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(nil)), http.StatusCreated)
	// Bob has no grant on repository A: neither authoring nor reading, and an unknown id looks the same as a hidden one.
	if got := harness.user("bob", http.MethodPost, "/api/v1/oracles", oracleBody(nil)).Code; got != http.StatusForbidden {
		t.Errorf("bob authored into repository A: HTTP %d", got)
	}
	if got := harness.user("bob", http.MethodGet, "/api/v1/oracles/"+oracle.ID, "").Code; got != http.StatusNotFound {
		t.Errorf("bob read an oracle in repository A: HTTP %d", got)
	}
	if got := harness.user("alice", http.MethodGet, "/api/v1/oracles/"+strings.Repeat("0", 32), "").Code; got != http.StatusNotFound {
		t.Errorf("unknown oracle: HTTP %d", got)
	}
	read := decodeOracle(t, harness.user("alice", http.MethodGet, "/api/v1/oracles/"+oracle.ID, ""), http.StatusOK)
	if string(read.Content) != oracleSource || read.Digest != oracle.Digest {
		t.Fatalf("read back a different oracle: %+v", read)
	}
	if got := harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(nil)).Code; got != http.StatusConflict {
		t.Errorf("identical oracle: HTTP %d, want 409", got)
	}
	// There is no route that edits an oracle.
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if got := harness.user("alice", method, "/api/v1/oracles/"+oracle.ID, oracleBody(nil)).Code; got != http.StatusMethodNotAllowed {
			t.Errorf("%s edited an oracle: HTTP %d", method, got)
		}
	}
}

func TestOracleFinalizationNeedsAnIndependentAdministrator(t *testing.T) {
	harness := newOracleHarness(t)
	draft := decodeOracle(t, harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(nil)), http.StatusCreated)
	finalize := func(login string) *httptest.ResponseRecorder {
		return harness.user(login, http.MethodPost, "/api/v1/oracles/"+draft.ID+"/finalize", "{}")
	}
	if got := finalize("alice").Code; got != http.StatusForbidden {
		t.Errorf("a non-administrator author finalized: HTTP %d", got)
	}
	if got := finalize("bob").Code; got != http.StatusForbidden {
		t.Errorf("a non-administrator finalized: HTTP %d", got)
	}
	// An administrator who is the author is still the author.
	own := decodeOracle(t, harness.user("dave", http.MethodPost, "/api/v1/oracles", oracleBody(func(b map[string]any) {
		b["check_id"] = "protected-guard-2"
	})), http.StatusCreated)
	if got := harness.user("dave", http.MethodPost, "/api/v1/oracles/"+own.ID+"/finalize", "{}").Code; got != http.StatusForbidden {
		t.Errorf("an author finalized their own oracle: HTTP %d", got)
	}
	final := decodeOracle(t, finalize("carol"), http.StatusOK)
	if final.State != oracleFinalized || final.FinalizedBy != "carol" || final.FinalizedAt == nil || final.Digest != draft.Digest ||
		string(final.Content) != oracleSource {
		t.Fatalf("finalization changed or did not freeze the oracle: %+v", final)
	}
	if got := finalize("dave").Code; got != http.StatusConflict {
		t.Errorf("a second finalization: HTTP %d, want 409", got)
	}
}

func TestOracleFinalizationFailsClosedWithoutAnEnforcedAccessPolicy(t *testing.T) {
	store := newOracleStore()
	oracle, err := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if err != nil {
		t.Fatal(err)
	}
	for name, access := range map[string]requestAccess{
		"unenforced operator": {enforced: false, admin: true, user: "carol"},
		"unenforced, no user": {enforced: false, admin: true},
		"enforced, no user":   {enforced: true, admin: true},
		"enforced non-admin":  {enforced: true, user: "carol"},
	} {
		request := withRequestAccess(httptest.NewRequest(http.MethodPost, "/api/v1/oracles/"+oracle.ID+"/finalize", nil), access)
		request.SetPathValue("id", oracle.ID)
		response := httptest.NewRecorder()
		store.serveFinalizeOracle(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("%s: HTTP %d, want 403", name, response.Code)
		}
	}
	if stored, _ := store.get(oracle.ID); stored.State != oracleDraft {
		t.Fatal("a refused finalization changed the oracle")
	}
	if _, err := store.finalize(oracle.ID, ""); err == nil {
		t.Error("an empty finalizer was accepted")
	}
}

func TestOracleVersionsSupersedeOnlyAFinalizedParentInTheSameCheck(t *testing.T) {
	store := newOracleStore()
	parent, err := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if err != nil {
		t.Fatal(err)
	}
	next := func(mutate func(map[string]any)) oracleDraftInput {
		return decodeDraft(t, oracleBody(func(b map[string]any) {
			b["supersedes"] = parent.ID
			b["intent"] = "Version two of the guard intent."
			if mutate != nil {
				mutate(b)
			}
		}))
	}
	if _, err := store.create("alice", next(nil)); err == nil {
		t.Fatal("a draft was superseded")
	}
	if _, err := store.finalize(parent.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.create("alice", next(func(b map[string]any) { b["check_id"] = "another-check" })); err == nil {
		t.Error("a version in a different check superseded the parent")
	}
	if _, err := store.create("alice", next(func(b map[string]any) { b["finding_lineage"] = "finding-8" })); err == nil {
		t.Error("a version in a different finding lineage superseded the parent")
	}
	child, err := store.create("alice", next(nil))
	if err != nil || child.Version != 2 || child.Supersedes != parent.ID {
		t.Fatalf("version two: %+v, %v", child, err)
	}
	if _, err := store.create("alice", next(func(b map[string]any) { b["intent"] = "A competing version two." })); err == nil {
		t.Error("a parent was superseded twice")
	}
	kept, _ := store.get(parent.ID)
	if kept.State != oracleFinalized || kept.Digest != parent.Digest || string(kept.Content) != oracleSource {
		t.Fatal("superseding changed the earlier version")
	}
}

func TestOraclesSurviveRestartAndTamperingStopsStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json.oracles")
	store, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	oracle, err := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.finalize(oracle.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	reopened, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if frozen, ok := reopened.finalized(oracle.ID); !ok || frozen.Digest != oracle.Digest || frozen.FinalizedBy != "carol" {
		t.Fatalf("restart lost the finalized oracle: %+v", frozen)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	weaker := base64.StdEncoding.EncodeToString([]byte(oracleSource + "// weaker\n"))
	for name, edit := range map[string]func(string) string{
		"altered content": func(s string) string {
			return strings.Replace(s, base64.StdEncoding.EncodeToString([]byte(oracleSource)), weaker, 1)
		},
		"author finalized own": func(s string) string {
			return strings.Replace(s, `"finalized_by":"carol"`, `"finalized_by":"alice"`, 1)
		},
		"draft with a finalizer": func(s string) string {
			return strings.Replace(s, `"state":"finalized"`, `"state":"draft"`, 1)
		},
		"unknown state": func(s string) string { return strings.Replace(s, `"state":"finalized"`, `"state":"approved"`, 1) },
	} {
		tampered := edit(string(original))
		if tampered == string(original) {
			t.Fatalf("%s: the edit changed nothing", name)
		}
		if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openOracleStore(path); err == nil {
			t.Errorf("%s: startup accepted a tampered oracle", name)
		}
	}
}

func TestOracleStoreIsPartOfTheAgentRunStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json")
	runs, err := openAgentRunStore(path, newWorkerRegistry(), newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	oracle, err := runs.oracles.create("alice", decodeDraft(t, oracleBody(nil)))
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := openAgentRunStore(path, newWorkerRegistry(), newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	if _, found := reopened.oracles.get(oracle.ID); !found {
		t.Fatal("the run store restart lost the oracle")
	}
}

// A state file can be edited by anyone who can write it, so startup repeats the rules create enforces on a chain of
// versions, with the digests recomputed so that only the chain, not the digest, is wrong.
func TestOracleStartupChecksTheWholeSupersedeChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json.oracles")
	store, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.finalize(root.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	next := decodeDraft(t, oracleBody(func(b map[string]any) { b["supersedes"] = root.ID; b["intent"] = "A newer intent." }))
	child, err := store.create("alice", next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.finalize(child.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rewrite := func(oracle frozenOracle) frozenOracle {
		digest := oracleDigest(oracle.draftInput())
		oracle.Digest, oracle.ID = digest, digest[:32]
		return oracle
	}
	for name, mutate := range map[string]func(items map[string]frozenOracle){
		"a child in another check": func(items map[string]frozenOracle) {
			delete(items, child.ID)
			moved := child
			moved.CheckID = "another-check"
			moved = rewrite(moved)
			items[moved.ID] = moved
		},
		"a child in another finding": func(items map[string]frozenOracle) {
			delete(items, child.ID)
			moved := child
			moved.FindingLineage = "finding-8"
			moved = rewrite(moved)
			items[moved.ID] = moved
		},
		"two children of one parent": func(items map[string]frozenOracle) {
			twin := child
			twin.Intent = "A rival newer intent."
			twin = rewrite(twin)
			items[twin.ID] = twin
		},
		"a root that is not version 1": func(items map[string]frozenOracle) {
			delete(items, child.ID)
			moved := root
			moved.Version = 2
			items[moved.ID] = moved
		},
	} {
		var state oracleState
		if err := json.Unmarshal(original, &state); err != nil {
			t.Fatal(err)
		}
		mutate(state.Items)
		encoded, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openOracleStore(path); err == nil {
			t.Errorf("%s: startup accepted an invalid chain", name)
		}
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openOracleStore(path); err != nil {
		t.Fatalf("the untouched chain must still load: %v", err)
	}
}
