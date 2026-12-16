//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"testing"
	"time"
)

// TestRealBinarySelectRoles drives review select-roles with the built binary: a domain raises the floor with its specialist,
// documentation only keeps the floor, and an impact that is refused or unknown requires every specialist (never low risk).
func TestRealBinarySelectRoles(t *testing.T) {
	binary := openReal(t)
	for name, c := range map[string]struct {
		request SelectRoles
		want    []string
	}{
		"security":       {selectRequest("classified", "security"), []string{"code-reviewer", "specialist-security"}},
		"documentation":  {selectRequest("classified"), []string{"code-reviewer"}},
		"refused":        {selectRequest("refused"), []string{"code-reviewer", "specialist-security", "specialist-persistence", "specialist-concurrency", "specialist-ci-policy"}},
		"unknown domain": {selectRequest("classified", "unknown"), []string{"code-reviewer", "specialist-security", "specialist-persistence", "specialist-concurrency", "specialist-ci-policy"}},
		"missing":        {selectRequest(""), []string{"code-reviewer", "specialist-security", "specialist-persistence", "specialist-concurrency", "specialist-ci-policy"}},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := Select(ctx, binary, c.request)
		cancel()
		if err != nil || got.Status != "accepted" || got.PolicySHA256 == "" {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		var roles []string
		for _, required := range got.Required {
			roles = append(roles, required.Role)
		}
		if !sameElements(roles, c.want) {
			t.Errorf("%s: required %v, want %v", name, roles, c.want)
		}
	}
	below := selectRequest("classified")
	below.Floor = []string{"refutation"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := Select(ctx, binary, below)
	if err != nil || got.Status != "rejected" || got.Code != "policy-below-floor" {
		t.Fatalf("a floor without the code reviewer must be rejected: %+v, %v", got, err)
	}
}
