package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// #873: the verification policy is revisioned and audited, writable only by the local operator, validated, and frozen
// on a run at its first claim, so a later change never alters work already started.
func TestVerificationPolicyIsAuditedAndFrozenAtClaim(t *testing.T) {
	harness := newGraphHarness(t)
	put := func(body string) *http.Response {
		return harness.call(http.MethodPut, "/api/v1/verification-settings", body).Result()
	}
	if code := harness.callFrom("203.0.113.7:41000", http.MethodPut, "/api/v1/verification-settings",
		`{"expected_revision":0,"vm_enabled":true,"default_preference":"auto"}`).Code; code != http.StatusForbidden {
		t.Fatalf("remote policy write = %d, want 403", code)
	}
	for body, want := range map[string]int{
		`{"expected_revision":0,"vm_enabled":false,"default_preference":"isolated_vm"}`: http.StatusBadRequest,
		`{"expected_revision":0,"vm_enabled":true,"default_preference":"unconfined"}`:   http.StatusBadRequest,
		`{"expected_revision":0,"vm_enabled":false,"default_preference":"auto","repositories":{"` + testProjectID +
			`":"isolated_vm"}}`: http.StatusBadRequest,
		`{"expected_revision":3,"vm_enabled":true,"default_preference":"auto"}`: http.StatusConflict,
	} {
		if response := put(body); response.StatusCode != want {
			t.Errorf("%s = %d, want %d", body, response.StatusCode, want)
		}
	}
	if response := put(`{"expected_revision":0,"vm_enabled":true,"default_preference":"auto","repositories":{"` +
		testProjectID + `":"isolated_vm"}}`); response.StatusCode != http.StatusOK {
		t.Fatalf("save policy = %d", response.StatusCode)
	}
	var read struct {
		Settings verificationSettings `json:"settings"`
		CanEdit  bool                 `json:"can_edit"`
	}
	if err := json.NewDecoder(harness.call(http.MethodGet, "/api/v1/verification-settings", "").Body).Decode(&read); err != nil ||
		read.Settings.Revision != 1 || !read.CanEdit || len(read.Settings.History) != 1 || read.Settings.History[0].By == "" {
		t.Fatalf("policy = %#v, %v", read, err)
	}

	// The first claim freezes the repository's preference on the run and sends it to the worker.
	harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	command := harness.claimUnit("api")
	if command.VerificationPreference != workerapi.VerificationEnvironmentVM {
		t.Fatalf("claimed preference = %q, want the repository's isolated_vm", command.VerificationPreference)
	}
	if response := put(`{"expected_revision":1,"vm_enabled":false,"default_preference":"host_confined"}`); response.StatusCode != http.StatusOK {
		t.Fatalf("change policy = %d", response.StatusCode)
	}
	run, _ := harness.store.get(command.ID)
	if run.VerificationPreference != workerapi.VerificationEnvironmentVM || run.VerificationPolicyRevision != 1 ||
		!strings.Contains(run.VerificationPolicyReason, "repository") {
		t.Fatalf("frozen run = %q revision %d (%s), want the policy it was first claimed under",
			run.VerificationPreference, run.VerificationPolicyRevision, run.VerificationPolicyReason)
	}
}

func TestVerificationPolicyEffectivePreference(t *testing.T) {
	settings := verificationSettings{VMEnabled: false, DefaultPreference: verificationAuto,
		Repositories: map[string]string{"a": verificationHost}}
	if preference, _ := settings.effective("b"); preference != verificationHost {
		t.Errorf("auto with VMs disabled = %q, want host_confined, never a VM", preference)
	}
	if preference, reason := settings.effective("a"); preference != verificationHost || !strings.HasPrefix(reason, "repository") {
		t.Errorf("repository preference = %q (%s)", preference, reason)
	}
}
