package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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

// installationCacheTTL bounds how long an installation's reported permissions are reused before GitHub is asked again;
// a failed read is remembered for installationFailureTTL so an outage does not slow every approval.
const (
	installationCacheTTL   = 5 * time.Minute
	installationFailureTTL = 30 * time.Second
)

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
	Key string `json:"key"`
	// dispatch marks a capability governed delivery needs; it is not part of the report.
	dispatch bool

	Label      string `json:"label"`
	Permission string `json:"permission"`
	Required   string `json:"required"`
	Granted    string `json:"granted,omitempty"`
	State      string `json:"state"`
	Detail     string `json:"detail"`
}

// gitHubCapabilityReport keeps the engineering identity's fields at the top level, as before identities existed, and
// adds one entry per control-plane identity.
type gitHubCapabilityReport struct {
	AuthMethod          string                 `json:"auth_method"`
	RepositorySelection string                 `json:"repository_selection,omitempty"`
	SettingsURL         string                 `json:"settings_url,omitempty"`
	CheckedAt           time.Time              `json:"checked_at"`
	Capabilities        []gitHubCapability     `json:"capabilities"`
	Identities          []gitHubIdentityReport `json:"identities,omitempty"`
}

// gitHubInstallation is what GitHub reports about the App installation; it carries no token.
type gitHubInstallation struct {
	Permissions         map[string]string `json:"permissions"`
	RepositorySelection string            `json:"repository_selection"`
	HTMLURL             string            `json:"html_url"`
}

// installation reads the installation's accepted permissions with the App's JWT, cached for installationCacheTTL.
// ponytail: holds auth.mu across the request, as token minting does, so a slow GitHub delays a token mint by up to the
// client timeout; mint the JWT under the lock and read without it if that ever matters.
func (auth *gitHubAppAuth) installation(ctx context.Context, client gitHubClient) (gitHubInstallation, error) {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if auth.installationRead.After(time.Now().Add(-installationCacheTTL)) {
		return auth.installationInfo, nil
	}
	if auth.installationFailure != nil && auth.installationFailed.After(time.Now().Add(-installationFailureTTL)) {
		return gitHubInstallation{}, auth.installationFailure
	}
	installation, err := auth.readInstallation(ctx, client)
	if err != nil {
		auth.installationFailure, auth.installationFailed = err, time.Now()
		return gitHubInstallation{}, err
	}
	auth.installationInfo, auth.installationRead, auth.installationFailure = installation, time.Now(), nil
	return installation, nil
}

// readInstallation performs the read; the caller holds auth.mu.
func (auth *gitHubAppAuth) readInstallation(ctx context.Context, client gitHubClient) (gitHubInstallation, error) {
	if !auth.configured() || !validGitHubID(auth.appID) || !validGitHubID(auth.installationID) {
		return gitHubInstallation{}, fmt.Errorf("the GitHub App is not fully configured")
	}
	jwt, err := auth.signedJWT()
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
	return installation, nil
}

// capabilities reports, per engineering capability, whether the configured credential grants it.
func (client gitHubClient) capabilities(ctx context.Context) gitHubCapabilityReport {
	return client.capabilityReport(ctx, gitHubCapabilityNeeds)
}

// capabilityReport reports, per need, whether the configured credential grants it.
func (client gitHubClient) capabilityReport(ctx context.Context, needs []gitHubCapabilityNeed) gitHubCapabilityReport {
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
	for _, need := range needs {
		capability := gitHubCapability{Key: need.Key, dispatch: need.Dispatch, Label: need.Label, Permission: need.Permission,
			Required: need.Level, State: capabilityUnknown, Detail: reason}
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
	return client.preflight(ctx, gitHubCapabilityNeeds)
}

// dispatchPreflight checks engineering's delivery needs and the merge capability of the identity merges are bound to.
// A configured integration identity must verifiably grant every merge need, since it never falls back; engineering's
// Contents write then only served merges and is not required.
func (registry *workerRegistry) dispatchPreflight(ctx context.Context) string {
	merges := registry.bindingFor(gitHubRoleIntegration)
	if merges.legacy() {
		return registry.github.dispatchPreflight(ctx)
	}
	var problems []string
	engineering := slices.DeleteFunc(slices.Clone(gitHubCapabilityNeeds), func(need gitHubCapabilityNeed) bool {
		return need.Key == "publication"
	})
	if missing := registry.github.preflight(ctx, engineering); missing != "" {
		problems = append(problems, missing)
	}
	report := merges.client.capabilityReport(ctx, gitHubRoleNeeds[gitHubRoleIntegration])
	var unconfirmed []string
	for _, capability := range report.Capabilities {
		if capability.State != capabilityVerified {
			unconfirmed = append(unconfirmed, capability.Label+" needs "+permissionName(capability.Permission)+": "+
				levelName(capability.Required))
		}
	}
	if len(unconfirmed) > 0 {
		problems = append(problems, "the integration GitHub App cannot be confirmed to grant what merges need: "+
			strings.Join(unconfirmed, "; ")+". Check its installation"+cmpSuffix(report.SettingsURL)+
			" on the Integrations page, then retry")
	}
	return strings.Join(problems, "; ")
}

// preflight reports every dispatch need GitHub verifiably does not grant this App, or "" when there is none.
func (client gitHubClient) preflight(ctx context.Context, needs []gitHubCapabilityNeed) string {
	if client.authenticationMethod() != gitHubAuthMethodApp {
		return ""
	}
	report := client.capabilityReport(ctx, needs)
	var missing []string
	for _, capability := range report.Capabilities {
		if capability.dispatch && capability.State == capabilityUnavailable {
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
	report := registry.github.capabilities(r.Context())
	report.Identities = registry.gitHubIdentities(r.Context(), report)
	writeJSON(w, http.StatusOK, report)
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

// maxInstallationRepositoryPages bounds the repository listing at 1,000 repositories, 100 per page.
// ponytail: a larger installation is reported as not fully listed and project reachability is not checked; page
// further or look repositories up one by one if an installation ever reaches more.
const maxInstallationRepositoryPages = 10

var errGitHubAppKeyMismatch = errors.New("the private key belongs to a different GitHub App than the configured App ID")

// gitHubRoleNeeds is each identity's least-privilege needs. Engineering's are the existing capabilities; review and
// integration need every listed permission, so any one missing makes the identity unavailable.
var gitHubRoleNeeds = map[gitHubRole][]gitHubCapabilityNeed{
	gitHubRoleEngineering: gitHubCapabilityNeeds,
	gitHubRoleReview: {
		{"repository_access", "Repository access", "contents", "read", true},
		{"pull_request_reviews", "Pull request reviews", "pull_requests", "write", true},
		{"issues", "Issue and comment reads", "issues", "read", true},
		{"assurance_checks", "Assurance check runs", "checks", "write", true},
		{"statuses", "Commit status verification", "statuses", "read", true},
	},
	gitHubRoleIntegration: {
		{"merge", "Repository merge", "contents", "write", true},
		{"pull_requests", "Pull request merge", "pull_requests", "write", true},
		{"checks", "CI verification", "checks", "read", true},
		{"statuses", "Commit status verification", "statuses", "read", true},
	},
}

// gitHubAppIdentity is who an App is on GitHub and which repositories its installation reaches; it carries no token.
type gitHubAppIdentity struct {
	Slug                 string
	Repositories         []string
	RepositoriesComplete bool
}

// actorLogin is the account GitHub attributes this App's installation-token writes to.
func (identity gitHubAppIdentity) actorLogin() string {
	return identity.Slug + "[bot]"
}

// gitHubIdentityReport is one control-plane identity's readiness. State is available, unavailable, unknown (engineering
// only, as for its capabilities) or unconfigured. It carries no token, JWT, key path or GitHub response body.
type gitHubIdentityReport struct {
	Role                 gitHubRole         `json:"role"`
	State                string             `json:"state"`
	AuthMethod           string             `json:"auth_method"`
	ActorLogin           string             `json:"actor_login,omitempty"`
	InstallationID       string             `json:"installation_id,omitempty"`
	RepositorySelection  string             `json:"repository_selection,omitempty"`
	SettingsURL          string             `json:"settings_url,omitempty"`
	Repositories         []string           `json:"repositories"`
	RepositoriesComplete bool               `json:"repositories_complete"`
	UnreachableProjects  []string           `json:"unreachable_projects"`
	Capabilities         []gitHubCapability `json:"capabilities"`
	Failures             []string           `json:"failures"`
	Fix                  string             `json:"fix,omitempty"`
	ConfigureCommand     string             `json:"configure_command"`
}

// identity reads the App's identity and reachable repositories, cached like the installation. It is the one owner of an
// App's actor login: reports, review publication and self-feedback refusal all read it here.
func (auth *gitHubAppAuth) identity(ctx context.Context, client gitHubClient) (gitHubAppIdentity, error) {
	auth.identityMu.Lock()
	defer auth.identityMu.Unlock()
	if auth.identityRead.After(time.Now().Add(-installationCacheTTL)) {
		return auth.identityInfo, nil
	}
	if auth.identityFailure != nil && auth.identityFailed.After(time.Now().Add(-installationFailureTTL)) {
		return gitHubAppIdentity{}, auth.identityFailure
	}
	identity, err := auth.readIdentity(ctx, client)
	if err != nil {
		auth.identityFailure, auth.identityFailed = err, time.Now()
		return gitHubAppIdentity{}, err
	}
	auth.identityInfo, auth.identityRead, auth.identityFailure = identity, time.Now(), nil
	return identity, nil
}

// readIdentity reads GET /app with the JWT, checks it is the configured App, then lists the installation's
// repositories with an installation token.
func (auth *gitHubAppAuth) readIdentity(ctx context.Context, client gitHubClient) (gitHubAppIdentity, error) {
	auth.mu.Lock()
	jwt, err := auth.signedJWT()
	auth.mu.Unlock()
	if err != nil {
		return gitHubAppIdentity{}, err
	}
	body, err := client.requestBytesWithToken(ctx, http.MethodGet, "/app", "application/vnd.github+json", nil, nil, jwt)
	if err != nil {
		return gitHubAppIdentity{}, fmt.Errorf("read the GitHub App: %w", err)
	}
	var app struct {
		ID   json.Number `json:"id"`
		Slug string      `json:"slug"`
	}
	if err := json.Unmarshal(body, &app); err != nil || app.Slug == "" {
		return gitHubAppIdentity{}, fmt.Errorf("GitHub returned an unreadable App")
	}
	if canonicalGitHubID(app.ID.String()) != canonicalGitHubID(auth.appID) {
		return gitHubAppIdentity{}, errGitHubAppKeyMismatch
	}
	identity := gitHubAppIdentity{Slug: app.Slug, Repositories: []string{}}
	for page := 1; page <= maxInstallationRepositoryPages; page++ {
		query := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		body, err := client.requestBytes(ctx, http.MethodGet, "/installation/repositories", "application/vnd.github+json", query, nil)
		if err != nil {
			return gitHubAppIdentity{}, fmt.Errorf("list the installation's repositories: %w", err)
		}
		var listing struct {
			TotalCount   int `json:"total_count"`
			Repositories []struct {
				FullName string `json:"full_name"`
			} `json:"repositories"`
		}
		if err := json.Unmarshal(body, &listing); err != nil {
			return gitHubAppIdentity{}, fmt.Errorf("GitHub returned an unreadable repository list")
		}
		for _, repository := range listing.Repositories {
			identity.Repositories = append(identity.Repositories, "github.com/"+repository.FullName)
		}
		if len(listing.Repositories) < 100 || len(identity.Repositories) >= listing.TotalCount {
			identity.RepositoriesComplete = true
			break
		}
	}
	return identity, nil
}

// gitHubIdentities reports every control-plane identity; engineering reuses the top-level report.
func (registry *workerRegistry) gitHubIdentities(ctx context.Context, engineering gitHubCapabilityReport) []gitHubIdentityReport {
	remotes := registry.gitHubProjectRemotes()
	identities := make([]gitHubIdentityReport, 0, len(gitHubRoles))
	for _, role := range gitHubRoles {
		client, capabilities := registry.gitHubFor(role), engineering
		if role != gitHubRoleEngineering {
			capabilities = client.capabilityReport(ctx, gitHubRoleNeeds[role])
		}
		identities = append(identities, client.identityReport(ctx, role, capabilities, remotes))
	}
	return identities
}

func (registry *workerRegistry) gitHubFor(role gitHubRole) gitHubClient {
	switch role {
	case gitHubRoleReview:
		return registry.githubReview
	case gitHubRoleIntegration:
		return registry.githubIntegration
	}
	return registry.github
}

// gitHubProjectRemotes lists the registered projects' GitHub repositories, sorted and unique.
func (registry *workerRegistry) gitHubProjectRemotes() []string {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	var remotes []string
	for _, project := range registry.projects {
		if _, _, ok := githubRepositoryParts(project.GitRemote); ok {
			remotes = append(remotes, project.GitRemote)
		}
	}
	slices.Sort(remotes)
	return slices.Compact(remotes)
}

func (client gitHubClient) identityReport(
	ctx context.Context, role gitHubRole, capabilities gitHubCapabilityReport, remotes []string,
) gitHubIdentityReport {
	report := gitHubIdentityReport{Role: role, AuthMethod: capabilities.AuthMethod, RepositorySelection: capabilities.RepositorySelection,
		SettingsURL: capabilities.SettingsURL, Capabilities: capabilities.Capabilities, Repositories: []string{},
		UnreachableProjects: []string{}, Failures: []string{}}
	var grants []string
	for index, capability := range report.Capabilities {
		if capability.State == capabilityUnavailable {
			grants = append(grants, permissionName(capability.Permission)+": "+levelName(capability.Required))
		}
		// Review and integration fail closed: what GitHub cannot confirm is not available.
		if role != gitHubRoleEngineering && capability.State == capabilityUnknown {
			report.Capabilities[index].State = capabilityUnavailable
		}
	}
	if report.AuthMethod == gitHubAuthMethodApp {
		report.InstallationID = client.appAuth.installationID
		report.readIdentity(ctx, client, remotes)
	}
	report.State = report.readiness()
	report.Fix = report.fix(grants)
	report.ConfigureCommand = "zenchron-engineering auth github-app configure --role " + string(role) +
		" --app-id ID --installation-id ID --private-key FILE"
	return report
}

func (report *gitHubIdentityReport) readIdentity(ctx context.Context, client gitHubClient, remotes []string) {
	identity, err := client.appAuth.identity(ctx, client)
	if err != nil {
		report.Failures = append(report.Failures, "GitHub could not confirm this App or its repositories: "+identityFailureDetail(err)+".")
		return
	}
	report.ActorLogin, report.Repositories, report.RepositoriesComplete = identity.actorLogin(), identity.Repositories, identity.RepositoriesComplete
	if !identity.RepositoriesComplete {
		return
	}
	for _, remote := range remotes {
		if !slices.ContainsFunc(identity.Repositories, func(repository string) bool { return sameRepository(remote, repository) }) {
			report.UnreachableProjects = append(report.UnreachableProjects, remote)
		}
	}
}

func (report gitHubIdentityReport) readiness() string {
	if report.AuthMethod == gitHubAuthMethodMissing {
		return "unconfigured"
	}
	unknown := len(report.Failures) > 0
	for _, capability := range report.Capabilities {
		if !capability.dispatch {
			continue
		}
		if capability.State == capabilityUnavailable {
			return capabilityUnavailable
		}
		unknown = unknown || capability.State == capabilityUnknown
	}
	if unknown && report.Role != gitHubRoleEngineering {
		return capabilityUnavailable
	}
	if unknown {
		return capabilityUnknown
	}
	return "available"
}

// fix says what the operator does next, naming the role so the right App is changed.
func (report gitHubIdentityReport) fix(grants []string) string {
	if report.State == "unconfigured" {
		return fmt.Sprintf("No %s GitHub App is configured. Create one with only this role's permissions, install it on "+
			"selected repositories only, and configure it with the command below.", report.Role)
	}
	var steps []string
	if len(grants) > 0 {
		steps = append(steps, fmt.Sprintf("Grant %s in the %s App's settings, then accept the updated permissions on the "+
			"installation.", strings.Join(grants, ", "), report.Role))
	}
	if len(report.Failures) > 0 || report.State == capabilityUnavailable && len(grants) == 0 {
		steps = append(steps, fmt.Sprintf("Check that the %s App is still installed and that its key belongs to it; "+
			"configure it again with the command below if either changed.", report.Role))
	}
	if len(report.UnreachableProjects) > 0 {
		steps = append(steps, fmt.Sprintf("Add the unreachable repositories to the %s App installation's selected "+
			"repositories.", report.Role))
	}
	return strings.Join(steps, " ")
}

// identityFailureDetail explains a failed identity read without echoing a value or a GitHub response body.
func identityFailureDetail(err error) string {
	var valueFree managedGitHubAppError
	switch {
	case errors.Is(err, errGitHubAppKeyMismatch):
		return errGitHubAppKeyMismatch.Error()
	case errors.As(err, &valueFree):
		return valueFree.message
	}
	return gitHubFailureDetail(err)
}
