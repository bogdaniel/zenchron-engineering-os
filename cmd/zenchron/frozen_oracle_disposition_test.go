package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const promotedPR = "acme/platform#321"

func disposeBody(disposition, reason, promotedTo string) string {
	encoded, _ := json.Marshal(oracleDispositionInput{Disposition: disposition, Reason: reason, PromotedTo: promotedTo})
	return string(encoded)
}

// finalizedOracle authors an oracle as alice and finalizes it as carol through the real auth chain.
func finalizedOracle(t *testing.T, harness *accessHarness) frozenOracle {
	t.Helper()
	draft := decodeOracle(t, harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(nil)), http.StatusCreated)
	return decodeOracle(t, harness.user("carol", http.MethodPost, "/api/v1/oracles/"+draft.ID+"/finalize", "{}"), http.StatusOK)
}

func TestOracleDispositionNeedsAFinalizedOracleAndAnIndependentAdministrator(t *testing.T) {
	harness := newOracleHarness(t)
	draft := decodeOracle(t, harness.user("alice", http.MethodPost, "/api/v1/oracles", oracleBody(nil)), http.StatusCreated)
	dispose := func(login, id, body string) int {
		return harness.user(login, http.MethodPost, "/api/v1/oracles/"+id+"/disposition", body).Code
	}
	body := disposeBody(dispositionDuplicate, "Already covered by guard_test.go.", "")
	if got := dispose("carol", draft.ID, body); got != http.StatusConflict {
		t.Errorf("a draft was given a disposition: HTTP %d, want 409", got)
	}
	final := decodeOracle(t, harness.user("carol", http.MethodPost, "/api/v1/oracles/"+draft.ID+"/finalize", "{}"), http.StatusOK)
	for login, want := range map[string]int{"alice": http.StatusForbidden, "bob": http.StatusForbidden} {
		if got := dispose(login, final.ID, body); got != want {
			t.Errorf("%s: HTTP %d, want %d", login, got, want)
		}
	}
	// An administrator who authored the oracle is still its author.
	own := decodeOracle(t, harness.user("dave", http.MethodPost, "/api/v1/oracles", oracleBody(func(b map[string]any) {
		b["check_id"] = "protected-guard-2"
	})), http.StatusCreated)
	harness.user("carol", http.MethodPost, "/api/v1/oracles/"+own.ID+"/finalize", "{}")
	if got := dispose("dave", own.ID, body); got != http.StatusForbidden {
		t.Errorf("an author set their own oracle's disposition: HTTP %d, want 403", got)
	}
	if got := dispose("carol", strings.Repeat("0", 32), body); got != http.StatusNotFound {
		t.Errorf("unknown oracle: HTTP %d, want 404", got)
	}
	got := decodeOracle(t, harness.user("dave", http.MethodPost, "/api/v1/oracles/"+final.ID+"/disposition", body), http.StatusOK)
	if got.current() != dispositionDuplicate || len(got.Dispositions) != 1 || got.Dispositions[0].By != "dave" ||
		got.Digest != final.Digest || string(got.Content) != oracleSource {
		t.Fatalf("disposition changed the oracle or was not recorded: %+v", got)
	}
}

func TestOracleDispositionRefusesEveryInvalidInput(t *testing.T) {
	store := newOracleStore()
	draft, err := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.finalize(draft.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]oracleDispositionInput{
		"unknown vocabulary":         {"obsolete", "reason", ""},
		"empty reason":               {dispositionDuplicate, "", ""},
		"control character":          {dispositionDuplicate, "bad\x00reason", ""},
		"oversize reason":            {dispositionDuplicate, strings.Repeat("r", maxDispositionReasonBytes+1), ""},
		"promotion with no target":   {dispositionPromoted, "Maintained now.", ""},
		"promotion to free text":     {dispositionPromoted, "Maintained now.", "the main branch"},
		"promotion with an option":   {dispositionPromoted, "Maintained now.", "--upload-pack=x/y#1"},
		"reference on a non-promote": {dispositionDuplicate, "Covered.", promotedPR},
	} {
		if _, err := store.dispose(draft.ID, "dave", input); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if stored, _ := store.get(draft.ID); len(stored.Dispositions) != 0 {
		t.Fatal("a refused disposition was recorded")
	}
}

func TestOracleDispositionKeepsAnAppendOnlyHistoryAndAPromotionIsFinal(t *testing.T) {
	store := newOracleStore()
	draft, _ := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if _, err := store.finalize(draft.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.get(draft.ID); got.current() != dispositionAwaitingAuthority {
		t.Fatalf("a finalized oracle with no decision is %q, want awaiting-authority", got.current())
	}
	for _, step := range []oracleDispositionInput{
		{dispositionFixtureOnly, "Only a fixture for the guard.", ""},
		{dispositionNotApplicable, "The guard was deleted.", ""},
		{dispositionPromoted, "Maintained as guard_test.go.", promotedPR},
	} {
		if _, err := store.dispose(draft.ID, "dave", step); err != nil {
			t.Fatalf("%s: %v", step.Disposition, err)
		}
	}
	got, _ := store.get(draft.ID)
	if len(got.Dispositions) != 3 || got.Dispositions[0].Disposition != dispositionFixtureOnly ||
		got.Dispositions[2].PromotedTo != promotedPR || got.current() != dispositionPromoted {
		t.Fatalf("history was not kept in order: %+v", got.Dispositions)
	}
	if _, err := store.dispose(draft.ID, "dave", oracleDispositionInput{dispositionInvalid, "Changed my mind.", ""}); err != errOracleDispositionFinal {
		t.Fatalf("a promoted oracle's disposition changed: %v", err)
	}
}

func TestOracleDispositionInvalidOrSensitiveStopsExecutionButKeepsTheOracle(t *testing.T) {
	for _, disposition := range []string{dispositionInvalid, dispositionSensitive} {
		store := newOracleStore()
		draft, _ := store.create("alice", decodeDraft(t, oracleBody(nil)))
		if _, err := store.finalize(draft.ID, "carol"); err != nil {
			t.Fatal(err)
		}
		if _, ok := store.finalized(draft.ID); !ok {
			t.Fatal("a finalized oracle was not runnable")
		}
		if _, err := store.dispose(draft.ID, "dave", oracleDispositionInput{disposition, "Defective.", ""}); err != nil {
			t.Fatal(err)
		}
		if _, ok := store.finalized(draft.ID); ok {
			t.Errorf("%s: protected execution can still use the oracle", disposition)
		}
		if kept, found := store.get(draft.ID); !found || string(kept.Content) != oracleSource {
			t.Errorf("%s: the oracle was not retained", disposition)
		}
		// A later review may restore it, because the history records every decision and nothing was deleted.
		if _, err := store.dispose(draft.ID, "dave", oracleDispositionInput{dispositionAwaitingAuthority, "Re-reviewing.", ""}); err != nil {
			t.Fatal(err)
		}
		if _, ok := store.finalized(draft.ID); !ok {
			t.Errorf("%s: a reset to awaiting-authority did not make the oracle runnable again", disposition)
		}
	}
}

func TestOracleDispositionSensitiveWithholdsTheBytesFromEveryoneButAdministrators(t *testing.T) {
	harness := newOracleHarness(t)
	oracle := finalizedOracle(t, harness)
	read := func(login string) frozenOracle {
		return decodeOracle(t, harness.user(login, http.MethodGet, "/api/v1/oracles/"+oracle.ID, ""), http.StatusOK)
	}
	if got := read("alice"); string(got.Content) != oracleSource || got.Intent == "" {
		t.Fatalf("an unflagged oracle was withheld: %+v", got)
	}
	decodeOracle(t, harness.user("dave", http.MethodPost, "/api/v1/oracles/"+oracle.ID+"/disposition",
		disposeBody(dispositionSensitive, "Contains a live token.", "")), http.StatusOK)
	if got := read("alice"); len(got.Content) != 0 || got.Intent != "" || got.Digest != oracle.Digest || got.current() != dispositionSensitive {
		t.Fatalf("the author still reads a sensitive oracle's bytes: %+v", got)
	}
	if got := read("carol"); string(got.Content) != oracleSource {
		t.Fatalf("an administrator cannot read the oracle they must decide on: %+v", got)
	}
}

func TestOracleDispositionsSurviveRestartAndTamperingStopsStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-runs.json.oracles")
	store, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	draft, _ := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if _, err := store.finalize(draft.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.dispose(draft.ID, "dave", oracleDispositionInput{dispositionPromoted, "Maintained.", promotedPR}); err != nil {
		t.Fatal(err)
	}
	reopened, err := openOracleStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := reopened.get(draft.ID); got.current() != dispositionPromoted || got.Dispositions[0].PromotedTo != promotedPR {
		t.Fatalf("restart lost the disposition: %+v", got.Dispositions)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(string) string{
		"author set it": func(s string) string { return strings.Replace(s, `"by":"dave"`, `"by":"alice"`, 1) },
		"unknown disposition": func(s string) string {
			return strings.Replace(s, `"disposition":"promoted"`, `"disposition":"shelved"`, 1)
		},
		"promotion without a target": func(s string) string {
			return strings.Replace(s, `,"promoted_to":"`+promotedPR+`"`, "", 1)
		},
		"on a draft": func(s string) string { return strings.Replace(s, `"state":"finalized"`, `"state":"draft"`, 1) },
	} {
		tampered := edit(string(original))
		if tampered == string(original) {
			t.Fatalf("%s: the edit changed nothing", name)
		}
		if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openOracleStore(path); err == nil {
			t.Errorf("%s: startup accepted a tampered disposition", name)
		}
	}
}

func TestOracleDispositionFailsClosedWithoutAnEnforcedAccessPolicy(t *testing.T) {
	store := newOracleStore()
	draft, _ := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if _, err := store.finalize(draft.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	for name, access := range map[string]requestAccess{
		"unenforced operator": {enforced: false, admin: true, user: "dave"},
		"enforced, no user":   {enforced: true, admin: true},
		"enforced non-admin":  {enforced: true, user: "dave"},
	} {
		request := withRequestAccess(httptest.NewRequest(http.MethodPost, "/api/v1/oracles/"+draft.ID+"/disposition",
			strings.NewReader(disposeBody(dispositionDuplicate, "Covered.", ""))), access)
		request.SetPathValue("id", draft.ID)
		response := httptest.NewRecorder()
		store.serveDisposeOracle(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("%s: HTTP %d, want 403", name, response.Code)
		}
	}
	if got, _ := store.get(draft.ID); len(got.Dispositions) != 0 {
		t.Fatal("a refused request recorded a disposition")
	}
}

func TestOracleDispositionHistoryIsBounded(t *testing.T) {
	store := newOracleStore()
	draft, _ := store.create("alice", decodeDraft(t, oracleBody(nil)))
	if _, err := store.finalize(draft.ID, "carol"); err != nil {
		t.Fatal(err)
	}
	for range maxOracleDispositions {
		if _, err := store.dispose(draft.ID, "dave", oracleDispositionInput{dispositionAwaitingAuthority, "Still reviewing.", ""}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.dispose(draft.ID, "dave", oracleDispositionInput{dispositionDuplicate, "Covered.", ""}); err != errOracleDispositionLimit {
		t.Fatalf("a full history accepted another entry: %v", err)
	}
}
