package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The review-select-strategies wire contract (#35). Chronwarden selects the verification strategy a change's risk requires and
// judges the mutation guard outcome the host observed for it. The host reads the impact, enforces the guard mode it compiled from
// policy, runs the mutants and reports them; this file encodes those facts and admits only a selection and verdict that the
// request supports. Only the mutation strategy is in this command's vocabulary.

const (
	mutationSpec    = "mutation-spec 1 max-mutants 3"
	maxGuardSites   = 3
	maxMutantPath   = 256
	verdictGated    = "sufficient"
	verdictBlocking = "insufficient"
	verdictUnable   = "unable"
)

var (
	mutationGuardModes = []string{"off", "advisory", "required"}
	verificationStates = []string{"passed", "failed", "not-configured"}
	guardRuns          = []string{"ran", "skipped", "rewritten", "no-sites", "no-host-groups"}
	mutantOutcomes     = []string{"killed", "survived", "timed-out"}
	strategyBases      = []string{"mode-off", "no-risk-domain", "domain-risk", "unknown-risk"}
)

// MutantResult is one mutant the host ran: File is a repository path, Line its 1-based line, Result one of mutantOutcomes.
type MutantResult struct {
	File   string
	Line   int
	Result string
}

// StrategyRequest is a review-select-strategies request. GuardEvidence is the commit the admitted guard outcome was produced
// for, or empty when there is none. ImpactStatus is empty for a missing classification, which is unknown risk.
type StrategyRequest struct {
	Request       string
	Head          string
	MutationGuard string
	ImpactStatus  string
	Impact        []string
	Verification  string
	GuardRun      string
	GuardSites    int
	VMGroups      bool
	GuardEvidence string
	Mutants       []MutantResult
}

// StrategyVerdict is a validated review-select-strategies response. Strategy is "none" or "mutation"; Basis is the reason it was
// selected or not; Guard is set only for a mutation strategy; Verdict is "sufficient", "insufficient" or "unable".
type StrategyVerdict struct {
	Status   string
	Code     string
	Strategy string
	Basis    string
	Guard    string
	Verdict  string
	Reason   string
}

// Encode renders the request exactly as the protocol specifies, refusing what the core would refuse before anything runs.
func (request StrategyRequest) Encode() ([]byte, error) {
	if !isHex(request.Head, 40) && !isHex(request.Head, 64) {
		return nil, errors.New("chronwarden: select-strategies needs a full lowercase commit id")
	}
	if !slices.Contains(mutationGuardModes, request.MutationGuard) || !slices.Contains(verificationStates, request.Verification) ||
		!slices.Contains(guardRuns, request.GuardRun) {
		return nil, errors.New("chronwarden: select-strategies has an unknown guard mode, verification or guard run")
	}
	if err := request.checkGuardSites(); err != nil {
		return nil, err
	}
	if request.GuardEvidence != "" && !isHex(request.GuardEvidence, 40) && !isHex(request.GuardEvidence, 64) {
		return nil, errors.New("chronwarden: guard evidence must be a full lowercase commit id or empty")
	}
	impact, err := request.impactFields()
	if err != nil {
		return nil, err
	}
	fields := [][2]string{{"request", request.Request}, {"head", request.Head}, {"mutation-guard", request.MutationGuard}}
	if request.ImpactStatus != "" {
		fields = append(fields, [2]string{"impact-status", request.ImpactStatus})
	}
	evidence := request.GuardEvidence
	if evidence == "" {
		evidence = "none"
	}
	fields = append(fields, impact...)
	fields = append(fields, [2]string{"verification", request.Verification}, [2]string{"guard-run", request.GuardRun},
		[2]string{"guard-sites", strconv.Itoa(request.GuardSites)}, [2]string{"vm-groups", yesNo(request.VMGroups)},
		[2]string{"guard-evidence", evidence})
	mutants, err := request.mutantLines()
	if err != nil {
		return nil, err
	}
	return encode(fields, mutants)
}

func (request StrategyRequest) checkGuardSites() error {
	if request.GuardSites < 0 || request.GuardSites > maxGuardSites {
		return fmt.Errorf("chronwarden: guard sites must be 0 to %d", maxGuardSites)
	}
	if (request.GuardRun == "ran") != (request.GuardSites > 0) {
		return errors.New("chronwarden: a guard run needs at least one site, and every other run needs none")
	}
	return nil
}

// impactFields emits the impact-status domains as fields, in the canonical place after the status. Domains are only valid for
// a classified impact, and a repeated domain is refused.
func (request StrategyRequest) impactFields() ([][2]string, error) {
	if request.ImpactStatus != "" && !slices.Contains(impactStatuses, request.ImpactStatus) {
		return nil, fmt.Errorf("chronwarden: unknown impact status %q", request.ImpactStatus)
	}
	if request.ImpactStatus != "classified" && len(request.Impact) != 0 {
		return nil, errors.New("chronwarden: domains belong only to a classified impact")
	}
	var fields [][2]string
	seen := map[string]bool{}
	for _, domain := range request.Impact {
		if !slices.Contains(impactDomains, domain) || seen[domain] {
			return nil, fmt.Errorf("chronwarden: impact domain %q is unknown or repeated", domain)
		}
		seen[domain] = true
		fields = append(fields, [2]string{"impact", domain})
	}
	return fields, nil
}

func (request StrategyRequest) mutantLines() ([]string, error) {
	if len(request.Mutants) == 0 {
		return nil, nil
	}
	if request.GuardRun != "ran" {
		return nil, errors.New("chronwarden: mutant results are valid only for a guard run")
	}
	if len(request.Mutants) > request.GuardSites {
		return nil, errors.New("chronwarden: more mutant results than guard sites")
	}
	var lines []string
	for _, mutant := range request.Mutants {
		if !validMutantPath(mutant.File) || mutant.Line < 1 || !slices.Contains(mutantOutcomes, mutant.Result) {
			return nil, fmt.Errorf("chronwarden: invalid mutant result for %q", mutant.File)
		}
		lines = append(lines, fmt.Sprintf("mutant %s %d %s", mutant.File, mutant.Line, mutant.Result))
	}
	return lines, nil
}

// validMutantPath is a repository-relative path of at most 256 bytes with no whitespace, control characters or leading slash.
func validMutantPath(file string) bool {
	return len(file) <= maxMutantPath && validToken(file) && !strings.HasPrefix(file, "/")
}

// ParseStrategies validates a review-select-strategies response to the request with the given id.
func ParseStrategies(data []byte, request string) (StrategyVerdict, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return StrategyVerdict{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return StrategyVerdict{Status: status, Code: code}, err
	}
	if len(body) < 4 || body[0] != mutationSpec {
		return StrategyVerdict{}, errors.New("chronwarden: strategy response lacks the mutation spec line")
	}
	verdict := StrategyVerdict{Status: status}
	strategy, ok := strings.CutPrefix(body[1], "strategy ")
	basis, selectedBasis := strings.CutPrefix(strategy, "none ")
	verdict.Strategy = "none"
	if !selectedBasis {
		basis, _ = strings.CutPrefix(strategy, "mutation ")
		verdict.Strategy = "mutation"
	}
	if !ok || !slices.Contains(strategyBases, basis) || (verdict.Strategy == "none") != (basis == "mode-off" || basis == "no-risk-domain") {
		return StrategyVerdict{}, fmt.Errorf("chronwarden: malformed strategy line %q", body[1])
	}
	verdict.Basis = basis
	rest := body[2:]
	if verdict.Strategy == "mutation" {
		guard, ok := strings.CutPrefix(rest[0], "guard ")
		if !ok || !slices.Contains([]string{"killed", "survived", "unsupported", "none"}, guard) {
			return StrategyVerdict{}, fmt.Errorf("chronwarden: malformed guard line %q", rest[0])
		}
		verdict.Guard = guard
		rest = rest[1:]
	}
	if len(rest) != 2 {
		return StrategyVerdict{}, errors.New("chronwarden: strategy response needs a verdict and a reason")
	}
	verdictValue, ok := strings.CutPrefix(rest[0], "verdict ")
	if !ok || !slices.Contains([]string{verdictGated, verdictBlocking, verdictUnable}, verdictValue) {
		return StrategyVerdict{}, fmt.Errorf("chronwarden: malformed verdict line %q", rest[0])
	}
	reason, ok := strings.CutPrefix(rest[1], "reason ")
	if !ok || !validToken(reason) {
		return StrategyVerdict{}, fmt.Errorf("chronwarden: malformed reason line %q", rest[1])
	}
	verdict.Verdict, verdict.Reason = verdictValue, reason
	return verdict, nil
}

// SelectStrategies runs "binary review select-strategies" once, under the same bounds and fail-closed rules as Decide. A nil
// error does not make the verdict usable: callers must require Status "accepted" and a sufficient verdict.
func SelectStrategies(ctx context.Context, binary *Binary, request StrategyRequest) (StrategyVerdict, error) {
	encoded, err := request.Encode()
	if err != nil {
		return StrategyVerdict{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "select-strategies"}, encoded)
	if err != nil {
		return StrategyVerdict{}, err
	}
	verdict, err := ParseStrategies(stdout, request.Request)
	if err != nil {
		return StrategyVerdict{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[verdict.Status] != exitCode {
		return StrategyVerdict{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, verdict.Status)
	}
	if verdict.Status == "accepted" {
		if err := request.admits(verdict); err != nil {
			return StrategyVerdict{}, err
		}
	}
	return verdict, nil
}

// selectsGuard is the selection rule the host can check from its own request: a guard that is not off is selected by any
// domain and by any impact that is not classified (unknown risk).
func (request StrategyRequest) selectsGuard() (bool, string) {
	if request.ImpactStatus != "classified" {
		return true, "unknown-risk"
	}
	return len(request.Impact) > 0, "domain-risk"
}

// admits checks that the verdict is one this request supports. A required guard never yields "sufficient" without a killed
// outcome of its own for this head; a killed or survived guard must be backed by the mutants the request carried.
func (request StrategyRequest) admits(verdict StrategyVerdict) error {
	if request.MutationGuard == "off" {
		if verdict.Strategy != "none" || verdict.Basis != "mode-off" || verdict.Verdict != verdictGated {
			return errors.New("chronwarden: mode off must select nothing and never block")
		}
		return nil
	}
	selected, basis := request.selectsGuard()
	if !selected {
		if verdict.Strategy != "none" || verdict.Basis != "no-risk-domain" || verdict.Verdict != verdictGated {
			return errors.New("chronwarden: a classified change with no domain selects nothing")
		}
		return nil
	}
	if verdict.Strategy != "mutation" || verdict.Basis != basis {
		return fmt.Errorf("chronwarden: the guard must be selected for %s, got %s %s", basis, verdict.Strategy, verdict.Basis)
	}
	if request.MutationGuard == "advisory" {
		if verdict.Verdict != verdictGated {
			return errors.New("chronwarden: an advisory guard never blocks")
		}
		return nil
	}
	if request.GuardRun == "skipped" && request.Verification == "passed" {
		return errors.New("chronwarden: a skipped guard under required is a refusal, not a verdict")
	}
	if verdict.Guard == "killed" && !request.killedByMutants() {
		return errors.New("chronwarden: a killed guard must be backed by every guard site killed")
	}
	if verdict.Guard == "survived" && !slices.ContainsFunc(request.Mutants, func(m MutantResult) bool { return m.Result == "survived" }) {
		return errors.New("chronwarden: a survived guard must be backed by a surviving mutant")
	}
	return request.admitsRequiredVerdict(verdict)
}

// admitsRequiredVerdict applies the required-mode table: verification first, then evidence for the head, then the guard.
func (request StrategyRequest) admitsRequiredVerdict(verdict StrategyVerdict) error {
	if request.Verification != "passed" {
		if verdict.Verdict != verdictBlocking {
			return fmt.Errorf("chronwarden: verification %s must be insufficient", request.Verification)
		}
		return nil
	}
	if request.GuardEvidence != request.Head {
		if verdict.Verdict != verdictUnable {
			return errors.New("chronwarden: no guard outcome for this head must be unable")
		}
		return nil
	}
	killed := verdict.Guard == "killed"
	if killed && verdict.Verdict != verdictGated || !killed && verdict.Verdict == verdictGated {
		return fmt.Errorf("chronwarden: guard %s must not be %s", verdict.Guard, verdict.Verdict)
	}
	return nil
}

// killedByMutants is true only when every guard site was run and every reported mutant was killed.
func (request StrategyRequest) killedByMutants() bool {
	if request.GuardRun != "ran" || len(request.Mutants) != request.GuardSites {
		return false
	}
	return !slices.ContainsFunc(request.Mutants, func(m MutantResult) bool { return m.Result != "killed" })
}
