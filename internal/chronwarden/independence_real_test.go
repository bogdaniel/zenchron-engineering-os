//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"testing"
	"time"
)

// TestRealBinaryIndependence evaluates a reviewer through the built binary: another vendor satisfies a required vendor
// family, the same vendor does not, and an unknown provider is never provider-independent.
func TestRealBinaryIndependence(t *testing.T) {
	binary := openReal(t)
	same := independenceRequest("vendor-family")
	same.Reviewer.Fact = Fact{Profile: "prof-r", Provider: "codex-cli", VendorFamily: "openai"}
	unknown := independenceRequest("provider")
	unknown.Reviewer.Fact = Fact{Profile: "prof-r"}
	for name, c := range map[string]struct {
		request     IndependenceRequest
		independent bool
		standing    string
	}{
		"another vendor":   {independenceRequest("vendor-family"), true, "independent"},
		"the same vendor":  {same, false, "not-independent"},
		"unknown provider": {unknown, false, "not-independent"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := Independence(ctx, binary, c.request)
		cancel()
		if err != nil || got.IsIndependent() != c.independent || got.Standing != c.standing {
			t.Errorf("%s: %+v, %v (want independent=%v standing=%s)", name, got, err, c.independent, c.standing)
		}
	}
}
