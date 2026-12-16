package chronwarden

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type riskFixture struct{ name, request, response string }

func riskFixtures(t *testing.T, dir string, minimum int) []riskFixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata/fixtures", dir, "*.request"))
	if err != nil || len(paths) < minimum {
		t.Fatalf("found %d %s fixtures, %v", len(paths), dir, err)
	}
	var out []riskFixture
	for _, path := range paths {
		request, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		response, err := os.ReadFile(strings.TrimSuffix(path, ".request") + ".response")
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, riskFixture{strings.TrimSuffix(filepath.Base(path), ".request"), string(request), string(response)})
	}
	return out
}

func requestBody(text string) []string {
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")[1:]
}

// parseImpactRequest reads a shared fixture back into a request; it fails on a shape the Go model cannot express.
func parseImpactRequest(text string) (ChangeImpact, error) {
	var impact ChangeImpact
	for _, line := range requestBody(text) {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "end":
		case "request":
			impact.Request = value
		case "change-status":
			impact.Status = value
		case "file":
			impact.Files = append(impact.Files, value)
		case "go-line":
			number, text, _ := strings.Cut(value, " ")
			n, err := strconv.Atoi(number)
			if err != nil {
				return impact, err
			}
			impact.GoLines = append(impact.GoLines, GoLine{n, text})
		default:
			return impact, os.ErrInvalid
		}
	}
	return impact, nil
}

func parseSelectionRequest(text string) (RoleSelection, error) {
	var selection RoleSelection
	for _, line := range requestBody(text) {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "end":
		case "request":
			selection.Request = value
		case "required-roles":
			selection.FloorRoles = splitList(value)
		case "unknown-blocks-at":
			selection.UnknownBlocksAt = value
		case "defect-blocks-at":
			selection.DefectBlocksAt = value
		case "policy-schema":
			selection.PolicySchema = value
		case "policy-independence":
			selection.Independence = splitList(value)
		case "policy-mutation-guard":
			selection.MutationGuard = value
		case "impact-status":
			selection.ImpactStatus = value
		case "impact":
			selection.Impact = append(selection.Impact, value)
		default:
			return selection, os.ErrInvalid
		}
	}
	return selection, nil
}

func TestImpactEncodeAndAdmissionOverEveryFixture(t *testing.T) {
	accepted := 0
	for _, fixture := range riskFixtures(t, "change-impact", 20) {
		impact, err := parseImpactRequest(fixture.request)
		isAccepted := strings.Contains(fixture.response, "\nstatus accepted\n")
		if err != nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the Go model cannot express it", fixture.name)
			}
			continue
		}
		result, err := ParseImpact([]byte(fixture.response), impact.Request)
		if err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		got, encodeErr := impact.Encode()
		if encodeErr == nil && !slices.Equal(sortedLines(string(got)), sortedLines(fixture.request)) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", fixture.name, got, fixture.request)
		}
		if !isAccepted {
			continue
		}
		accepted++
		if encodeErr != nil {
			t.Errorf("%s: the core accepts it but the encoder refuses: %v", fixture.name, encodeErr)
		}
		if err := impact.admits(result); err != nil {
			t.Errorf("%s: the core's own answer is refused: %v", fixture.name, err)
		}
	}
	if accepted < 12 {
		t.Fatalf("only %d accepted impact fixtures were checked", accepted)
	}
}

func TestSelectionEncodeAndAdmissionOverEveryFixture(t *testing.T) {
	accepted := 0
	for _, fixture := range riskFixtures(t, "review-select-roles", 20) {
		selection, err := parseSelectionRequest(fixture.request)
		isAccepted := strings.Contains(fixture.response, "\nstatus accepted\n")
		if err != nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the Go model cannot express it", fixture.name)
			}
			continue
		}
		result, err := ParseSelection([]byte(fixture.response), selection.Request)
		if err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		got, encodeErr := selection.Encode()
		if encodeErr == nil && !slices.Equal(sortedLines(string(got)), sortedLines(fixture.request)) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", fixture.name, got, fixture.request)
		}
		if !isAccepted {
			continue
		}
		accepted++
		if encodeErr != nil {
			t.Errorf("%s: the core accepts it but the encoder refuses: %v", fixture.name, encodeErr)
		}
		if err := selection.admits(result); err != nil {
			t.Errorf("%s: the core's own answer is refused: %v", fixture.name, err)
		}
	}
	if accepted < 12 {
		t.Fatalf("only %d accepted selection fixtures were checked", accepted)
	}
}

func TestImpactRefusesAnAnswerThatContradictsTheRequest(t *testing.T) {
	complete := ChangeImpact{Request: "r", Status: "complete", Files: []string{"a.go", "b.md"}}
	for name, c := range map[string]struct {
		impact ChangeImpact
		result ImpactResult
	}{
		"an unreadable change that is low risk":   {ChangeImpact{Request: "r", Status: "unreadable"}, ImpactResult{}},
		"an over-bound change in another domain":  {ChangeImpact{Request: "r", Status: "over-bound"}, ImpactResult{Domains: []Domain{{"security", ""}}}},
		"an unreadable change with extra domains": {ChangeImpact{Request: "r", Status: "unreadable"}, ImpactResult{Domains: []Domain{{"security", ""}, {"unknown", ""}}}},
		"a path the request never sent":           {complete, ImpactResult{Domains: []Domain{{"security", "etc/passwd"}}}},
	} {
		if c.impact.admits(c.result) == nil {
			t.Errorf("%s: admitted", name)
		}
	}
	spaced := ChangeImpact{Request: "r", Status: "complete", Files: []string{"src/auth/x y.go"}}
	if result, err := ParseImpact([]byte("chronwarden/1\nrequest r\nstatus accepted\ndomain security src/auth/x y.go\nend\n"), "r"); err != nil || spaced.admits(result) != nil {
		t.Errorf("a path with a space was refused: %+v, %v", result, err)
	}
	if err := complete.admits(ImpactResult{Domains: []Domain{{"security", "a.go"}, {"unknown", ""}}}); err != nil {
		t.Errorf("a sent path was refused: %v", err)
	}
}

func TestImpactRefusesMalformedRequestsAndAnswers(t *testing.T) {
	for name, impact := range map[string]ChangeImpact{
		"an unknown status":             {Request: "r", Status: "partial"},
		"files on an unreadable change": {Request: "r", Status: "unreadable", Files: []string{"a.go"}},
		"a path with a newline":         {Request: "r", Status: "complete", Files: []string{"a\nb.go"}},
		"a go-line for a missing file":  {Request: "r", Status: "complete", Files: []string{"a.go"}, GoLines: []GoLine{{2, "go f()"}}},
		"a go-line with a newline":      {Request: "r", Status: "complete", Files: []string{"a.go"}, GoLines: []GoLine{{1, "go f()\nend"}}},
		"a go-line with a control char": {Request: "r", Status: "complete", Files: []string{"a.go"}, GoLines: []GoLine{{1, "go f()\x00"}}},
		"an empty go-line":              {Request: "r", Status: "complete", Files: []string{"a.go"}, GoLines: []GoLine{{1, ""}}},
	} {
		if _, err := impact.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	const head = "chronwarden/1\nrequest r\nstatus accepted\n"
	for name, body := range map[string]string{
		"misordered domains": "domain persistence -\ndomain security -\nend\n",
		"a repeated domain":  "domain security -\ndomain security -\nend\n",
		"an unknown domain":  "domain safe -\nend\n",
		"a short line":       "domain security\nend\n",
	} {
		if _, err := ParseImpact([]byte(head+body), "r"); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestSelectionRefusesAnAnswerThatLowersTheFloor(t *testing.T) {
	selection := RoleSelection{Request: "r", FloorRoles: []string{"code-reviewer", "refutation"}, PolicySchema: "1", MutationGuard: "off",
		UnknownBlocksAt: "high", DefectBlocksAt: "medium", ImpactStatus: "classified", Impact: []string{"security"}}
	good := SelectionResult{PolicySchema: "1", Roles: []SelectedRole{{"code-reviewer", "", "policy-floor"}, {"refutation", "", "policy-floor"},
		{"specialist-security", "security", "domain-specialist"}}}
	if err := selection.admits(good); err != nil {
		t.Fatalf("the unchanged answer is refused: %v", err)
	}
	for name, change := range map[string]func(*SelectionResult){
		"a dropped floor role":            func(r *SelectionResult) { r.Roles = slices.Delete(slices.Clone(r.Roles), 1, 2) },
		"a floor role under a lower rule": func(r *SelectionResult) { r.Roles = slices.Clone(r.Roles); r.Roles[1].Rule = "domain-specialist" },
		"another policy schema":           func(r *SelectionResult) { r.PolicySchema = "2" },
		"a domain the request never sent": func(r *SelectionResult) { r.Roles = slices.Clone(r.Roles); r.Roles[2].Domain = "persistence" },
		"a floor claim for a role the floor lacks": func(r *SelectionResult) {
			r.Roles = append(slices.Clone(r.Roles), SelectedRole{"independent-test", "", "policy-floor"})
		},
	} {
		changed := good
		change(&changed)
		if selection.admits(changed) == nil {
			t.Errorf("%s: admitted", name)
		}
	}
	for name, body := range map[string]string{
		"no policy line":   "end\n",
		"a short digest":   "policy 1 abc\nend\n",
		"misordered roles": "policy 1 " + strings.Repeat("a", 64) + "\nrequired refutation - policy-floor\nrequired code-reviewer - policy-floor\nend\n",
		"an unknown rule":  "policy 1 " + strings.Repeat("a", 64) + "\nrequired code-reviewer - lenient\nend\n",
	} {
		if _, err := ParseSelection([]byte("chronwarden/1\nrequest r\nstatus accepted\n"+body), "r"); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	for name, bad := range map[string]RoleSelection{
		"an unknown impact status":    {Request: "r", FloorRoles: []string{"code-reviewer"}, ImpactStatus: "fine"},
		"domains on a refused impact": {Request: "r", FloorRoles: []string{"code-reviewer"}, ImpactStatus: "refused", Impact: []string{"security"}},
		"an unknown floor role":       {Request: "r", FloorRoles: []string{"janitor"}, ImpactStatus: "classified"},
	} {
		if _, err := bad.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}
