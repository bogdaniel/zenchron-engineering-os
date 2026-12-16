package chronwarden

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const receiptFixtureDir = "testdata/fixtures/review-receipt"

// parseReceiptRequest reads a shared request fixture back into a ReceiptRequest. It fails on a shape the Go model cannot
// express (a missing or repeated line, a malformed count), which are cases the core refuses.
func parseReceiptRequest(text string) (ReceiptRequest, error) {
	subject, err := parseReviewRequest(strings.Join(slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool {
		key, _, _ := strings.Cut(line, " ")
		return key == "finding" || key == "check" || key == "frozen-oracle-sha256" || key == "execution-receipt"
	}), "\n"))
	if err != nil {
		return ReceiptRequest{}, err
	}
	request := ReceiptRequest{Subject: subject.Subject}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		key, value, _ := strings.Cut(line, " ")
		if !slices.Contains([]string{"finding", "check", "frozen-oracle-sha256", "execution-receipt"}, key) {
			continue
		}
		if seen[key] {
			return ReceiptRequest{}, os.ErrInvalid
		}
		seen[key] = true
		t := strings.Fields(value)
		switch {
		case key == "finding" && len(t) == 1:
			request.Finding = t[0]
		case key == "check" && len(t) == 1:
			request.Check = t[0]
		case key == "frozen-oracle-sha256" && len(t) == 1:
			request.FrozenOracleSHA256 = t[0]
		case key == "execution-receipt" && len(t) == 18:
			counts := make([]uint32, 4)
			for i, raw := range t[14:] {
				n, err := strconv.ParseUint(raw, 10, 32)
				if err != nil || strconv.FormatUint(n, 10) != raw {
					return ReceiptRequest{}, os.ErrInvalid
				}
				counts[i] = uint32(n)
			}
			request.Receipt = ExecutionReceipt{t[0], t[1], t[2], t[3], t[4], t[5], t[6], t[7], t[8], t[9], t[10], t[11], t[12], t[13],
				counts[0], counts[1], counts[2], counts[3]}
		default:
			return ReceiptRequest{}, os.ErrInvalid
		}
	}
	if len(seen) != 4 {
		return ReceiptRequest{}, os.ErrInvalid
	}
	return request, nil
}

type receiptFixture struct {
	name, request, response string
	parsed                  *ReceiptRequest
}

func receiptFixtures(t *testing.T) []receiptFixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(receiptFixtureDir, "*.request"))
	if err != nil || len(paths) < 40 {
		t.Fatalf("found %d receipt fixtures, %v", len(paths), err)
	}
	var out []receiptFixture
	for _, path := range paths {
		request, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		response, err := os.ReadFile(strings.TrimSuffix(path, ".request") + ".response")
		if err != nil {
			t.Fatal(err)
		}
		fixture := receiptFixture{name: strings.TrimSuffix(filepath.Base(path), ".request"), request: string(request), response: string(response)}
		if parsed, err := parseReceiptRequest(fixture.request); err == nil {
			fixture.parsed = &parsed
		}
		out = append(out, fixture)
	}
	return out
}

func TestReceiptEncodeReproducesEveryFixtureTheCoreAccepts(t *testing.T) {
	accepted := 0
	for _, fixture := range receiptFixtures(t) {
		isAccepted := strings.Contains(fixture.response, "\nstatus accepted\n")
		if fixture.parsed == nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the Go model cannot express it", fixture.name)
			}
			continue
		}
		got, err := fixture.parsed.Encode()
		if err != nil {
			if isAccepted {
				t.Errorf("%s: the core accepts it but the encoder refuses: %v", fixture.name, err)
			}
			continue
		}
		if !slices.Equal(sortedLines(string(got)), sortedLines(fixture.request)) {
			t.Errorf("%s: encoded\n%s\nfixture\n%s", fixture.name, got, fixture.request)
		}
		if isAccepted {
			accepted++
		}
	}
	if accepted < 8 {
		t.Fatalf("only %d accepted fixtures were round-tripped", accepted)
	}
}

func TestEveryReceiptResponseFixtureParsesAndIsAdmitted(t *testing.T) {
	admitted := 0
	for _, fixture := range receiptFixtures(t) {
		result, err := ParseReceiptResult([]byte(fixture.response), "req-1")
		if err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		if result.Status != "accepted" {
			if result.Code == "" {
				t.Errorf("%s: a refusal without a code", fixture.name)
			}
			continue
		}
		if fixture.parsed == nil {
			t.Errorf("%s: accepted but not expressible", fixture.name)
			continue
		}
		if err := fixture.parsed.Receipt.admits(result.Result); err != nil {
			t.Errorf("%s: %v", fixture.name, err)
			continue
		}
		admitted++
	}
	if admitted < 8 {
		t.Fatalf("only %d results were admitted", admitted)
	}
}

func TestReceiptResultFailsClosed(t *testing.T) {
	ok := "chronwarden/1\nrequest req-1\nstatus accepted\nreceipt disproven\nend\n"
	for name, data := range map[string]string{
		"unknown result":    strings.Replace(ok, "disproven", "approved", 1),
		"no result":         strings.Replace(ok, "receipt disproven\n", "", 1),
		"extra line":        strings.Replace(ok, "end", "verdict approve\nend", 1),
		"two results":       strings.Replace(ok, "receipt disproven\n", "receipt disproven\nreceipt confirmed\n", 1),
		"another request":   strings.Replace(ok, "req-1", "req-2", 1),
		"an error w/o code": "chronwarden/1\nrequest req-1\nstatus error\nend\n",
	} {
		if got, err := ParseReceiptResult([]byte(data), "req-1"); err == nil {
			t.Errorf("%s: parsed %+v", name, got)
		}
	}
}

// A result no receipt of this outcome can yield is refused, so a substituted binary cannot turn a failed or partial run
// into a disproof or a pass into a confirmation.
func TestReceiptAdmissionRefusesImpossibleResults(t *testing.T) {
	full := ExecutionReceipt{Outcome: "passed", Discovered: 3, Executed: 3}
	for name, test := range map[string]struct {
		receipt ExecutionReceipt
		result  string
	}{
		"a failed run disproves":          {ExecutionReceipt{Outcome: "failed", Discovered: 3, Executed: 3}, "disproven"},
		"an error disproves":              {ExecutionReceipt{Outcome: "error", Discovered: 3, Executed: 3}, "disproven"},
		"a skipped suite disproves":       {ExecutionReceipt{Outcome: "passed", Discovered: 3, Executed: 2, Skipped: 1}, "disproven"},
		"an ignored suite disproves":      {ExecutionReceipt{Outcome: "passed", Discovered: 3, Executed: 3, Ignored: 1}, "disproven"},
		"an empty suite disproves":        {ExecutionReceipt{Outcome: "passed"}, "disproven"},
		"a pass confirms":                 {full, "confirmed"},
		"a failure with no run confirms":  {ExecutionReceipt{Outcome: "failed", Discovered: 3}, "confirmed"},
		"an executed failure is untested": {ExecutionReceipt{Outcome: "failed", Discovered: 3, Executed: 1, Skipped: 2}, "not-tested"},
	} {
		if err := test.receipt.admits(test.result); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
	for _, ok := range []struct {
		receipt ExecutionReceipt
		result  string
	}{{full, "disproven"}, {ExecutionReceipt{Outcome: "failed", Discovered: 3, Executed: 1, Skipped: 2}, "confirmed"},
		{ExecutionReceipt{Outcome: "passed", Discovered: 3, Executed: 2, Skipped: 1}, "not-tested"}} {
		if err := ok.receipt.admits(ok.result); err != nil {
			t.Errorf("%+v %s: %v", ok.receipt, ok.result, err)
		}
	}
}

func TestReceiptEncodeRefusesWhatCannotBeSent(t *testing.T) {
	base := func() ReceiptRequest {
		fixture := receiptFixtures(t)[0]
		if fixture.parsed == nil {
			t.Fatal("first fixture is not expressible")
		}
		return *fixture.parsed
	}
	for name, change := range map[string]func(*ReceiptRequest){
		"a count above the bound":   func(r *ReceiptRequest) { r.Receipt.Discovered = maxReceiptCount + 1 },
		"a spaced executor":         func(r *ReceiptRequest) { r.Receipt.Executor = "a b" },
		"an empty digest":           func(r *ReceiptRequest) { r.Receipt.OutputSHA256 = "" },
		"an injected receipt line":  func(r *ReceiptRequest) { r.Receipt.ID = "r\nend" },
		"a subject of another mode": func(r *ReceiptRequest) { r.Mode = "merge" },
	} {
		request := base()
		change(&request)
		if _, err := request.Encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}
