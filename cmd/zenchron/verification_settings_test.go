package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	if preference, _ := settings.effective("b", nil); preference != verificationHost {
		t.Errorf("auto with VMs disabled = %q, want host_confined, never a VM", preference)
	}
	if preference, reason := settings.effective("a", nil); preference != verificationHost || !strings.HasPrefix(reason, "repository") {
		t.Errorf("repository preference = %q (%s)", preference, reason)
	}
}

// Under an access policy a reader who is not an administrator sees only the repositories they may access.
func TestVerificationPolicyReadIsScopedToTheReadersRepositories(t *testing.T) {
	visible, hidden := strings.Repeat("a", 32), strings.Repeat("b", 32)
	store := &verificationSettingsStore{settings: verificationSettings{Revision: 1, VMEnabled: true,
		DefaultPreference: verificationAuto, Repositories: map[string]string{visible: verificationVM, hidden: verificationHost}},
		repositoryOf: func(id string) (string, bool) {
			return map[string]string{visible: "github.com/acme/api", hidden: "github.com/acme/secret"}[id], id == visible || id == hidden
		}}
	read := func(access requestAccess) map[string]string {
		response := httptest.NewRecorder()
		store.get(response, withRequestAccess(httptest.NewRequest(http.MethodGet, "/api/v1/verification-settings", nil), access))
		var body struct {
			Settings verificationSettings `json:"settings"`
		}
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body.Settings.Repositories
	}
	if repositories := read(requestAccess{enforced: true, user: "dev", repositories: []string{"github.com/acme/api"}}); len(repositories) != 1 ||
		repositories[visible] != verificationVM {
		t.Fatalf("reader sees %v, want only their repository", repositories)
	}
	if repositories := read(requestAccess{enforced: true, user: "root", admin: true}); len(repositories) != 2 {
		t.Fatalf("administrator sees %v, want every repository", repositories)
	}
	if store.current().Repositories[hidden] == "" {
		t.Fatal("scoping a read changed the stored policy")
	}
}

// #873: a worker that reports it cannot meet a run's verification preference is refused the run before dispatch,
// with the reason; an older worker that reports nothing is still handed the run and refuses it itself.
func TestUnmeetableVerificationPreferenceIsRefusedBeforeDispatch(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	if code := harness.call(http.MethodPut, "/api/v1/verification-settings", `{"expected_revision":0,"vm_enabled":true,`+
		`"default_preference":"auto","repositories":{"`+testProjectID+`":"isolated_vm"}}`).Code; code != http.StatusOK {
		t.Fatalf("save policy = %d", code)
	}
	heartbeat := func(environments string) {
		body := `{"name":"worker","providers":[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}],` +
			`"projects":[{"id":"` + testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform",` +
			`"head":"` + commit(9) + `","verification":"configured"` + environments + `}]}`
		if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
			t.Fatalf("heartbeat = %d %s", response.Code, response.Body.String())
		}
	}
	heartbeat(`,"verification_environments":["host_confined"]`)
	run := harness.createIssueRun()
	if response := harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", ""); response.Code != http.StatusNoContent {
		t.Fatalf("claim of an unmeetable run = %d, want nothing handed out", response.Code)
	}
	refused, _ := harness.store.get(run.ID)
	if refused.Status != "failed" || !strings.Contains(refused.Error, "Refused before dispatch") ||
		!strings.Contains(refused.Error, "isolated_vm") || refused.Attempts != 0 {
		t.Fatalf("refused run = %s %q attempts %d", refused.Status, refused.Error, refused.Attempts)
	}

	// A worker that can verify the repository nowhere sends an empty list on the wire and is refused too.
	heartbeat(`,"verification_environments":[]`)
	nowhere := harness.createIssueRun()
	harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", "")
	if refused, _ := harness.store.get(nowhere.ID); refused.Status != "failed" || !strings.Contains(refused.Error, "only in: none") {
		t.Fatalf("run for a worker that can verify nowhere = %s %q", refused.Status, refused.Error)
	}

	// A worker that reports nothing (an older release) is still handed the run: it refuses an unmet preference itself.
	heartbeat("")
	second := harness.createIssueRun()
	if command := harness.claim(); command.ID != second.ID || command.VerificationPreference != workerapi.VerificationEnvironmentVM {
		t.Fatalf("claim from a worker that does not report environments = %#v", command)
	}
}

// #873 product defaults: a repository override wins; otherwise its products' defaults apply, the most isolated one when
// they differ; otherwise the organization default.
func TestVerificationPolicyProductDefaultsAndPrecedence(t *testing.T) {
	shop, platform := strings.Repeat("a", 32), strings.Repeat("b", 32)
	settings := verificationSettings{VMEnabled: true, DefaultPreference: verificationAuto,
		Products: map[string]string{shop: verificationHost, platform: verificationVM}, Repositories: map[string]string{"r": verificationHost}}
	if preference, reason := settings.effective("x", []string{shop}); preference != verificationHost || !strings.HasPrefix(reason, "product") {
		t.Errorf("product default = %q (%s)", preference, reason)
	}
	if preference, _ := settings.effective("x", []string{shop, platform}); preference != verificationVM {
		t.Errorf("repository in two products = %q, want the most isolated default", preference)
	}
	if preference, reason := settings.effective("r", []string{platform}); preference != verificationHost || !strings.HasPrefix(reason, "repository") {
		t.Errorf("repository override = %q (%s), want it to win over the product", preference, reason)
	}
	if preference, reason := settings.effective("x", nil); preference != verificationAuto || !strings.HasPrefix(reason, "organization") {
		t.Errorf("no product default = %q (%s)", preference, reason)
	}
	disabled := verificationSettings{VMEnabled: false, DefaultPreference: verificationAuto, Products: map[string]string{shop: verificationVM}}
	if disabled.problem() == "" {
		t.Error("a product VM default was accepted while VMs are disabled")
	}
}

// A settings change applies to future work: a run already queued keeps the policy it was created under (#873).
func TestQueuedRunKeepsThePolicyItWasCreatedUnder(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	save := func(revision int, preference string) {
		if code := harness.call(http.MethodPut, "/api/v1/verification-settings", `{"expected_revision":`+
			strconv.Itoa(revision)+`,"vm_enabled":true,"default_preference":"`+preference+`"}`).Code; code != http.StatusOK {
			t.Fatalf("save policy revision %d = %d", revision, code)
		}
	}
	save(0, "host_confined")
	queued := harness.createIssueRun()
	save(1, "isolated_vm")
	later := harness.createIssueRun()
	first, _ := harness.store.get(queued.ID)
	second, _ := harness.store.get(later.ID)
	if first.VerificationPreference != workerapi.VerificationEnvironmentHostConfined || first.VerificationPolicyRevision != 1 {
		t.Fatalf("queued run = %q revision %d, want the policy it was created under", first.VerificationPreference,
			first.VerificationPolicyRevision)
	}
	if second.VerificationPreference != workerapi.VerificationEnvironmentVM || second.VerificationPolicyRevision != 2 {
		t.Fatalf("new run = %q revision %d, want the new policy", second.VerificationPreference,
			second.VerificationPolicyRevision)
	}
	if command := harness.claim(); command.ID != queued.ID ||
		command.VerificationPreference != workerapi.VerificationEnvironmentHostConfined {
		t.Fatalf("claimed = %#v, want the queued run under its own policy", command)
	}
}

// A verify group the worker declares as needing a loopback listener cannot run on shared host loopback, so a policy
// that cannot use the VM is refused before a producer runs, not after (#873).
func TestDeclaredListenerRequirementIsRefusedBeforeDispatch(t *testing.T) {
	for name, c := range map[string]struct {
		preference, environments, requirement string
		refused                               bool
	}{
		"explicit host":   {"host_confined", `["host_confined","isolated_vm"]`, "loopback_listener", true},
		"auto without vm": {"auto", `["host_confined"]`, "loopback_listener", true},
		"auto with vm":    {"auto", `["host_confined","isolated_vm"]`, "loopback_listener", false},
		"explicit vm":     {"isolated_vm", `["host_confined","isolated_vm"]`, "loopback_listener", false},
		// A group that needs the guest image's toolchain is refused the same way (#873).
		"toolchain, explicit host":   {"host_confined", `["host_confined","isolated_vm"]`, "guest_toolchain", true},
		"toolchain, auto without vm": {"auto", `["host_confined"]`, "guest_toolchain", true},
		"toolchain, auto with vm":    {"auto", `["host_confined","isolated_vm"]`, "guest_toolchain", false},
	} {
		t.Run(name, func(t *testing.T) {
			harness := newDeliveryHarness(t, workerapi.ProviderCodex)
			if code := harness.call(http.MethodPut, "/api/v1/verification-settings", `{"expected_revision":0,`+
				`"vm_enabled":true,"default_preference":"auto","repositories":{"`+testProjectID+`":"`+c.preference+
				`"}}`).Code; code != http.StatusOK {
				t.Fatalf("save policy = %d", code)
			}
			body := `{"name":"worker","providers":[{"id":"codex-cli","version":"1.2.3","ready":true,` +
				`"sandboxed_commands":true}],"projects":[{"id":"` + testProjectID + `","name":"platform","branch":"main",` +
				`"git_remote":"github.com/acme/platform","head":"` + commit(9) + `","verification":"configured",` +
				`"verification_environments":` + c.environments + `,"verification_requirements":["` + c.requirement + `"]}]}`
			if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
				t.Fatalf("heartbeat = %d %s", response.Code, response.Body.String())
			}
			run := harness.createIssueRun()
			harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", "")
			stored, _ := harness.store.get(run.ID)
			refused := stored.Status == "failed" && strings.Contains(stored.Error, c.requirement) && stored.Attempts == 0
			if refused != c.refused {
				t.Fatalf("run = %s %q attempts %d, want refused %v", stored.Status, stored.Error, stored.Attempts, c.refused)
			}
		})
	}
}

// Before any run, a reader sees each checkout's effective preference, why, and the refusal a run would get, from the
// same rule the claim applies (#873).
func TestVerificationSettingsShowEffectivePreferenceBeforeAnyRun(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	if code := harness.call(http.MethodPut, "/api/v1/verification-settings", `{"expected_revision":0,"vm_enabled":true,`+
		`"default_preference":"auto","repositories":{"`+testProjectID+`":"isolated_vm"}}`).Code; code != http.StatusOK {
		t.Fatalf("save policy = %d", code)
	}
	body := `{"name":"worker","providers":[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}],` +
		`"projects":[{"id":"` + testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform",` +
		`"head":"` + commit(9) + `","verification":"configured","verification_environments":["host_confined"]}]}`
	if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d %s", response.Code, response.Body.String())
	}
	var read struct {
		Effective []effectiveVerification `json:"effective"`
	}
	if err := json.NewDecoder(harness.call(http.MethodGet, "/api/v1/verification-settings", "").Body).Decode(&read); err != nil {
		t.Fatal(err)
	}
	if len(read.Effective) != 1 || read.Effective[0].Preference != workerapi.VerificationEnvironmentVM ||
		read.Effective[0].Reason != "repository isolated_vm" ||
		!strings.Contains(read.Effective[0].Refusal, "Refused before dispatch") {
		t.Fatalf("effective = %+v", read.Effective)
	}
}

// An approved plan keeps the policy it was approved under for every unit, including units that start after a
// settings change; a plan approved afterwards uses the new revision (#873).
func TestApprovedPlanKeepsThePolicyItWasApprovedUnder(t *testing.T) {
	harness := newGraphHarness(t)
	save := func(revision int, preference string) {
		if code := harness.call(http.MethodPut, "/api/v1/verification-settings", `{"expected_revision":`+
			strconv.Itoa(revision)+`,"vm_enabled":true,"default_preference":"`+preference+`"}`).Code; code != http.StatusOK {
			t.Fatalf("save policy revision %d = %d", revision, code)
		}
	}
	save(0, "host_confined")
	graph := harness.start(harness.planBody(unitJSON("api", unitProduce, harness.profile.ID),
		unitJSON("integrate", unitIntegrate, "", "api"), unitJSON("check", unitReview, harness.reviewer.ID, "integrate")))
	if graph.VerificationPreference != workerapi.VerificationEnvironmentHostConfined || graph.VerificationPolicyRevision != 1 {
		t.Fatalf("approved graph = %q revision %d", graph.VerificationPreference, graph.VerificationPolicyRevision)
	}
	save(1, "isolated_vm")
	harness.handOff(harness.claimUnit("api"), commit(1), "api")
	// The integration run is created only now, after the change.
	integration := harness.claimUnit("integrate")
	run, _ := harness.store.get(integration.ID)
	if integration.VerificationPreference != workerapi.VerificationEnvironmentHostConfined || run.VerificationPolicyRevision != 1 {
		t.Fatalf("unit started after the change = %q revision %d, want the approved policy",
			integration.VerificationPreference, run.VerificationPolicyRevision)
	}
}

// #997: an explicit environment for a repository whose worker has no verify commands is refused with its own
// diagnostic, distinct from a missing capability, both in the effective policy and before any run is handed out. Auto
// demands no environment, so it is not refused here.
func TestExplicitPreferenceForARepositoryWithoutVerifyCommandsIsRefused(t *testing.T) {
	harness := newDeliveryHarness(t, workerapi.ProviderCodex)
	body := `{"name":"worker","providers":[{"id":"codex-cli","version":"1.2.3","ready":true,"sandboxed_commands":true}],` +
		`"projects":[{"id":"` + testProjectID + `","name":"platform","branch":"main","git_remote":"github.com/acme/platform",` +
		`"head":"` + commit(9) + `","verification":"missing"}]}`
	if response := harness.call(http.MethodPut, "/api/v1/workers/"+testWorkerID+"/heartbeat", body); response.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d %s", response.Code, response.Body.String())
	}
	effective := func(revision int, preference string) effectiveVerification {
		t.Helper()
		repositories := "{}"
		if preference != "" {
			repositories = `{"` + testProjectID + `":"` + preference + `"}`
		}
		if code := harness.call(http.MethodPut, "/api/v1/verification-settings", fmt.Sprintf(`{"expected_revision":%d,"vm_enabled":true,`+
			`"default_preference":"auto","repositories":%s}`, revision, repositories)).Code; code != http.StatusOK {
			t.Fatalf("save policy %q = %d", preference, code)
		}
		var read struct {
			Effective []effectiveVerification `json:"effective"`
		}
		if err := json.NewDecoder(harness.call(http.MethodGet, "/api/v1/verification-settings", "").Body).Decode(&read); err != nil ||
			len(read.Effective) != 1 {
			t.Fatalf("effective = %+v, %v", read.Effective, err)
		}
		return read.Effective[0]
	}
	for revision, preference := range []string{workerapi.VerificationEnvironmentVM, workerapi.VerificationEnvironmentHostConfined} {
		if got := effective(revision, preference); !strings.Contains(got.Refusal, "has no verify commands for this repository") ||
			strings.Contains(got.Refusal, "can verify this repository only in") {
			t.Fatalf("%s on a repository without verify commands = %+v", preference, got)
		}
	}
	run := harness.createIssueRun()
	if response := harness.call(http.MethodPost, "/api/v1/workers/"+testWorkerID+"/agent-runs/claim", ""); response.Code != http.StatusNoContent {
		t.Fatalf("claim under an unverifiable explicit preference = %d, want nothing handed out", response.Code)
	}
	if refused, _ := harness.store.get(run.ID); refused.Status != "failed" || !strings.Contains(refused.Error, "no verify commands") ||
		refused.Attempts != 0 {
		t.Fatalf("refused run = %s %q attempts %d", refused.Status, refused.Error, refused.Attempts)
	}
	if got := effective(2, ""); got.Refusal != "" || got.Preference != "auto" {
		t.Fatalf("auto on a repository without verify commands = %+v, want no refusal", got)
	}
}
