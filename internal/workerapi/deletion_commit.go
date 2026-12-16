package workerapi

import "strings"

// ValidDeletionCommit reports whether value satisfies the checkout deletion commit contract shared by
// the control plane and worker: a non-empty 40-character lowercase hexadecimal SHA-1 commit ID.
func ValidDeletionCommit(value string) bool {
	return len(value) == 40 && strings.Trim(value, "0123456789abcdef") == ""
}
