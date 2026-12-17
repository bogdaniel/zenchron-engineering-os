package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The review discover-verification wire contract (#56). Chronwarden names the tests and verification strategies that apply to a
// change, from the changed paths, the host's complete listing and its test-mapping rules. Nothing runs here, and an unmapped path is
// never counted as covered. This file encodes the request, runs the command and admits only an answer that is for the inventory sent,
// covers exactly the changed paths and is internally consistent. The selection rules stay Chronwarden's.

const discoverIndexVersion = "1"

var (
	discoverGuards      = []string{"off", "advisory", "required"}
	discoverListings    = []string{"complete", "truncated", "over-bound"}
	discoverChangeKinds = []string{"add", "modify", "delete", "rename"}
	discoverStatuses    = []string{"covered", "unmapped", "unknown"}
	discoverFullReasons = []string{"build-config", "unmapped", "unknown", "no-changes"}
	discoverRisks       = []string{"domain-risk", "unknown-risk"}
	discoverOrigins     = []string{"convention", "mapped"}
	discoverErrors      = []string{"duplicate-field", "duplicate-path", "invalid-field", "invalid-path", "missing-field",
		"unknown-field", "too-many-files", "too-many-rules", "too-large", "malformed", "missing-end", "trailing-data", "not-utf8"}
)

// VerificationChange is one changed path. Kind is "add", "modify", "delete" or "rename"; Path is the path (the old path for a rename),
// and NewPath is set only for a rename.
type VerificationChange struct{ Kind, Path, NewPath string }

// PathRule maps every changed path under Prefix to the host's test command Selector.
type PathRule struct{ Prefix, Selector string }

// GoChangeLine carries the changed text of Go change Change (1-based, in change order).
type GoChangeLine struct {
	Change int
	Text   string
}

// DiscoverRequest is one change set against the host's listing. ListingStatus is "complete", "truncated" or "over-bound"; Files is
// the listing and is sent only with a complete listing.
type DiscoverRequest struct {
	Request, MutationGuard, InventoryVersion, ListingStatus string
	Files                                                   []string
	Rules                                                   []PathRule
	Changes                                                 []VerificationChange
	GoLines                                                 []GoChangeLine
}

// StrategyRisk is one strategy the change requires and the risk domain that requires it.
type StrategyRisk struct{ Name, Risk string }

// SelectedTest is one selected test command and whether a convention or a host rule selected it.
type SelectedTest struct{ Selector, Origin string }

// ChangeVerdict is the answer for one changed path. Note is set for a Rust path whose inline tests cannot be seen.
type ChangeVerdict struct {
	Kind, Path, Status string
	Note               bool
	Strategies         []StrategyRisk
	SelectedTests      []SelectedTest
}

// DiscoverVerdict is a validated response. Status is "accepted" or "error"; Code is set unless accepted. An accepted answer sets
// every other field: Scope is "selective" or "full" (FullReasons only for full), Changes are sorted by path, and RemovedTests,
// Unmapped and Unknown list the paths the answer names in those roles.
type DiscoverVerdict struct {
	Status, Code, InventoryVersion, Scope string
	FullReasons                           []string
	Changes                               []ChangeVerdict
	RemovedTests, Unmapped, Unknown       []string
	SelectedCount                         int
}

// Encode renders the request exactly as the protocol specifies. Only token and text shape is checked here; semantic refusals come from the core.
func (request DiscoverRequest) Encode() ([]byte, error) {
	if request.Request == "-" || !validToken(request.Request) {
		return nil, errors.New("chronwarden: discover-verification needs a request id other than \"-\"")
	}
	lines, err := request.bodyLines()
	if err != nil {
		return nil, err
	}
	return encode([][2]string{{"request", request.Request}, {"mutation-guard", request.MutationGuard},
		{"inventory-version", request.InventoryVersion}, {"listing-status", request.ListingStatus}}, lines)
}

// bodyLines renders the listing, rules, changes and Go lines in the order the fixtures use.
func (request DiscoverRequest) bodyLines() ([]string, error) {
	var lines []string
	for _, path := range request.Files {
		line, err := traceLine("file", path)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, rule := range request.Rules {
		if !printableText(rule.Selector) {
			return nil, fmt.Errorf("chronwarden: rule selector %q is not printable", rule.Selector)
		}
		line, err := traceLine("rule", rule.Prefix)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line+" "+rule.Selector)
	}
	for _, change := range request.Changes {
		line, err := change.line()
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, goLine := range request.GoLines {
		if !printableText(goLine.Text) {
			return nil, fmt.Errorf("chronwarden: go-line %d text is not printable", goLine.Change)
		}
		lines = append(lines, "go-line "+strconv.Itoa(goLine.Change)+" "+goLine.Text)
	}
	return lines, nil
}

// line renders "change <kind> <path>", or "change rename <old> <new>". A new path is refused for any other kind.
func (change VerificationChange) line() (string, error) {
	if change.Kind != "rename" {
		if change.NewPath != "" {
			return "", fmt.Errorf("chronwarden: only a rename carries a new path, got %q", change.NewPath)
		}
		return traceLine("change", change.Kind, change.Path)
	}
	return traceLine("change", change.Kind, change.Path, change.NewPath)
}

// printableText is printable ASCII, spaces included, for the free text of go-line and rule selectors.
func printableText(text string) bool {
	return text != "" && !strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' })
}

// ParseDiscovery validates a discover-verification response to the request with the given id.
func ParseDiscovery(data []byte, request string) (DiscoverVerdict, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return DiscoverVerdict{}, err
	}
	switch status {
	case "accepted":
		verdict, err := parseDiscoverBody(body)
		verdict.Status = status
		return verdict, err
	case "error":
		code, err := failureCodeIn(body, discoverErrors)
		return DiscoverVerdict{Status: status, Code: code}, err
	}
	return DiscoverVerdict{}, fmt.Errorf("chronwarden: discover-verification cannot answer status %q", status)
}

// admits requires the answer to be for the inventory sent, to cover exactly the changed paths with their kinds, and to call every
// path unknown when the listing is not a complete, non-empty one.
// ponytail: shape-and-coverage admission only; the core's classification rules are not re-derived here, so re-derive them before a host acts on the status.
func (request DiscoverRequest) admits(verdict DiscoverVerdict) error {
	if verdict.InventoryVersion != request.InventoryVersion {
		return fmt.Errorf("chronwarden: inventory %s answered for %s", verdict.InventoryVersion, request.InventoryVersion)
	}
	listed := request.ListingStatus == "complete" && len(request.Files) > 0
	want := map[string]string{}
	for _, change := range request.Changes {
		path := change.Path
		if change.Kind == "rename" {
			path = change.NewPath
		}
		want[path] = change.Kind
	}
	if len(verdict.Changes) != len(want) {
		return fmt.Errorf("chronwarden: %d changes answered for %d requested", len(verdict.Changes), len(want))
	}
	for _, change := range verdict.Changes {
		kind, ok := want[change.Path]
		if !ok || kind != change.Kind || (!listed && change.Status != "unknown") {
			return fmt.Errorf("chronwarden: change %s %s is not answered as requested", change.Kind, change.Path)
		}
	}
	return nil
}

// DiscoverVerification runs "binary review discover-verification" once, under the shared bounds and fail-closed rules. A nil error
// does not mean a path is covered beyond what the answer names: it is the selection Chronwarden made, which the host still runs.
func DiscoverVerification(ctx context.Context, binary *Binary, request DiscoverRequest) (DiscoverVerdict, error) {
	encoded, err := request.Encode()
	if err != nil {
		return DiscoverVerdict{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "discover-verification"}, encoded)
	if err != nil {
		return DiscoverVerdict{}, err
	}
	result, err := ParseDiscovery(stdout, request.Request)
	if err != nil {
		return DiscoverVerdict{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return DiscoverVerdict{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := request.admits(result); err != nil {
			return DiscoverVerdict{}, err
		}
	}
	return result, nil
}

// lineCursor reads the body in the order the protocol writes it, so a missing, misplaced or extra line is refused.
type lineCursor struct{ lines []string }

// take consumes the next line when it starts with prefix and returns the rest of it.
func (cursor *lineCursor) take(prefix string) (string, bool) {
	if len(cursor.lines) == 0 || !strings.HasPrefix(cursor.lines[0], prefix) {
		return "", false
	}
	rest := cursor.lines[0][len(prefix):]
	cursor.lines = cursor.lines[1:]
	return rest, true
}

// required consumes the next line, which must start with prefix.
func (cursor *lineCursor) required(prefix string) (string, error) {
	rest, ok := cursor.take(prefix)
	if !ok {
		return "", fmt.Errorf("chronwarden: discover-verification missing %q", strings.TrimSpace(prefix))
	}
	return rest, nil
}

// all consumes every following line with the prefix.
func (cursor *lineCursor) all(prefix string) []string {
	var rests []string
	for rest, ok := cursor.take(prefix); ok; rest, ok = cursor.take(prefix) {
		rests = append(rests, rest)
	}
	return rests
}

// parseDiscoverBody reads the header, the full-reason lines, one block per change, then the removed, unmapped and unknown paths
// and the selected count. The unmapped and unknown lists and the count must agree with the changes they summarise.
func parseDiscoverBody(body []string) (DiscoverVerdict, error) {
	cursor := &lineCursor{lines: body}
	version, err := cursor.required("index-version ")
	if err != nil || version != discoverIndexVersion {
		return DiscoverVerdict{}, fmt.Errorf("chronwarden: discover-verification index version %q", version)
	}
	result := DiscoverVerdict{}
	if result.InventoryVersion, err = cursor.required("inventory-version "); err != nil || !isCanonicalDecimal(result.InventoryVersion) {
		return DiscoverVerdict{}, fmt.Errorf("chronwarden: discover-verification inventory version %q", result.InventoryVersion)
	}
	if result.Scope, err = cursor.required("scope "); err != nil || (result.Scope != "selective" && result.Scope != "full") {
		return DiscoverVerdict{}, fmt.Errorf("chronwarden: discover-verification scope %q", result.Scope)
	}
	result.FullReasons = cursor.all("full-reason ")
	if (result.Scope == "full") != (len(result.FullReasons) > 0) || !allIn(result.FullReasons, discoverFullReasons) {
		return DiscoverVerdict{}, errors.New("chronwarden: discover-verification full reasons contradict the scope")
	}
	for text, ok := cursor.take("change "); ok; text, ok = cursor.take("change ") {
		change, err := parseChangeBlock(cursor, text)
		if err != nil {
			return DiscoverVerdict{}, err
		}
		if n := len(result.Changes); n > 0 && change.Path <= result.Changes[n-1].Path {
			return DiscoverVerdict{}, fmt.Errorf("chronwarden: change %q is out of order or repeated", change.Path)
		}
		result.Changes = append(result.Changes, change)
	}
	result.RemovedTests = cursor.all("removed-test ")
	result.Unmapped = cursor.all("unmapped ")
	result.Unknown = cursor.all("unknown ")
	count, err := cursor.required("selected-count ")
	if err != nil || !isCanonicalDecimal(count) || len(cursor.lines) != 0 {
		return DiscoverVerdict{}, fmt.Errorf("chronwarden: discover-verification selected-count %q or trailing lines", count)
	}
	if result.SelectedCount, err = strconv.Atoi(count); err != nil {
		return DiscoverVerdict{}, fmt.Errorf("chronwarden: selected-count %q: %w", count, err)
	}
	if err := checkSummaries(result); err != nil {
		return DiscoverVerdict{}, err
	}
	return result, nil
}

// parseChangeBlock reads "<kind> <path> <status>" and the note, strategy and select lines that belong to that path.
func parseChangeBlock(cursor *lineCursor, text string) (ChangeVerdict, error) {
	fields := strings.Split(text, " ")
	if len(fields) != 3 || !slices.Contains(discoverChangeKinds, fields[0]) || !validToken(fields[1]) || !slices.Contains(discoverStatuses, fields[2]) {
		return ChangeVerdict{}, fmt.Errorf("chronwarden: malformed change line %q", text)
	}
	change := ChangeVerdict{Kind: fields[0], Path: fields[1], Status: fields[2]}
	if note, ok := cursor.take("note "); ok {
		if note != change.Path+" rust-inline-tests-unseen" {
			return ChangeVerdict{}, fmt.Errorf("chronwarden: note %q does not belong to %s", note, change.Path)
		}
		change.Note = true
	}
	for rest, ok := cursor.take("strategy "); ok; rest, ok = cursor.take("strategy ") {
		strategy, err := parseOwnedLine(rest, change.Path, 2)
		if err != nil || !slices.Contains(strategyOrder, strategy[0]) || !slices.Contains(discoverRisks, strategy[1]) {
			return ChangeVerdict{}, fmt.Errorf("chronwarden: malformed strategy line for %s", change.Path)
		}
		change.Strategies = append(change.Strategies, StrategyRisk{Name: strategy[0], Risk: strategy[1]})
	}
	for rest, ok := cursor.take("select "); ok; rest, ok = cursor.take("select ") {
		selection, err := parseOwnedLine(rest, change.Path, 2)
		if err != nil || !validToken(selection[0]) || !slices.Contains(discoverOrigins, selection[1]) {
			return ChangeVerdict{}, fmt.Errorf("chronwarden: malformed select line for %s", change.Path)
		}
		change.SelectedTests = append(change.SelectedTests, SelectedTest{Selector: selection[0], Origin: selection[1]})
	}
	return change, nil
}

// parseOwnedLine splits "<path> <a> <b>" after a prefix and requires the path to be the one the block is about.
func parseOwnedLine(rest, path string, values int) ([]string, error) {
	fields := strings.Split(rest, " ")
	if len(fields) != values+1 || fields[0] != path {
		return nil, fmt.Errorf("line %q does not belong to %s", rest, path)
	}
	return fields[1:], nil
}

// checkSummaries requires the unmapped and unknown lists, and the selected count, to agree with the change blocks.
func checkSummaries(result DiscoverVerdict) error {
	var unmapped, unknown []string
	selectors := map[string]bool{}
	for _, change := range result.Changes {
		switch change.Status {
		case "unmapped":
			unmapped = append(unmapped, change.Path)
		case "unknown":
			unknown = append(unknown, change.Path)
		}
		for _, selection := range change.SelectedTests {
			selectors[selection.Selector] = true
		}
	}
	if !slices.Equal(result.Unmapped, unmapped) || !slices.Equal(result.Unknown, unknown) {
		return errors.New("chronwarden: discover-verification unmapped or unknown lines contradict the changes")
	}
	if result.SelectedCount != len(selectors) {
		return fmt.Errorf("chronwarden: selected-count %d, the selections name %d", result.SelectedCount, len(selectors))
	}
	return nil
}

func allIn(values, allowed []string) bool {
	return !slices.ContainsFunc(values, func(value string) bool { return !slices.Contains(allowed, value) })
}

// isCanonicalDecimal is digits with no leading zero, the only form the core writes.
func isCanonicalDecimal(value string) bool {
	return isDigits(value) && (value == "0" || value[0] != '0')
}
