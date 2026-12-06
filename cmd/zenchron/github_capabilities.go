package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Capability states (#720): verified means GitHub reported the permission granted, unavailable means GitHub reported
// it missing or too low, and unknown means it could not be read.
const (
	capabilityVerified    = "verified"
	capabilityUnavailable = "unavailable"
	capabilityUnknown     = "unknown"
)

// installationCacheTTL bounds how long an installation's reported permissions are reused before GitHub is asked again.
const installationCacheTTL = 5 * time.Minute

// gitHubCapabilityNeed is one thing Zenchron does on GitHub and the least App permission it needs.
type gitHubCapabilityNeed struct {
	Key, Label, Permission, Level string
	// Dispatch marks capabilities governed delivery needs; a verified-missing one refuses plan approval.
	Dispatch bool
}

var gitHubCapabilityNeeds = []gitHubCapabilityNeed{
	{"repository_access", "Repository access", "contents", "read", true},
	{"publication", "Repository publication and merge", "contents", "write", true},
	{"issues", "Issue synchronization", "issues", "write", false},
	{"pull_requests", "Pull request management", "pull_requests", "write", true},
	{"checks", "CI verification", "checks", "read", true},
	{"statuses", "Commit status verification", "statuses", "read", true},
	{"workflows", "Workflow file modification (only when a change edits .github/workflows)", "workflows", "write", false},
}

type gitHubCapability struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Permission string `json:"permission"`
	Required   string `json:"required"`
	Granted    string `json:"granted,omitempty"`
	State      string `json:"state"`
	Detail     string `json:"detail"`
}

type gitHubCapabilityReport struct {
	AuthMethod          string             `json:"auth_method"`
	RepositorySelection string             `json:"repository_selection,omitempty"`
	SettingsURL         string             `json:"settings_url,omitempty"`
	CheckedAt           time.Time          `json:"checked_at"`
	Capabilities        []gitHubCapability `json:"capabilities"`
}

// gitHubInstallation is what GitHub reports about the App installation; it carries no token.
type gitHubInstallation struct {
	Permissions         map[string]string `json:"permissions"`
	RepositorySelection string            `json:"repository_selection"`
	HTMLURL             string            `json:"html_url"`
}

// installation reads the installation's accepted permissions with the App's JWT, cached for installationCacheTTL.
func (auth *gitHubAppAuth) installation(ctx context.Context, client gitHubClient) (gitHubInstallation, error) {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if auth.installationRead.After(time.Now().Add(-installationCacheTTL)) {
		return auth.installationInfo, nil
	}
	if !auth.configured() || !validGitHubID(auth.appID) || !validGitHubID(auth.installationID) {
		return gitHubInstallation{}, fmt.Errorf("the GitHub App is not fully configured")
	}
	if auth.privateKey == nil {
		key, err := loadGitHubAppPrivateKey(auth.privateKeyPath)
		if err != nil {
			return gitHubInstallation{}, err
		}
		auth.privateKey = key
	}
	jwt, err := auth.jwt(time.Now())
	if err != nil {
		return gitHubInstallation{}, err
	}
	body, err := client.requestBytesWithToken(ctx, http.MethodGet, "/app/installations/"+auth.installationID,
		"application/vnd.github+json", nil, nil, jwt)
	if err != nil {
		return gitHubInstallation{}, fmt.Errorf("read the GitHub App installation: %w", err)
	}
	var installation gitHubInstallation
	if err := json.Unmarshal(body, &installation); err != nil || installation.Permissions == nil {
		return gitHubInstallation{}, fmt.Errorf("GitHub returned an unreadable installation")
	}
	if !strings.HasPrefix(installation.HTMLURL, "https://github.com/") {
		installation.HTMLURL = ""
	}
	auth.installationInfo, auth.installationRead = installation, time.Now()
	return installation, nil
}

// capabilities reports, per capability, whether the configured credential grants it.
func (client gitHubClient) capabilities(ctx context.Context) gitHubCapabilityReport {
	report := gitHubCapabilityReport{AuthMethod: client.authenticationMethod(), CheckedAt: time.Now().UTC()}
	var installation gitHubInstallation
	reason := ""
	switch report.AuthMethod {
	case gitHubAuthMethodMissing:
		reason = "No GitHub credential is configured, so no GitHub permission can be used or checked."
	case gitHubAuthMethodPersonalToken:
		reason = "A personal access token is configured; its permissions cannot be read. Grant this permission to the token."
	default:
		var err error
		if installation, err = client.appAuth.installation(ctx, client); err != nil {
			reason = "GitHub could not report the App's permissions (" + gitHubFailureDetail(err) + "); try again later."
		}
		report.RepositorySelection, report.SettingsURL = installation.RepositorySelection, installation.HTMLURL
	}
	for _, need := range gitHubCapabilityNeeds {
		capability := gitHubCapability{Key: need.Key, Label: need.Label, Permission: need.Permission, Required: need.Level,
			State: capabilityUnknown, Detail: reason}
		if reason == "" {
			capability.Granted = installation.Permissions[need.Permission]
			capability.State, capability.Detail = capabilityVerified, "Granted: "+permissionName(need.Permission)+" "+capability.Granted+"."
			if !permissionCovers(capability.Granted, need.Level) {
				capability.State = capabilityUnavailable
				capability.Detail = fmt.Sprintf("The GitHub App has %s to %s. Grant %s: %s in the App's settings, then accept "+
					"the updated permissions on the installation.", cmpOrNone(capability.Granted), permissionName(need.Permission),
					permissionName(need.Permission), levelName(need.Level))
			}
		}
		report.Capabilities = append(report.Capabilities, capability)
	}
	return report
}

// dispatchPreflight returns why governed delivery cannot be dispatched: every capability it needs that GitHub
// verifiably does not grant. Unknown capabilities do not refuse; they fail later with GitHub's own answer.
func (client gitHubClient) dispatchPreflight(ctx context.Context) string {
	if client.authenticationMethod() != gitHubAuthMethodApp {
		return ""
	}
	report := client.capabilities(ctx)
	var missing []string
	for index, capability := range report.Capabilities {
		if gitHubCapabilityNeeds[index].Dispatch && capability.State == capabilityUnavailable {
			missing = append(missing, capability.Label+" needs "+permissionName(capability.Permission)+": "+levelName(capability.Required))
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "the GitHub App lacks permissions this delivery needs: " + strings.Join(missing, "; ") +
		". Grant them in the App's settings and accept them on the installation" + cmpSuffix(report.SettingsURL) + ", then retry"
}

func (registry *workerRegistry) gitHubCapabilities(w http.ResponseWriter, r *http.Request) {
	if !localOrAuthorizedClient(r) {
		http.Error(w, "GitHub capabilities are shown only to a local or signed-in operator", http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, registry.github.capabilities(r.Context()))
}

func permissionCovers(granted, required string) bool {
	order := []string{"read", "write", "admin"}
	have, need := slices.Index(order, granted), slices.Index(order, required)
	return have >= 0 && need >= 0 && have >= need
}

func permissionName(permission string) string {
	return map[string]string{"contents": "Contents", "issues": "Issues", "pull_requests": "Pull requests",
		"checks": "Checks", "statuses": "Commit statuses", "workflows": "Workflows"}[permission]
}

func levelName(level string) string {
	return map[string]string{"read": "Read-only", "write": "Read and write"}[level]
}

func cmpOrNone(granted string) string {
	if granted == "" {
		return "no access"
	}
	return granted + " access"
}

func cmpSuffix(url string) string {
	if url == "" {
		return ""
	}
	return " (" + url + ")"
}
