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
	maxVerificationEnvironmentImageBytes    = 64
	maxVerificationPlatformBytes            = 40
)

// VerificationEnvironment says where an attempt's verification ran. Image is the image's name only, never a host path.
type VerificationEnvironment struct {
	Kind      string `json:"kind"`
	Platform  string `json:"platform"`
	Image     string `json:"image,omitempty"`
	CPUs      int    `json:"cpus,omitempty"`
	MemoryMiB int    `json:"memory_mib,omitempty"`
}

// Valid reports whether a reported environment is well formed.
func (environment VerificationEnvironment) Valid() bool {
	if environment.Platform == "" || len(environment.Platform) > maxVerificationPlatformBytes ||
		!validImageName(strings.ReplaceAll(environment.Platform, "/", "_")) {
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
