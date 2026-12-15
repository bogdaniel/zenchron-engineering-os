package workerapi

import (
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Risk domains of a candidate's change (#1024), in the order they are reported. Unknown is a change, or a part of
// one, that no rule classifies or that could not be read: it fails safe and selects the mutation guard like any domain.
const (
	RiskSecurity    = "security"
	RiskPersistence = "persistence"
	RiskConcurrency = "concurrency"
	RiskCIPolicy    = "ci_policy"
	RiskUnknown     = "unknown"
)

// Mutation guard modes of the verification policy (#1024). Off records the risk only; advisory also runs the guard;
// required fails verification unless the guard killed every mutant or was not selected.
const (
	MutationGuardOff      = "off"
	MutationGuardAdvisory = "advisory"
	MutationGuardRequired = "required"
)

// Mutation guard outcomes (#1024).
const (
	GuardKilled      = "killed"
	GuardSurvived    = "survived"
	GuardUnsupported = "unsupported"
	GuardNotSelected = "not_selected"

	// MaxGuardMutants bounds the mutants one candidate's guard runs.
	MaxGuardMutants   = 3
	maxRiskReasonSize = 300
	maxRiskPathSize   = 256
)

var riskDomainOrder = []string{RiskSecurity, RiskPersistence, RiskConcurrency, RiskCIPolicy, RiskUnknown}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// RiskDomain is one domain a change touches and the first path that put it there; an unreadable change has no path.
type RiskDomain struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

// GuardMutant is one inverted if guard and whether verification detected it. A mutant whose verification ran out of
// time is neither killed nor survived: it is inconclusive.
type GuardMutant struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Killed   bool   `json:"killed"`
	TimedOut bool   `json:"timed_out,omitempty"`
}

// RiskVerification is the worker's risk classification of a candidate and its mutation guard outcome (#1024), for the
// exact commit it names.
type RiskVerification struct {
	Commit  string        `json:"commit"`
	Domains []RiskDomain  `json:"domains"`
	Guard   string        `json:"guard"`
	Reason  string        `json:"reason"`
	Mutants []GuardMutant `json:"mutants,omitempty"`
}

// ValidMutationGuardMode accepts the policy's modes.
func ValidMutationGuardMode(mode string) bool {
	return mode == MutationGuardOff || mode == MutationGuardAdvisory || mode == MutationGuardRequired
}

// Valid accepts a record whose names are known, whose paths stay inside the repository, and whose outcome agrees with
// its mutants.
func (risk RiskVerification) Valid() bool {
	if !commitPattern.MatchString(risk.Commit) || risk.Reason == "" || len(risk.Reason) > maxRiskReasonSize ||
		len(risk.Domains) > len(riskDomainOrder) || len(risk.Mutants) > MaxGuardMutants {
		return false
	}
	seen := map[string]bool{}
	for _, domain := range risk.Domains {
		if !slices.Contains(riskDomainOrder, domain.Name) || seen[domain.Name] ||
			domain.Path != "" && !ValidRiskPath(domain.Path) {
			return false
		}
		seen[domain.Name] = true
	}
	killed, survived := 0, 0
	for _, mutant := range risk.Mutants {
		if !ValidRiskPath(mutant.File) || mutant.Line < 1 || mutant.Killed && mutant.TimedOut {
			return false
		}
		if mutant.Killed {
			killed++
		} else if !mutant.TimedOut {
			survived++
		}
	}
	switch risk.Guard {
	case GuardKilled:
		return killed > 0 && killed == len(risk.Mutants)
	case GuardSurvived:
		return survived > 0
	case GuardUnsupported:
		return true
	case GuardNotSelected:
		return len(risk.Mutants) == 0
	}
	return false
}

// ValidRiskPath is a path a record can carry: inside the repository, at most 256 bytes, without a backslash.
func ValidRiskPath(name string) bool {
	return len(name) <= maxRiskPathSize && filepath.IsLocal(name) && !strings.ContainsRune(name, '\\')
}

// ponytail: path-token and keyword heuristic; add repository-declared, raise-only domains (.zenchron/verification.json)
// or #57 model edges when misses show up. Every changed file no rule classifies is unknown, so a miss fails safe.
var (
	securityTokens    = tokenSet("auth oauth access credential credentials secret secrets token tokens permission permissions delegation delegated sandbox session sessions crypto publication merge")
	persistenceTokens = tokenSet("migration migrations schema store stores state persistence")
	ciPolicyFiles     = tokenSet("agents.md claude.md codeowners file-size-exceptions.tsv")
	lowRiskSuffixes   = []string{".md", ".txt", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp"}
	concurrentGoLine  = regexp.MustCompile(`(^|[{;])\s*go\s+[\w(.]|\bsync\.|\batomic\.|\bchan\b|\bselect\s*\{`)
)

func tokenSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

// ClassifyChange names the risk domains of a change from its changed paths and the changed lines of its Go files
// (#1024). It is pure and deterministic: the same change always yields the same domains, each with the first path, in
// path order, that put it there. A path the record cannot carry still classifies, but leaves its domain without a path.
func ClassifyChange(files []string, changedGoLines map[string][]string) []RiskDomain {
	first := map[string]string{}
	mark := func(domain, name string) {
		if _, found := first[domain]; found {
			return
		}
		first[domain] = ""
		if ValidRiskPath(name) {
			first[domain] = name
		}
	}
	for _, name := range slices.Sorted(slices.Values(files)) {
		domains := fileDomains(name, changedGoLines[name])
		for _, domain := range domains {
			mark(domain, name)
		}
		if len(domains) == 0 && !lowRisk(name) {
			mark(RiskUnknown, name)
		}
	}
	var result []RiskDomain
	for _, domain := range riskDomainOrder {
		if name, found := first[domain]; found {
			result = append(result, RiskDomain{Name: domain, Path: name})
		}
	}
	return result
}

func fileDomains(name string, goLines []string) []string {
	lower := strings.ToLower(name)
	tokens := strings.FieldsFunc(lower, func(character rune) bool {
		return !(character >= 'a' && character <= 'z' || character >= '0' && character <= '9')
	})
	var domains []string
	if slices.ContainsFunc(tokens, func(token string) bool { return securityTokens[token] }) {
		domains = append(domains, RiskSecurity)
	}
	if path.Ext(lower) == ".sql" || slices.ContainsFunc(tokens, func(token string) bool { return persistenceTokens[token] }) {
		domains = append(domains, RiskPersistence)
	}
	if slices.ContainsFunc(goLines, concurrentGoLine.MatchString) {
		domains = append(domains, RiskConcurrency)
	}
	if strings.HasPrefix(lower, ".github/") || strings.HasPrefix(lower, ".zenchron/") ||
		strings.HasPrefix(lower, "scripts/check_") || ciPolicyFiles[path.Base(lower)] {
		domains = append(domains, RiskCIPolicy)
	}
	return domains
}

// lowRisk is documentation and images outside the policy files: the only change no domain needs.
func lowRisk(name string) bool {
	lower := strings.ToLower(name)
	return !ciPolicyFiles[path.Base(lower)] && slices.ContainsFunc(lowRiskSuffixes, func(suffix string) bool {
		return strings.HasSuffix(lower, suffix)
	})
}
