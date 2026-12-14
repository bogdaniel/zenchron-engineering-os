package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

const configureGitHubAppUsage = "zenchron-engineering auth github-app configure [--role engineering|review|integration] " +
	"--app-id ID --installation-id ID --private-key FILE"

// managedGitHubAppRoleDiagnostic is one role's saved configuration and key state; it carries no configured value.
type managedGitHubAppRoleDiagnostic struct {
	Role          gitHubRole
	Configuration string
	Key           string
}

// parseConfigureGitHubAppArguments reads the configure command line. The role defaults to engineering, so the existing
// command line is unchanged. Errors never echo an argument.
func parseConfigureGitHubAppArguments(args []string) (gitHubRole, map[string]string, error) {
	flags := flag.NewFlagSet("auth github-app configure", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() { fmt.Fprintln(os.Stderr, "Usage: "+configureGitHubAppUsage) }
	role := flags.String("role", string(gitHubRoleEngineering), "engineering, review or integration")
	appID := flags.String("app-id", "", "GitHub App ID")
	installationID := flags.String("installation-id", "", "GitHub App installation ID")
	privateKey := flags.String("private-key", "", "local GitHub App PEM file")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return "", nil, err
		}
		return "", nil, errors.New("GitHub App configuration arguments are invalid")
	}
	selected := gitHubRole(*role)
	if !slices.Contains(gitHubRoles, selected) {
		return "", nil, errors.New("GitHub App role must be engineering, review or integration")
	}
	if flags.NArg() != 0 || strings.TrimSpace(*appID) == "" || strings.TrimSpace(*installationID) == "" ||
		strings.TrimSpace(*privateKey) == "" {
		return "", nil, errors.New("usage: " + configureGitHubAppUsage)
	}
	appIDKey, installationIDKey, privateKeyPathKey := selected.environmentKeys()
	return selected, map[string]string{appIDKey: *appID, installationIDKey: *installationID, privateKeyPathKey: *privateKey}, nil
}

// mergeConfiguredGitHubAppRole merges one role's configure values into every saved role's settings. The merged roles are
// validated with the source key before the key is copied, so a refused role leaves no key in the managed home.
func mergeConfiguredGitHubAppRole(home string, values map[string]string) (map[string]string, error) {
	appEnvironment, err := savedManagedGitHubAppEnvironment()
	if err != nil {
		return nil, errors.New("saved GitHub App settings could not be read; no managed configuration was changed")
	}
	merged := maps.Clone(appEnvironment)
	maps.Copy(merged, values)
	if err := validateGitHubAppRoles(func(key string) string { return strings.TrimSpace(merged[key]) }); err != nil {
		return nil, fmt.Errorf("GitHub App settings were not changed: %w", err)
	}
	roleEnvironment, configured, err := normalizeManagedGitHubAppEnvironment(home, values)
	if err != nil || !configured {
		return nil, errors.New("GitHub App settings could not be validated; no managed configuration was changed")
	}
	maps.Copy(appEnvironment, roleEnvironment)
	if err := validateGitHubAppRoles(func(key string) string { return appEnvironment[key] }); err != nil {
		return nil, fmt.Errorf("GitHub App settings were not changed: %w", err)
	}
	return appEnvironment, nil
}

// savedManagedGitHubAppEnvironment returns every role's non-empty saved settings; none when no LaunchAgent exists.
func savedManagedGitHubAppEnvironment() (map[string]string, error) {
	plist, err := managedLaunchAgentPlistPath()
	if err != nil {
		return nil, err
	}
	contents, err := os.ReadFile(plist)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	settings, err := launchAgentGitHubAppEnvironment(contents)
	if err != nil {
		return nil, err
	}
	saved := map[string]string{}
	for key, value := range settings {
		if strings.TrimSpace(value) != "" {
			saved[key] = value
		}
	}
	return saved, nil
}

// activateManagedGitHubAppRole restarts the managed service with a changed review or integration setting and reports
// the role's saved state. The updater verifies only engineering; the control plane checks the other roles at startup
// and on the Integrations page.
func activateManagedGitHubAppRole(home string, role gitHubRole, loaded, changed bool) error {
	if changed && loaded {
		if err := reloadManagedGitHubAppLaunchAgent(home); err != nil {
			return errors.New("GitHub App settings were saved; the existing LaunchAgent could not be reloaded")
		}
	}
	if changed && !loaded {
		if _, err := installStableEntrypoint(home); err != nil {
			return errors.New("GitHub App settings were saved; the existing managed service could not be started")
		}
		if err := bootstrapManagedGitHubAppLaunchAgent(); err != nil {
			return errors.New("GitHub App settings were saved; the existing managed service could not be started")
		}
	}
	for _, diagnostic := range inspectManagedGitHubAppRoles() {
		if diagnostic.Role != role {
			continue
		}
		fmt.Print(formatGitHubAppRoleDiagnostic(diagnostic))
		if diagnostic.Configuration != "present" || diagnostic.Key != "readable" {
			return fmt.Errorf("the saved %s GitHub App settings are %s with a %s key", role, diagnostic.Configuration, diagnostic.Key)
		}
	}
	return nil
}

// inspectManagedGitHubAppRoles reports each role's saved configuration and key from the LaunchAgent.
func inspectManagedGitHubAppRoles() []managedGitHubAppRoleDiagnostic {
	diagnostics := make([]managedGitHubAppRoleDiagnostic, 0, len(gitHubRoles))
	saved, err := savedManagedGitHubAppEnvironment()
	for _, role := range gitHubRoles {
		diagnostic := managedGitHubAppRoleDiagnostic{Role: role, Configuration: "invalid", Key: "unreadable"}
		if err == nil {
			diagnostic.Configuration, diagnostic.Key = managedGitHubAppRoleState(saved, role)
		}
		diagnostics = append(diagnostics, diagnostic)
	}
	return diagnostics
}

// managedGitHubAppRoleState classifies one role's saved settings: missing, invalid (partial or malformed IDs) or
// present, and whether its key is a private, readable RSA key owned by the current user.
func managedGitHubAppRoleState(settings map[string]string, role gitHubRole) (configuration, key string) {
	appIDKey, installationIDKey, privateKeyPathKey := role.environmentKeys()
	appID, installationID := strings.TrimSpace(settings[appIDKey]), strings.TrimSpace(settings[installationIDKey])
	keyPath := strings.TrimSpace(settings[privateKeyPathKey])
	if appID == "" && installationID == "" && keyPath == "" {
		return "missing", "missing"
	}
	if !validGitHubID(appID) || !validGitHubID(installationID) || keyPath == "" {
		return "invalid", "unreadable"
	}
	info, err := os.Stat(keyPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !managedOAuthPathOwnedByCurrentUser(info) {
		return "present", "unreadable"
	}
	if _, err := loadGitHubAppPrivateKey(keyPath); err != nil {
		return "present", "unreadable"
	}
	return "present", "readable"
}

func formatGitHubAppRoleDiagnostic(diagnostic managedGitHubAppRoleDiagnostic) string {
	title := strings.ToUpper(string(diagnostic.Role[:1])) + string(diagnostic.Role[1:])
	return fmt.Sprintf("%s GitHub App\nGitHub App configuration: %s\nPrivate key: %s\n"+
		"Runtime permissions and repositories: shown on the Integrations page\n", title, diagnostic.Configuration, diagnostic.Key)
}
