package workerapi

import "strings"

// Verification environments a worker reports (#873). A worker never replaces an unavailable VM with the host, so the
// environment it reports is the one verification actually used.
const (
	VerificationEnvironmentVM           = "isolated_vm"
	VerificationEnvironmentHostConfined = "host_confined"
	VerificationEnvironmentUnconfined   = "host_unconfined"
	// VerificationEnvironmentMixed ran some verify groups confined on the host and the rest in one VM session.
	VerificationEnvironmentMixed = "mixed"
	// VerificationRequirementLoopbackListener says verify commands open listeners on loopback, which needs the
	// run-owned network only the isolated VM provides (#862, #867).
	VerificationRequirementLoopbackListener = "loopback_listener"
	// VerificationRequirementGuestToolchain says an operator's verify group needs the VM image's toolchain, for
	// example Node.js installed on the host only inside a location the confined sandbox denies (#873).
	VerificationRequirementGuestToolchain = "guest_toolchain"
	maxVerificationEnvironmentImageBytes  = 64
	maxVerificationPlatformBytes          = 40
)

// VerificationEnvironment says where an attempt's verification ran. Image is the image's name only, never a host path.
type VerificationEnvironment struct {
	Kind      string `json:"kind"`
	Platform  string `json:"platform"`
	Image     string `json:"image,omitempty"`
	CPUs      int    `json:"cpus,omitempty"`
	MemoryMiB int    `json:"memory_mib,omitempty"`
	// HostGroups and VMGroups name the operator's verify groups each side ran, for a mixed run only (#873). Group
	// names are worker.json identifiers; commands are never reported.
	HostGroups []string `json:"host_groups,omitempty"`
	VMGroups   []string `json:"vm_groups,omitempty"`
}

// maxVerificationGroupsReported bounds the group names one side of a mixed run reports.
const maxVerificationGroupsReported = 32

// Valid reports whether a reported environment is well formed.
func (environment VerificationEnvironment) Valid() bool {
	if environment.Platform == "" || len(environment.Platform) > maxVerificationPlatformBytes ||
		!validImageName(strings.ReplaceAll(environment.Platform, "/", "_")) {
		return false
	}
	if environment.Kind != VerificationEnvironmentMixed && (environment.HostGroups != nil || environment.VMGroups != nil) ||
		!validGroupNames(environment.HostGroups) || !validGroupNames(environment.VMGroups) {
		return false
	}
	switch environment.Kind {
	case VerificationEnvironmentVM, VerificationEnvironmentMixed:
		return environment.Image != "" && len(environment.Image) <= maxVerificationEnvironmentImageBytes &&
			environment.CPUs > 0 && environment.MemoryMiB > 0 && validImageName(environment.Image)
	case VerificationEnvironmentHostConfined, VerificationEnvironmentUnconfined:
		return environment.Image == "" && environment.CPUs == 0 && environment.MemoryMiB == 0
	}
	return false
}

// validGroupNames accepts at most maxVerificationGroupsReported verify group names in worker.json's syntax.
func validGroupNames(names []string) bool {
	if len(names) > maxVerificationGroupsReported {
		return false
	}
	for _, name := range names {
		if name == "" || len(name) > 40 || name[0] == '-' {
			return false
		}
		for _, character := range name {
			if !(character == '-' || character >= '0' && character <= '9' || character >= 'a' && character <= 'z') {
				return false
			}
		}
	}
	return true
}

// validImageName accepts the characters reportedImageName produces.
func validImageName(value string) bool {
	for _, character := range value {
		if !(character == '-' || character == '_' || character == '.' || character >= '0' && character <= '9' ||
			character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z') {
			return false
		}
	}
	return true
}
