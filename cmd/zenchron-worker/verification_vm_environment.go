package main

import (
	"slices"
	"strings"
)

// guestOwnedEnvironment names the variables the verification guest sets itself; a repository setting cannot change
// how the guest's toolchains find their offline caches or where the candidate runs.
var guestOwnedEnvironment = []string{"PATH", "HOME", "USER", "TMPDIR", "LANG", "CI"}

// guestEnvironment turns the repository's worker.json environment into the guest's, sorted (#869). A value that is a
// host path means nothing in the guest and could disclose the host's layout, so it is withheld, as are the
// variables the guest owns. Withheld entries are returned by name, so the run says what the guest did not receive.
// Names were validated when worker.json was loaded (credentials and ZENCHRON_ variables are already refused there).
func guestEnvironment(settings map[string]string) (environment, withheld []string) {
	for name, value := range settings {
		switch {
		case slices.Contains(guestOwnedEnvironment, name) || strings.HasPrefix(name, "GO") ||
			strings.HasPrefix(strings.ToLower(name), "npm_config_"):
			withheld = append(withheld, name+" (set by the guest)")
		case strings.HasPrefix(value, "/") || strings.HasPrefix(value, "~"):
			withheld = append(withheld, name+" (a host path)")
		default:
			environment = append(environment, name+"="+value)
		}
	}
	slices.Sort(environment)
	slices.Sort(withheld)
	return environment, withheld
}
