package chronwarden

import (
	"strings"
	"testing"
)

func impactResponse(lines ...string) []byte {
	body := ""
	for _, line := range lines {
		body += line + "\n"
	}
	return []byte(protocol + "\nrequest impact-1\nstatus accepted\n" + body + "end\n")
}

func TestChangeImpactEncodesFilesAndGoLinesAndRefusesWhatCannotBeClassified(t *testing.T) {
	request, err := ChangeImpact{Request: "impact-1", Status: "complete", Files: []string{"a.go", "docs/x.md"},
		GoLines: []GoLine{{1, "go func() {"}}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"change-status complete\n", "file a.go\nfile docs/x.md\n", "go-line 1 go func() {\n"} {
		if !strings.Contains(string(request), want) {
			t.Errorf("request lacks %q:\n%s", want, request)
		}
	}
	for name, bad := range map[string]ChangeImpact{
		"an unknown status":            {Request: "impact-1", Status: "maybe"},
		"files on an unreadable one":   {Request: "impact-1", Status: "unreadable", Files: []string{"a.go"}},
		"a go-line for a missing file": {Request: "impact-1", Status: "complete", Files: []string{"a.go"}, GoLines: []GoLine{{2, "x"}}},
		"a go-line with a tab":         {Request: "impact-1", Status: "complete", Files: []string{"a.go"}, GoLines: []GoLine{{1, "a\tb"}}},
		"a path with a space":          {Request: "impact-1", Status: "complete", Files: []string{"a b.go"}},
		"too many files":               {Request: "impact-1", Status: "complete", Files: make([]string, maxImpactFiles+1)},
	} {
		if _, err := bad.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
}

func TestOnlyAnAcceptedClassificationIsNotUnknownRisk(t *testing.T) {
	docs, err := ParseImpact(impactResponse(), "impact-1")
	if err != nil || len(docs.Domains()) != 0 {
		t.Fatalf("documentation only: %+v, %v", docs, err)
	}
	for _, status := range []string{"rejected", "error"} {
		if got := (Impact{Status: status, Code: "too-large"}).Domains(); len(got) != 1 || got[0] != "unknown" {
			t.Errorf("a %s answer is %v, want unknown risk", status, got)
		}
	}
}

func TestAnImpactAnswerCannotLowerTheRiskOrNameAnotherPath(t *testing.T) {
	complete := ChangeImpact{Request: "impact-1", Status: "complete", Files: []string{"a.go"}}
	for name, c := range map[string]struct {
		request ChangeImpact
		lines   []string
		admit   bool
	}{
		"a domain with its path":       {complete, []string{"domain security a.go"}, true},
		"a domain without a path":      {complete, []string{"domain security -"}, true},
		"a path the host never sent":   {complete, []string{"domain security other.go"}, false},
		"an unreadable change as docs": {ChangeImpact{Request: "impact-1", Status: "unreadable"}, nil, false},
		"an over-bound change as low":  {ChangeImpact{Request: "impact-1", Status: "over-bound"}, []string{"domain security -"}, false},
		"an unreadable change unknown": {ChangeImpact{Request: "impact-1", Status: "unreadable"}, []string{"domain unknown -"}, true},
	} {
		impact, err := ParseImpact(impactResponse(c.lines...), "impact-1")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if admitted := c.request.admits(impact) == nil; admitted != c.admit {
			t.Errorf("%s: admitted = %v, want %v", name, admitted, c.admit)
		}
	}
	for name, lines := range map[string][]string{
		"domains out of order": {"domain unknown -", "domain security -"},
		"a repeated domain":    {"domain security -", "domain security -"},
		"an unknown domain":    {"domain payments -"},
		"an extra field":       {"domain security a.go now"},
	} {
		if _, err := ParseImpact(impactResponse(lines...), "impact-1"); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
}
