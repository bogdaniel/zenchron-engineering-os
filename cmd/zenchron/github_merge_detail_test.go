package main

import (
	"errors"
	"strings"
	"testing"
)

// A refused GitHub read names its status, so a missing App permission is distinguishable from an outage.
func TestGitHubFailureDetailNamesTheStatus(t *testing.T) {
	if detail := gitHubFailureDetail(gitHubHTTPError{statusCode: 403}); !strings.Contains(detail, "403") || !strings.Contains(detail, "permission") {
		t.Fatalf("403 detail = %q", detail)
	}
	if detail := gitHubFailureDetail(gitHubHTTPError{statusCode: 500}); !strings.Contains(detail, "500") {
		t.Fatalf("500 detail = %q", detail)
	}
	if detail := gitHubFailureDetail(errors.New("dial tcp: no such host")); strings.Contains(detail, "dial") {
		t.Fatalf("transport detail leaked the raw error: %q", detail)
	}
}
