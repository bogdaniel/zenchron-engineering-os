package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOrganizationSettingsRequireConfiguredAdministratorAndPersist(t *testing.T) {
	productID := strings.Repeat("a", 32)
	productRecord := product{ID: productID, Name: "Core", RepositoryIDs: []string{}, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	path := filepath.Join(t.TempDir(), "products.json")
	store := &productStore{items: map[string]product{productID: productRecord}, path: path}
	if err := store.persistLocked(); err != nil {
		t.Fatalf("persist product fixture: %v", err)
	}
	body := `{"expected_revision":0,"name":"Zenchron","slug":"zenchron","timezone":"Europe/Bucharest","default_product_id":"` + productID + `"}`

	for _, access := range []requestAccess{{user: "operator"}, {enforced: true, user: "viewer", policy: &accessFile{}}} {
		response := updateOrganizationRequest(store, access, body)
		if response.Code != http.StatusForbidden {
			t.Fatalf("non-admin update returned HTTP %d, want forbidden", response.Code)
		}
	}
	admin := requestAccess{enforced: true, user: "operator", admin: true, policy: &accessFile{Admins: []string{"operator"}}}
	response := updateOrganizationRequest(store, admin, body)
	var saved organizationSettings
	if err := json.NewDecoder(response.Body).Decode(&saved); err != nil || response.Code != http.StatusOK || saved.Revision != 1 {
		t.Fatalf("admin update = %#v, decode error = %v, HTTP %d", saved, err, response.Code)
	}
	renamedBody := `{"expected_revision":1,"name":"Zenchron","slug":"zenchron-renamed",` +
		`"timezone":"Europe/Bucharest","default_product_id":"` + productID + `"}`
	renamed := updateOrganizationRequest(store, admin, renamedBody)
	if err := json.NewDecoder(renamed.Body).Decode(&saved); err != nil || renamed.Code != http.StatusOK ||
		saved.Revision != 2 || saved.Slug != "zenchron-renamed" {
		t.Fatalf("organization slug update = %#v, decode error = %v, HTTP %d", saved, err, renamed.Code)
	}
	productsState, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(productsState), "organization_settings") {
		t.Fatalf("profile update changed the legacy products snapshot: %s, error %v", productsState, err)
	}
	if _, err := os.Stat(organizationSettingsPath(path)); err != nil {
		t.Fatalf("organization settings snapshot was not written: %v", err)
	}

	reopened, err := openProductStore(path)
	if err != nil || reopened.organizationSettings == nil || *reopened.organizationSettings != saved {
		t.Fatalf("reloaded organization settings = %#v, error %v; want %#v", reopened, err, saved)
	}
	if linked, exists := reopened.items[productID]; !exists || linked.ID != productID {
		t.Fatalf("slug update changed its stable product reference: %#v", reopened.items)
	}
	stale := updateOrganizationRequest(reopened, admin, body)
	if stale.Code != http.StatusConflict || reopened.organizationSettings.Revision != 2 {
		t.Fatalf("stale update returned HTTP %d or changed revision to %d", stale.Code, reopened.organizationSettings.Revision)
	}
}

func TestOrganizationSettingsAPIRequiresAdminFromConfiguredAccessPolicy(t *testing.T) {
	productID := strings.Repeat("c", 32)
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "products.json")
	products := &productStore{items: map[string]product{productID: {ID: productID, Name: "Core", RepositoryIDs: []string{},
		CreatedAt: now, UpdatedAt: now}}, path: path}
	if err := products.persistLocked(); err != nil {
		t.Fatalf("persist product fixture: %v", err)
	}
	accessPath := writeAccessFile(t, `{"admins":["operator"],"workers":[],"users":{"viewer":[]}}`)
	config := testAuthConfig()
	config.allowedUsers = []string{"operator", "viewer"}
	config.access = &accessPolicy{path: accessPath}
	registry, agents := newWorkerRegistry(), newAgentProfileStore()
	mux := newMuxWithStores(newObjectiveStore(products), newWorkflowStore(), agents, products, registry,
		newAgentRunStore(registry, agents))
	server := authHandler(mux, config)
	body := `{"expected_revision":0,"name":"Zenchron","slug":"zenchron","timezone":"UTC","default_product_id":"` + productID + `"}`
	update := func(handler http.Handler, login string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPut, "/api/v1/system/organization", strings.NewReader(body))
		request.RemoteAddr = "203.0.113.10:41000"
		request.Header.Set("Content-Type", "application/json")
		if login != "" {
			session, err := signSession(authUser{Login: login, ExpiresAt: time.Now().Add(time.Hour).Unix()}, config.sessionKey)
			if err != nil {
				t.Fatal(err)
			}
			request.AddCookie(&http.Cookie{Name: authSessionCookie, Value: session})
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}

	if response := update(server, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous organization PUT returned HTTP %d, want unauthorized", response.Code)
	}

	unconfigured := *config
	unconfigured.access = nil
	if response := update(authHandler(mux, &unconfigured), "operator"); response.Code != http.StatusForbidden {
		t.Fatalf("signed-in operator without an access policy returned HTTP %d, want forbidden", response.Code)
	}
	if response := update(server, "viewer"); response.Code != http.StatusForbidden {
		t.Fatalf("configured non-admin returned HTTP %d, want forbidden", response.Code)
	}
	if response := update(server, "operator"); response.Code != http.StatusOK {
		t.Fatalf("configured administrator returned HTTP %d, want success: %s", response.Code, response.Body.String())
	}
}

func TestOrganizationSettingsReadRespectsAuthenticatedProductVisibility(t *testing.T) {
	now := time.Now().UTC()
	visibleID, hiddenID, archivedID := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 32)
	archivedAt := now.Add(-time.Hour)
	products := &productStore{items: map[string]product{
		visibleID: {ID: visibleID, Name: "Visible", RepositoryIDs: []string{}, CreatedAt: now, UpdatedAt: now,
			AccessRepositories: map[string]string{"project-visible": "github.com/acme/visible"}},
		hiddenID: {ID: hiddenID, Name: "Hidden", RepositoryIDs: []string{}, CreatedAt: now, UpdatedAt: now,
			AccessRepositories: map[string]string{"project-hidden": "github.com/acme/hidden"}},
		archivedID: {ID: archivedID, Name: "Archived", RepositoryIDs: []string{}, CreatedAt: now, UpdatedAt: now,
			ArchivedAt: &archivedAt},
	}, organizationSettings: &organizationSettings{Revision: 1, Name: "Acme", Slug: "acme", Timezone: "UTC",
		DefaultProductID: hiddenID, UpdatedAt: now}}
	accessPath := writeAccessFile(t, `{"admins":["operator"],"workers":[],"users":{"viewer":["github.com/acme/visible"]}}`)
	config := testAuthConfig()
	config.allowedUsers = []string{"operator", "viewer"}
	config.access = &accessPolicy{path: accessPath}
	registry, agents := newWorkerRegistry(), newAgentProfileStore()
	mux := newMuxWithStores(newObjectiveStore(products), newWorkflowStore(), agents, products, registry,
		newAgentRunStore(registry, agents))
	request := func(handler http.Handler, login string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/organization", nil)
		req.RemoteAddr = "203.0.113.10:41000"
		if login != "" {
			session, err := signSession(authUser{Login: login, ExpiresAt: time.Now().Add(time.Hour).Unix()}, config.sessionKey)
			if err != nil {
				t.Fatal(err)
			}
			req.AddCookie(&http.Cookie{Name: authSessionCookie, Value: session})
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	decode := func(response *httptest.ResponseRecorder) organizationSettingsResponse {
		t.Helper()
		var result organizationSettingsResponse
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			t.Fatalf("decode organization response (HTTP %d): %v", response.Code, err)
		}
		return result
	}

	server := authHandler(mux, config)
	if response := request(server, ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous organization GET returned HTTP %d, want unauthorized", response.Code)
	}
	unconfigured := *config
	unconfigured.access = nil
	response := request(authHandler(mux, &unconfigured), "operator")
	if response.Code != http.StatusOK {
		t.Fatalf("unconfigured signed-in organization GET returned HTTP %d", response.Code)
	}
	if result := decode(response); result.CanEdit || result.Settings == nil || result.Settings.DefaultProductID != hiddenID ||
		len(result.Products) != 2 {
		t.Fatalf("unconfigured read = %#v; want read-only access to active products", result)
	}
	response = request(server, "viewer")
	if response.Code != http.StatusOK {
		t.Fatalf("configured non-admin organization GET returned HTTP %d", response.Code)
	}
	if result := decode(response); result.CanEdit || result.Settings == nil || result.Settings.DefaultProductID != "" ||
		len(result.Products) != 1 || result.Products[0].ID != visibleID {
		t.Fatalf("non-admin read = %#v; want only visible products and a redacted default", result)
	}
	response = request(server, "operator")
	if response.Code != http.StatusOK {
		t.Fatalf("configured admin organization GET returned HTTP %d", response.Code)
	}
	if result := decode(response); !result.CanEdit || result.Settings == nil || result.Settings.DefaultProductID != hiddenID ||
		len(result.Products) != 2 {
		t.Fatalf("admin read = %#v; want both active products and the default reference", result)
	}

	products.organizationSettings.DefaultProductID = archivedID
	for _, login := range []string{"viewer", "operator"} {
		response = request(server, login)
		if response.Code != http.StatusOK {
			t.Fatalf("%s archived-product GET returned HTTP %d", login, response.Code)
		}
		result := decode(response)
		wantProducts := 1
		if login == "operator" {
			wantProducts = 2
		}
		if result.Settings == nil || result.Settings.DefaultProductID != "" || len(result.Products) != wantProducts {
			t.Fatalf("%s archived-product read = %#v; want redacted default and no archived product", login, result)
		}
	}
}

func TestOrganizationSettingsReadRedactsInaccessibleDefaultProduct(t *testing.T) {
	now := time.Now().UTC()
	accessibleID, hiddenID := strings.Repeat("d", 32), strings.Repeat("e", 32)
	store := &productStore{items: map[string]product{
		accessibleID: {ID: accessibleID, Name: "Visible", RepositoryIDs: []string{}, CreatedAt: now, UpdatedAt: now,
			AccessRepositories: map[string]string{"project-visible": "github.com/acme/visible"}},
		hiddenID: {ID: hiddenID, Name: "Hidden", RepositoryIDs: []string{}, CreatedAt: now, UpdatedAt: now,
			AccessRepositories: map[string]string{"project-hidden": "github.com/acme/hidden"}},
	}, organizationSettings: &organizationSettings{Revision: 1, Name: "Acme", Slug: "acme", Timezone: "UTC",
		DefaultProductID: hiddenID, UpdatedAt: now}}
	request := withRequestAccess(jsonRequest(http.MethodGet, "/api/v1/system/organization", nil),
		requestAccess{enforced: true, user: "viewer", repositories: []string{"github.com/acme/visible"}, policy: &accessFile{}})
	response := httptest.NewRecorder()
	store.organization(response, request)
	var result organizationSettingsResponse
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil || response.Code != http.StatusOK || result.CanEdit ||
		result.Settings == nil || result.Settings.DefaultProductID != "" || len(result.Products) != 1 ||
		result.Products[0].ID != accessibleID || result.Products[0].Name != "Visible" {
		t.Fatalf("organization read leaked inaccessible product: %#v, decode error = %v, HTTP %d", result, err, response.Code)
	}
}

func TestOrganizationSettingsConcurrentUpdatesUseRevisionConflict(t *testing.T) {
	productID := strings.Repeat("f", 32)
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "products.json")
	store := &productStore{items: map[string]product{productID: {ID: productID, Name: "Core", RepositoryIDs: []string{},
		CreatedAt: now, UpdatedAt: now}}, path: path}
	if err := store.persistLocked(); err != nil {
		t.Fatalf("persist product fixture: %v", err)
	}
	body := `{"expected_revision":0,"name":"Zenchron","slug":"zenchron","timezone":"UTC","default_product_id":"` + productID + `"}`
	admin := requestAccess{enforced: true, user: "operator", admin: true, policy: &accessFile{Admins: []string{"operator"}}}
	start := make(chan struct{})
	statuses := make(chan int, 2)
	var updates sync.WaitGroup
	for range 2 {
		updates.Add(1)
		go func() {
			defer updates.Done()
			<-start
			statuses <- updateOrganizationRequest(store, admin, body).Code
		}()
	}
	close(start)
	updates.Wait()
	close(statuses)
	var saved, conflicted int
	for status := range statuses {
		switch status {
		case http.StatusOK:
			saved++
		case http.StatusConflict:
			conflicted++
		}
	}
	if saved != 1 || conflicted != 1 || store.organizationSettings == nil || store.organizationSettings.Revision != 1 {
		t.Fatalf("concurrent updates produced %d saves, %d conflicts, settings %#v", saved, conflicted, store.organizationSettings)
	}
	if _, err := openProductStore(path); err != nil {
		t.Fatalf("concurrent update left invalid persisted state: %v", err)
	}
}

func TestOrganizationSettingsRejectInvalidUpdatesWithoutMutation(t *testing.T) {
	productID := strings.Repeat("b", 32)
	now := time.Now().UTC()
	current := &organizationSettings{Revision: 1, Name: "Existing", Slug: "existing", Timezone: "UTC",
		DefaultProductID: productID, UpdatedAt: now}
	store := &productStore{items: map[string]product{productID: {ID: productID, Name: "Core", RepositoryIDs: []string{}, CreatedAt: now, UpdatedAt: now}},
		organizationSettings: current, path: filepath.Join(t.TempDir(), "missing", "products.json")}
	admin := requestAccess{enforced: true, admin: true, policy: &accessFile{Admins: []string{"operator"}}}

	for _, body := range []string{
		`{"expected_revision":1,"name":" ","slug":"changed","timezone":"UTC","default_product_id":"` + productID + `"}`,
		`{"expected_revision":1,"name":"` + strings.Repeat("a", 101) + `","slug":"changed","timezone":"UTC","default_product_id":"` + productID + `"}`,
		`{"expected_revision":1,"name":"Changed","slug":"bad slug","timezone":"UTC","default_product_id":"` + productID + `"}`,
		`{"expected_revision":1,"name":"Changed","slug":"changed","timezone":"Mars/Olympus","default_product_id":"` + productID + `"}`,
		`{"expected_revision":1,"name":"Changed","slug":"changed","timezone":"Local","default_product_id":"` + productID + `"}`,
		`{"expected_revision":1,"name":"Changed","slug":"changed","timezone":"UTC","default_product_id":"` + strings.Repeat("c", 32) + `"}`,
		`{"expected_revision":1,"name":"Changed","slug":"changed","timezone":"UTC","default_product_id":"` + productID + `"}`,
	} {
		response := updateOrganizationRequest(store, admin, body)
		if response.Code == http.StatusOK || store.organizationSettings != current || current.Name != "Existing" || current.Revision != 1 {
			t.Fatalf("invalid or unpersistable update returned HTTP %d and state %#v", response.Code, store.organizationSettings)
		}
	}
	store.path = ""
	body := `{"expected_revision":1,"name":"Changed","slug":"changed","timezone":"UTC","default_product_id":"` +
		productID + `"}`
	response := updateOrganizationRequest(store, admin, body)
	if response.Code != http.StatusInternalServerError || store.organizationSettings != current ||
		current.Name != "Existing" || current.Revision != 1 {
		t.Fatalf("update without a persistence path returned HTTP %d and left state %#v",
			response.Code, store.organizationSettings)
	}
}

func TestOrganizationSettingsRejectInvalidTimezoneWithWritableStore(t *testing.T) {
	productID := strings.Repeat("a", 32)
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "products.json")
	store := &productStore{items: map[string]product{productID: {ID: productID, Name: "Core", RepositoryIDs: []string{},
		CreatedAt: now, UpdatedAt: now}}, path: path}
	if err := store.persistLocked(); err != nil {
		t.Fatal(err)
	}
	admin := requestAccess{enforced: true, user: "operator", admin: true, policy: &accessFile{Admins: []string{"operator"}}}
	body := `{"expected_revision":0,"name":"Existing","slug":"existing","timezone":"UTC","default_product_id":"` + productID + `"}`
	if response := updateOrganizationRequest(store, admin, body); response.Code != http.StatusOK {
		t.Fatalf("seed settings: HTTP %d: %s", response.Code, response.Body.String())
	}
	before := *store.organizationSettings
	settingsPath := organizationSettingsPath(path)
	snapshot, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		field string
	}{
		{"omitted", ""},
		{"empty", `"timezone":"",`},
		{"null", `"timezone":null,`},
		{"local", `"timezone":"Local",`},
		{"invalid", `"timezone":"Mars/Olympus",`},
		{"oversized", `"timezone":"` + strings.Repeat("a", 101) + `",`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"expected_revision":1,"name":"Changed","slug":"changed",` + tc.field +
				`"default_product_id":"` + productID + `"}`
			response := updateOrganizationRequest(store, admin, body)
			if response.Code != http.StatusBadRequest || response.Body.String() != "timezone must be a valid IANA timezone\n" {
				t.Fatalf("invalid timezone returned HTTP %d: %s", response.Code, response.Body.String())
			}
			if store.organizationSettings == nil || *store.organizationSettings != before {
				t.Fatalf("invalid timezone changed in-memory settings: %#v", store.organizationSettings)
			}
			after, err := os.ReadFile(settingsPath)
			if err != nil || string(after) != string(snapshot) {
				t.Fatalf("invalid timezone changed persisted settings: %v", err)
			}
		})
	}
}

func TestOrganizationSettingsTimezoneReload(t *testing.T) {
	productID := strings.Repeat("b", 32)
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "products.json")
	store := &productStore{items: map[string]product{productID: {ID: productID, Name: "Core", RepositoryIDs: []string{},
		CreatedAt: now, UpdatedAt: now}}, path: path}
	if err := store.persistLocked(); err != nil {
		t.Fatal(err)
	}
	settingsPath := organizationSettingsPath(path)
	for _, tc := range []struct {
		name string
		zone string
		want string
	}{
		{"UTC", "UTC", "UTC"},
		{"IANA", "Europe/Bucharest", "Europe/Bucharest"},
		{"legacy empty", "", "UTC"},
		{"local", "Local", ""},
		{"invalid", "Mars/Olympus", ""},
		{"oversized", strings.Repeat("a", 101), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := organizationSettings{Revision: 1, Name: "Existing", Slug: "existing", Timezone: tc.zone,
				DefaultProductID: productID, UpdatedAt: now}
			if err := writeStateFile(settingsPath, organizationSettingsState{Version: stateFileVersion, Settings: &settings}); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(settingsPath)
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := openProductStore(path)
			if tc.want == "" {
				if err == nil {
					t.Fatal("invalid persisted timezone was accepted")
				}
			} else {
				settings.Timezone = tc.want
				if err != nil || reopened.organizationSettings == nil || *reopened.organizationSettings != settings {
					t.Fatalf("unexpected reloaded settings: %#v, error %v", reopened, err)
				}
			}
			after, err := os.ReadFile(settingsPath)
			if err != nil || string(after) != string(before) {
				t.Fatalf("reload changed persisted settings: %v", err)
			}
		})
	}
}

func updateOrganizationRequest(store *productStore, access requestAccess, body string) *httptest.ResponseRecorder {
	request := jsonRequest(http.MethodPut, "/api/v1/system/organization", strings.NewReader(body))
	request = withRequestAccess(request, access)
	response := httptest.NewRecorder()
	store.updateOrganization(response, request)
	return response
}
