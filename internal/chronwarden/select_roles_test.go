package chronwarden

import (
	"strings"
	"testing"
)

func selectRequest(status string, impact ...string) SelectRoles {
	return SelectRoles{Request: "select-1", Floor: []string{"code-reviewer"}, UnknownBlocksAt: "high", DefectBlocksAt: "medium",
		Schema: "1", MutationGuard: "off", ImpactStatus: status, Impact: impact}
}

func selectionResponse(lines ...string) []byte {
	head := protocol + "\nrequest select-1\nstatus accepted\npolicy 1 " + strings.Repeat("a", 64) + "\n"
	return []byte(head + strings.Join(lines, "\n") + "\nend\n")
}

func TestSelectRolesEncodesTheFloorAndTheImpactOnly(t *testing.T) {
	request, err := selectRequest("classified", "security", "persistence").Encode()
	if err != nil {
		t.Fatal(err)
	}
	text := string(request)
	for _, want := range []string{"required-roles code-reviewer\n", "impact-status classified\n", "impact security\nimpact persistence\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("request lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "policy-sha256") {
		t.Error("select-roles must not send a policy digest: Chronwarden computes it")
	}
	if _, err := selectRequest("").Encode(); err != nil {
		t.Errorf("a missing impact status was refused: %v", err)
	}
	if strings.Contains(string(mustEncode(t, selectRequest(""))), "impact-status") {
		t.Error("a missing impact status must omit the impact-status line")
	}
	for name, bad := range map[string]SelectRoles{
		"domains with a missing impact": selectRequest("", "security"),
		"domains with a refused impact": selectRequest("refused", "security"),
		"an unknown domain":             selectRequest("classified", "payments"),
		"an unknown status":             selectRequest("maybe"),
	} {
		if _, err := bad.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
}

func TestASelectionCanOnlyRaiseTheFloorAndUnknownRiskRequiresEverySpecialist(t *testing.T) {
	every := []string{"required code-reviewer - policy-floor", "required specialist-security unknown unknown-risk",
		"required specialist-persistence unknown unknown-risk", "required specialist-concurrency unknown unknown-risk",
		"required specialist-ci-policy unknown unknown-risk"}
	for name, c := range map[string]struct {
		request SelectRoles
		lines   []string
		admit   bool
	}{
		"a domain adds its specialist": {selectRequest("classified", "security"),
			[]string{"required code-reviewer - policy-floor", "required specialist-security security domain-specialist"}, true},
		"documentation only keeps the floor":            {selectRequest("classified"), []string{"required code-reviewer - policy-floor"}, true},
		"a refused impact requires every specialist":    {selectRequest("refused"), every, true},
		"a missing impact requires every specialist":    {selectRequest(""), every, true},
		"a missing impact missing a kind":               {selectRequest(""), every[:4], false},
		"a refused impact that requires only the floor": {selectRequest("refused"), []string{"required code-reviewer - policy-floor"}, false},
		"the unknown domain that requires only the floor": {selectRequest("classified", "unknown"),
			[]string{"required code-reviewer - policy-floor"}, false},
		"a dropped floor role":                 {selectRequest("classified", "security"), []string{"required specialist-security security domain-specialist"}, false},
		"an unavailable impact missing a kind": {selectRequest("unavailable"), every[:4], false},
		"a floor role carrying a domain rule":  {selectRequest("classified"), []string{"required code-reviewer - domain-specialist"}, false},
	} {
		selection, err := ParseSelection(selectionResponse(c.lines...), "select-1")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if admitted := c.request.admits(selection) == nil; admitted != c.admit {
			t.Errorf("%s: admitted = %v, want %v", name, admitted, c.admit)
		}
	}
}

func TestAMalformedSelectionIsRefused(t *testing.T) {
	for name, lines := range map[string][]string{
		"an unknown rule":    {"required code-reviewer - whatever"},
		"roles out of order": {"required specialist-security security domain-specialist", "required code-reviewer - policy-floor"},
		"a repeated role":    {"required code-reviewer - policy-floor", "required code-reviewer - policy-floor"},
		"an unknown role":    {"required boss - policy-floor"},
		"an unknown domain":  {"required code-reviewer payments policy-floor"},
		"an extra field":     {"required code-reviewer - policy-floor now"},
	} {
		if _, err := ParseSelection(selectionResponse(lines...), "select-1"); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
}

func mustEncode(t *testing.T, request SelectRoles) []byte {
	t.Helper()
	encoded, err := request.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
