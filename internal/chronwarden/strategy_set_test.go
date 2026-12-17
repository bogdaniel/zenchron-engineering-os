package chronwarden

import (
	"strings"
	"testing"
)

const (
	strategySetFixtureDir = "strategy-set"
	setHead               = "0123456789abcdef0123456789abcdef01234567"
	setOtherHead          = "fedcba9876543210fedcba9876543210fedcba98"
	setDigest             = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// setCheck pairs a shared fixture name with the request the Go encoder must produce for it, byte for byte.
type setCheck struct {
	name    string
	request StrategySetRequest
}

func setPass(strategy string) StrategyResult {
	return StrategyResult{strategy, "1", setHead, "pass", ""}
}
func setNone(strategy string) StrategyResult {
	return StrategyResult{strategy, "1", setHead, "no-counterexample", ""}
}

func sharedStrategySets() []setCheck {
	allFive := []StrategyResult{setPass("mutation"), setPass("fault-injection"), setNone("differential"), setNone("property"), setNone("fuzz")}
	return []setCheck{
		{"counterexample-confirmed-is-insufficient", StrategySetRequest{Request: "strategy-set-20", Head: setHead,
			MutationGuard: "required", ImpactStatus: "classified", Impacts: []string{"unknown"},
			Results: append(append([]StrategyResult{}, allFive[:4]...), StrategyResult{"fuzz", "1", setHead, "counterexample", setDigest})}},
		{"advisory-fault-fail-does-not-block", StrategySetRequest{Request: "strategy-set-15", Head: setHead,
			MutationGuard: "advisory", ImpactStatus: "classified", Impacts: []string{"persistence"},
			Results: []StrategyResult{setPass("mutation"), {"fault-injection", "1", setHead, "fail", ""}}}},
		{"unknown-domain-selects-all-five", StrategySetRequest{Request: "strategy-set-8", Head: setHead,
			MutationGuard: "required", ImpactStatus: "classified", Impacts: []string{"unknown"}, Results: allFive}},
		{"missing-impact-status-selects-all", StrategySetRequest{Request: "strategy-set-11", Head: setHead,
			MutationGuard: "required", Results: allFive}},
		{"older-catalogue-version-is-unable", StrategySetRequest{Request: "strategy-set-19", Head: setHead,
			MutationGuard: "required", ImpactStatus: "classified", Impacts: []string{"persistence"},
			Results: []StrategyResult{setPass("mutation"), {"fault-injection", "0", setHead, "pass", ""}}}},
		{"search-not-tested-is-insufficient", StrategySetRequest{Request: "strategy-set-21", Head: setHead,
			MutationGuard: "required", ImpactStatus: "classified", Impacts: []string{"unknown"},
			Results: []StrategyResult{setPass("mutation"), setPass("fault-injection"), setNone("differential"), setNone("property"),
				{"fuzz", "1", setHead, "not-tested", ""}}}},
		{"mode-off-selects-nothing", StrategySetRequest{Request: "strategy-set-13", Head: setHead,
			MutationGuard: "off", ImpactStatus: "classified", Impacts: []string{"persistence"}}},
		{"result-for-another-head-is-unable", StrategySetRequest{Request: "strategy-set-17", Head: setHead,
			MutationGuard: "required", ImpactStatus: "classified", Impacts: []string{"persistence"},
			Results: []StrategyResult{setPass("mutation"), {"fault-injection", "1", setOtherHead, "pass", ""}}}},
	}
}

func TestStrategySetEncodesTheSharedRequestsByteForByte(t *testing.T) {
	for _, shared := range sharedStrategySets() {
		got, err := shared.request.Encode()
		if err != nil {
			t.Fatalf("%s: %v", shared.name, err)
		}
		if want := goldenFixture(t, strategySetFixtureDir, shared.name, ".request"); string(got) != string(want) {
			t.Errorf("%s: encoded\n%s\nwant\n%s", shared.name, got, want)
		}
	}
}

func TestEveryGoldenStrategySetResponseParses(t *testing.T) {
	checkEveryGoldenResponse(t, strategySetFixtureDir, func(response []byte, id string) error {
		_, err := ParseStrategySet(response, id)
		return err
	})
}

func TestStrategySetAdmitsTheSharedAnswers(t *testing.T) {
	for _, shared := range sharedStrategySets() {
		result, err := ParseStrategySet(goldenFixture(t, strategySetFixtureDir, shared.name, ".response"), shared.request.Request)
		if err == nil {
			err = shared.request.admits(result)
		}
		if err != nil {
			t.Errorf("%s: %v", shared.name, err)
		}
	}
}

// setBody is a complete accepted answer for request s-1: mutation required and sufficient, the other four omitted as not selected.
var setBody = []string{
	"strategy mutation domain-risk catalogue 1 verdict sufficient blocks no reason passed",
	"omitted fault-injection catalogue 1 reason not-selected",
	"omitted differential catalogue 1 reason not-selected",
	"omitted property catalogue 1 reason not-selected",
	"omitted fuzz catalogue 1 reason not-selected",
	"overall sufficient blocks no",
}

// setTrace frames the accepted answer for s-1 around body.
func setTrace(body ...string) []byte {
	lines := append([]string{"chronwarden/1", "request s-1", "status accepted"}, body...)
	return []byte(strings.Join(append(lines, "end"), "\n") + "\n")
}

func withLine(index int, line string) []string {
	body := append([]string{}, setBody...)
	body[index] = line
	return body
}

func TestStrategySetRefusesHostileResponses(t *testing.T) {
	if _, err := ParseStrategySet(setTrace(setBody...), "s-1"); err != nil {
		t.Fatalf("the valid base answer is refused: %v", err)
	}
	swapped := append([]string{setBody[1], setBody[0]}, setBody[2:]...)
	for name, response := range map[string][]byte{
		"truncated before end":               []byte("chronwarden/1\nrequest s-1\nstatus accepted\n" + strings.Join(setBody, "\n") + "\n"),
		"extra line after end":               append(setTrace(setBody...), []byte("extra\n")...),
		"wrong request id":                   []byte(strings.Replace(string(setTrace(setBody...)), "request s-1", "request other", 1)),
		"strategies out of order":            setTrace(swapped...),
		"strategy missing":                   setTrace(setBody[1:]...),
		"no overall line":                    setTrace(setBody[:5]...),
		"reason contradicts verdict":         setTrace(withLine(0, "strategy mutation domain-risk catalogue 1 verdict sufficient blocks no reason failed")...),
		"blocking sufficient verdict":        setTrace(withLine(0, "strategy mutation domain-risk catalogue 1 verdict sufficient blocks yes reason passed")...),
		"unknown reason token":               setTrace(withLine(0, "strategy mutation domain-risk catalogue 1 verdict sufficient blocks no reason fine")...),
		"unknown risk token":                 setTrace(withLine(0, "strategy mutation maybe-risk catalogue 1 verdict sufficient blocks no reason passed")...),
		"overall better than the strategies": setTrace(withLine(0, "strategy mutation domain-risk catalogue 1 verdict insufficient blocks yes reason failed")...),
		"unknown omitted reason":             setTrace(withLine(1, "omitted fault-injection catalogue 1 reason whim")...),
		"undocumented error code":            []byte("chronwarden/1\nrequest s-1\nstatus error\ncode made-up\nend\n"),
		"rejected status":                    []byte("chronwarden/1\nrequest s-1\nstatus rejected\ncode malformed\nend\n"),
	} {
		if result, err := ParseStrategySet(response, "s-1"); err == nil {
			t.Errorf("%s: accepted %+v", name, result)
		}
	}
}

func TestStrategySetRefusesBlockingOutsideRequiredMode(t *testing.T) {
	blocking := setTrace(
		"strategy mutation domain-risk catalogue 1 verdict insufficient blocks yes reason failed",
		"omitted fault-injection catalogue 1 reason not-selected",
		"omitted differential catalogue 1 reason not-selected",
		"omitted property catalogue 1 reason not-selected",
		"omitted fuzz catalogue 1 reason not-selected",
		"overall insufficient blocks yes")
	result, err := ParseStrategySet(blocking, "s-1")
	if err != nil {
		t.Fatalf("the consistent blocking answer is refused: %v", err)
	}
	if err := (StrategySetRequest{MutationGuard: "advisory"}).admits(result); err == nil {
		t.Error("blocking answer admitted under advisory mode")
	}
	if err := (StrategySetRequest{MutationGuard: "required"}).admits(result); err != nil {
		t.Errorf("blocking answer refused under required mode: %v", err)
	}
}
