package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const organizationSettingsFileName = "organization-settings.json"

type organizationSettingsState struct {
	Version  int                   `json:"version"`
	Settings *organizationSettings `json:"settings"`
}

func organizationSettingsPath(productsPath string) string {
	if productsPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(productsPath), organizationSettingsFileName)
}

type organizationSettings struct {
	Revision         int       `json:"revision"`
	Name             string    `json:"name"`
	Slug             string    `json:"slug"`
	Timezone         string    `json:"timezone"`
	DefaultProductID string    `json:"default_product_id"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type organizationSettingsResponse struct {
	Settings *organizationSettings       `json:"settings"`
	CanEdit  bool                        `json:"can_edit"`
	Products []organizationProductOption `json:"products"`
}

type organizationProductOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var organizationSlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func validOrganizationTimezone(zone string) bool {
	if zone == "" || zone == "Local" || len(zone) > 100 {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}

func validStoredOrganizationSettings(settings organizationSettings, products map[string]product) bool {
	if settings.Revision < 1 || strings.TrimSpace(settings.Name) == "" || len(settings.Name) > 100 ||
		!organizationSlugPattern.MatchString(settings.Slug) || settings.UpdatedAt.IsZero() {
		return false
	}
	if !validOrganizationTimezone(settings.Timezone) {
		return false
	}
	_, exists := products[settings.DefaultProductID]
	return exists
}

func (store *productStore) persistOrganizationSettingsLocked() error {
	path := organizationSettingsPath(store.path)
	if path == "" {
		return fmt.Errorf("organization settings path is not configured")
	}
	return writeStateFile(path, organizationSettingsState{Version: stateFileVersion, Settings: store.organizationSettings})
}

func (store *productStore) organization(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	store.mu.RLock()
	settings := store.organizationSettings
	if settings != nil {
		copy := *settings
		settings = &copy
		if !access.admin {
			if item, ok := store.items[settings.DefaultProductID]; !ok || item.ArchivedAt != nil || !item.visible(access) {
				settings.DefaultProductID = ""
			}
		} else if item, ok := store.items[settings.DefaultProductID]; !ok || item.ArchivedAt != nil {
			settings.DefaultProductID = ""
		}
	}
	products := make([]organizationProductOption, 0, len(store.items))
	for _, item := range store.items {
		if item.ArchivedAt == nil && item.visible(access) {
			products = append(products, organizationProductOption{ID: item.ID, Name: item.Name})
		}
	}
	store.mu.RUnlock()
	sort.Slice(products, func(i, j int) bool { return products[i].Name < products[j].Name })
	writeJSON(w, http.StatusOK, organizationSettingsResponse{Settings: settings,
		CanEdit: access.policy != nil && access.admin, Products: products})
}

func (store *productStore) updateOrganization(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	if access.policy == nil || !access.admin {
		http.Error(w, "configured administrator access is required", http.StatusForbidden)
		return
	}
	var input struct {
		ExpectedRevision int    `json:"expected_revision"`
		Name             string `json:"name"`
		Slug             string `json:"slug"`
		Timezone         string `json:"timezone"`
		DefaultProductID string `json:"default_product_id"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.ExpectedRevision < 0 || input.Name == "" || len(input.Name) > 100 ||
		!organizationSlugPattern.MatchString(input.Slug) {
		http.Error(w, "organization name or slug is invalid", http.StatusBadRequest)
		return
	}
	if !validOrganizationTimezone(input.Timezone) {
		http.Error(w, "timezone must be a valid IANA timezone", http.StatusBadRequest)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	currentRevision := 0
	if store.organizationSettings != nil {
		currentRevision = store.organizationSettings.Revision
	}
	if input.ExpectedRevision != currentRevision {
		http.Error(w, fmt.Sprintf("organization settings changed; reload revision %d", currentRevision), http.StatusConflict)
		return
	}
	item, exists := store.items[input.DefaultProductID]
	if !exists || item.ArchivedAt != nil || !item.visible(access) {
		http.Error(w, "default product must be an existing accessible product", http.StatusBadRequest)
		return
	}
	updated := &organizationSettings{Revision: currentRevision + 1, Name: input.Name, Slug: input.Slug,
		Timezone: input.Timezone, DefaultProductID: input.DefaultProductID, UpdatedAt: time.Now().UTC()}
	previous := store.organizationSettings
	store.organizationSettings = updated
	if err := store.persistOrganizationSettingsLocked(); err != nil {
		store.organizationSettings = previous
		http.Error(w, "could not persist organization settings", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
