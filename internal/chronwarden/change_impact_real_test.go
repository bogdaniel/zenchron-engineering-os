//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"slices"
	"testing"
	"time"
)

// TestRealBinaryChangeImpact classifies through the built binary: a security path, a Go statement, documentation only, a
// file no rule matches (unknown, never low), and a change the host could not read (unknown risk).
func TestRealBinaryChangeImpact(t *testing.T) {
	binary := openReal(t)
	for name, c := range map[string]struct {
		request ChangeImpact
		want    []string
	}{
		"security":      {ChangeImpact{Request: "impact-1", Status: "complete", Files: []string{"cmd/auth/login.go"}}, []string{"security"}},
		"concurrency":   {ChangeImpact{Request: "impact-1", Status: "complete", Files: []string{"a.go"}, GoLines: []GoLine{{1, "go func() {"}}}, []string{"concurrency"}},
		"documentation": {ChangeImpact{Request: "impact-1", Status: "complete", Files: []string{"README.md"}}, []string{}},
		"no rule":       {ChangeImpact{Request: "impact-1", Status: "complete", Files: []string{"cmd/zenchron/layout.go"}}, []string{"unknown"}},
		"unreadable":    {ChangeImpact{Request: "impact-1", Status: "unreadable"}, []string{"unknown"}},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := Classify(ctx, binary, c.request)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if domains := got.Domains(); !slices.Equal(append([]string{}, domains...), c.want) {
			t.Errorf("%s: domains %v, want %v", name, domains, c.want)
		}
	}
	duplicate := ChangeImpact{Request: "impact-1", Status: "complete", Files: []string{"a.go", "a.go"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := Classify(ctx, binary, duplicate)
	if err != nil || got.Status != "error" || got.Domains()[0] != "unknown" {
		t.Fatalf("a duplicate path is refused and then unknown risk: %+v, %v", got, err)
	}
}
