package chronwarden

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func parseParticipant(t []string) Participant {
	return Participant{Actor: Actor{t[0], t[1], emptyIfDash(t[2])}, Profile: t[3], Provider: emptyIfDash(t[4]), VendorFamily: emptyIfDash(t[5])}
}

// parseIndependenceRequest reads a shared fixture back into a request; it fails on a shape the Go model cannot express.
func parseIndependenceRequest(text string) (Independence, error) {
	var independence Independence
	for _, line := range requestBody(text) {
		key, value, _ := strings.Cut(line, " ")
		t := strings.Fields(value)
		switch {
		case key == "end":
		case key == "request" && len(t) == 1:
			independence.Request = t[0]
		case key == "required-dimensions" && len(t) == 1:
			independence.RequiredDimensions = splitList(t[0])
		case key == "reviewer" && len(t) == 6 && independence.Reviewer.ID == "": // the model has exactly one reviewer
			independence.Reviewer = parseParticipant(t)
		case key == "author" && len(t) == 7:
			independence.Authors = append(independence.Authors, LineageAuthor{t[0], parseParticipant(t[1:])})
		default:
			return independence, os.ErrInvalid
		}
	}
	return independence, nil
}

func TestIndependenceEncodeAndAdmissionOverEveryFixture(t *testing.T) {
	accepted := 0
	for _, fixture := range riskFixtures(t, "review-independence", 25) {
		independence, err := parseIndependenceRequest(fixture.request)
		isAccepted := strings.Contains(fixture.response, "\nstatus accepted\n")
		if err != nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the Go model cannot express it", fixture.name)
			}
			continue
		}
		result, parseErr := ParseIndependence([]byte(fixture.response), independence.Request)
		if parseErr != nil {
			t.Errorf("%s: %v", fixture.name, parseErr)
			continue
		}
		got, encodeErr := independence.Encode()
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
		if err := independence.admits(result); err != nil {
			t.Errorf("%s: the core's own answer is refused: %v", fixture.name, err)
		}
	}
	if accepted != 13 {
		t.Fatalf("%d accepted independence fixtures were checked, want 13", accepted)
	}
}

func TestIndependenceRefusesAnAnswerThatContradictsTheRequest(t *testing.T) {
	request := Independence{Request: "r", RequiredDimensions: []string{"provider"},
		Reviewer: Participant{Actor: Actor{ID: "review-1", Kind: "agent"}, Profile: "a", Provider: "anthropic"},
		Authors:  []LineageAuthor{{"run-1", Participant{Actor: Actor{ID: "w-1", Kind: "agent"}, Profile: "b", Provider: "openai"}}}}
	good := IndependenceResult{Standing: "independent", Reviewer: "review-1", Satisfied: []string{"profile", "provider"}}
	if err := request.admits(good); err != nil {
		t.Fatalf("the unchanged answer is refused: %v", err)
	}
	for name, change := range map[string]func(*IndependenceResult){
		"another reviewer":                           func(r *IndependenceResult) { r.Reviewer = "someone-else" },
		"independent while a problem is listed":      func(r *IndependenceResult) { r.Problems = []IndependenceProblem{{"profile", "run-1"}} },
		"independent without the required dimension": func(r *IndependenceResult) { r.Satisfied = []string{"profile"} },
		"a problem for a lineage never sent": func(r *IndependenceResult) {
			r.Standing, r.Problems = "not-independent", []IndependenceProblem{{"provider", "run-9"}}
		},
		"a lower standing that names no problem": func(r *IndependenceResult) { r.Standing = "identity-conflict" },
	} {
		changed := good
		change(&changed)
		if request.admits(changed) == nil {
			t.Errorf("%s: admitted", name)
		}
	}
}

// Review of #1159: with no required dimension, the identity rule must still stop an "independent" answer for a reviewer that
// is an author or was delegated by one.
func TestIndependenceNeverExcusesAReviewerWhoIsAnAuthorWhateverIsRequired(t *testing.T) {
	author := Participant{Actor: Actor{ID: "w-1", Kind: "agent"}, Profile: "b", Provider: "openai"}
	independent := func(reviewer Participant) error {
		request := Independence{Request: "r", Reviewer: reviewer, Authors: []LineageAuthor{{"run-1", author}}}
		return request.admits(IndependenceResult{Standing: "independent", Reviewer: reviewer.ID})
	}
	other := Participant{Actor: Actor{ID: "review-1", Kind: "agent"}, Profile: "a", Provider: "anthropic"}
	if err := independent(other); err != nil {
		t.Fatalf("an unrelated reviewer is refused: %v", err)
	}
	for name, reviewer := range map[string]Participant{
		"the author itself":                {Actor: Actor{ID: "w-1", Kind: "agent"}, Profile: "a", Provider: "anthropic"},
		"an identity the author delegated": {Actor: Actor{ID: "review-1", Kind: "agent", DelegatedBy: "w-1"}, Profile: "a", Provider: "anthropic"},
	} {
		if independent(reviewer) == nil {
			t.Errorf("%s: admitted as independent", name)
		}
	}
}

func TestIndependenceRefusesMalformedRequestsAndAnswers(t *testing.T) {
	participant := Participant{Actor: Actor{ID: "x", Kind: "agent"}, Profile: "p"}
	for name, bad := range map[string]Independence{
		"an unknown dimension":         {Request: "r", RequiredDimensions: []string{"mood"}, Reviewer: participant},
		"an unknown kind":              {Request: "r", Reviewer: Participant{Actor: Actor{ID: "x", Kind: "robot"}, Profile: "p"}},
		"an author without a lineage":  {Request: "r", Reviewer: participant, Authors: []LineageAuthor{{"", participant}}},
		"a reviewer without a profile": {Request: "r", Reviewer: Participant{Actor: Actor{ID: "x", Kind: "agent"}}},
	} {
		if _, err := bad.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	const head = "chronwarden/1\nrequest r\nstatus accepted\n"
	for name, body := range map[string]string{
		"no reviewer line":            "independence independent\nend\n",
		"an unknown standing":         "independence fine\nreviewer x\nend\n",
		"misordered satisfied":        "independence independent\nreviewer x\nsatisfied provider\nsatisfied profile\nend\n",
		"a repeated problem":          "independence not-independent\nreviewer x\nproblem profile a\nproblem profile a\nend\n",
		"a satisfied after a problem": "independence not-independent\nreviewer x\nproblem profile a\nsatisfied provider\nend\n",
		"an unknown problem":          "independence not-independent\nreviewer x\nproblem mood a\nend\n",
	} {
		if _, err := ParseIndependence([]byte(head+body), "r"); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}
