//go:build chronwarden_integration

package chronwarden

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestRealBinaryRiskClients drives the built binary through every shared change-impact and select-roles fixture the Go
// encoders can produce and requires the answer the fixture records, admitted by the host.
func TestRealBinaryRiskClients(t *testing.T) {
	binary := openReal(t)
	ran := 0
	for _, fixture := range riskFixtures(t, "change-impact", 20) {
		impact, err := parseImpactRequest(fixture.request)
		if err != nil {
			continue
		}
		if _, err := impact.Encode(); err != nil {
			continue
		}
		want, err := ParseImpact([]byte(fixture.response), impact.Request)
		if err != nil {
			t.Fatalf("%s: %v", fixture.name, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := ClassifyImpact(ctx, binary, impact)
		cancel()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("impact %s: got %+v (%v), fixture %+v", fixture.name, got, err, want)
		}
		ran++
	}
	for _, fixture := range riskFixtures(t, "review-select-roles", 20) {
		selection, err := parseSelectionRequest(fixture.request)
		if err != nil {
			continue
		}
		if _, err := selection.Encode(); err != nil {
			continue
		}
		want, err := ParseSelection([]byte(fixture.response), selection.Request)
		if err != nil {
			t.Fatalf("%s: %v", fixture.name, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := SelectRoles(ctx, binary, selection)
		cancel()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("selection %s: got %+v (%v), fixture %+v", fixture.name, got, err, want)
		}
		ran++
	}
	if ran < 30 {
		t.Fatalf("only %d fixtures reached the real binary", ran)
	}
}
