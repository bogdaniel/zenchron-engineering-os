package chronwarden

import (
	"strings"
	"testing"
)

func independenceRequest(required ...string) IndependenceRequest {
	request := IndependenceRequest{Request: "ind-1", Required: required,
		Authors: []IndependenceAuthor{{"run-1", Actor{ID: "p-app", Kind: "agent"}, Fact{Profile: "prof-a", Provider: "codex-cli", VendorFamily: "openai"}}}}
	request.Reviewer.Actor = Actor{ID: "r-1", Kind: "agent"}
	request.Reviewer.Fact = Fact{Profile: "prof-r", Provider: "claude-code", VendorFamily: "anthropic"}
	return request
}

func independenceResponse(lines ...string) []byte {
	body := ""
	for _, line := range lines {
		body += line + "\n"
	}
	return []byte(protocol + "\nrequest ind-1\nstatus accepted\n" + body + "end\n")
}

func TestIndependenceEncodesOneReviewerAndEveryAuthor(t *testing.T) {
	request, err := independenceRequest("provider", "vendor-family").Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"required-dimensions provider,vendor-family\n", "reviewer r-1 agent - prof-r claude-code anthropic\n",
		"author run-1 p-app agent - prof-a codex-cli openai\n"} {
		if !strings.Contains(string(request), want) {
			t.Errorf("request lacks %q:\n%s", want, request)
		}
	}
	noAuthors := independenceRequest()
	noAuthors.Authors = nil
	unknown := independenceRequest("vendor")
	for name, bad := range map[string]IndependenceRequest{"no authors": noAuthors, "an unknown dimension": unknown} {
		if _, err := bad.Encode(); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
}

func TestOnlyAnAcceptedIndependentStandingIsIndependent(t *testing.T) {
	good, err := ParseIndependence(independenceResponse("independence independent", "reviewer r-1", "satisfied profile", "satisfied provider"), "ind-1")
	if err != nil || !good.IsIndependent() {
		t.Fatalf("independent answer: %+v, %v", good, err)
	}
	for _, result := range []IndependenceResult{{Status: "rejected", Standing: "independent"}, {Status: "error"},
		{Status: "accepted", Standing: "same-profile-review"}, {}} {
		if result.IsIndependent() {
			t.Errorf("%+v counted as independent", result)
		}
	}
}

func TestAnIndependenceAnswerMustAnswerTheRequestAndAgreeWithItself(t *testing.T) {
	request := independenceRequest("vendor-family")
	for name, c := range map[string]struct {
		lines []string
		admit bool
	}{
		"independent in the required dimension": {[]string{"independence independent", "reviewer r-1", "satisfied vendor-family"}, true},
		"independent without the required one":  {[]string{"independence independent", "reviewer r-1", "satisfied profile"}, false},
		"another reviewer":                      {[]string{"independence independent", "reviewer r-9", "satisfied vendor-family"}, false},
		"a problem for an unsent author":        {[]string{"independence not-independent", "reviewer r-1", "problem vendor-family run-9"}, false},
		"a not-independent standing":            {[]string{"independence not-independent", "reviewer r-1", "satisfied profile", "problem vendor-family run-1"}, true},
	} {
		result, err := ParseIndependence(independenceResponse(c.lines...), "ind-1")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if admitted := request.admits(result) == nil; admitted != c.admit {
			t.Errorf("%s: admitted = %v, want %v", name, admitted, c.admit)
		}
	}
	for name, lines := range map[string][]string{
		"independent with a problem":   {"independence independent", "reviewer r-1", "problem profile run-1"},
		"a problem without a standing": {"independence not-independent", "reviewer r-1"},
		"an unknown standing":          {"independence maybe", "reviewer r-1"},
		"a satisfied after a problem":  {"independence not-independent", "reviewer r-1", "problem profile run-1", "satisfied provider"},
		"an unknown dimension":         {"independence independent", "reviewer r-1", "satisfied colour"},
	} {
		if _, err := ParseIndependence(independenceResponse(lines...), "ind-1"); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
}
