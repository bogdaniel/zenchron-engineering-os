package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// The frozen oracle is the independently authored, independently finalized test artifact that protected execution
// runs against a candidate (#1040). Its bytes, intent, check and finding lineage are fixed by a digest the host
// computes; a candidate or its producer can neither replace nor edit it. Changing an oracle creates a new version.
const (
	oracleRunnerGoTest = "go-test"
	oracleDraft        = "draft"
	oracleFinalized    = "finalized"

	// ponytail: oracles share one state file (64 KiB each against the 64 MiB limit, so about 700); move the bytes to
	// content-addressed files when that limit is reached. Nothing deletes an oracle: retention is forever until the
	// disposition work in #1040 lands.
	maxOracleContentBytes = 64 << 10
	maxOracleIntentBytes  = 8 << 10
	maxOraclePathBytes    = 200
	maxOracleTests        = 100

	oracleDigestDomain = "zenchron/frozen-oracle/1\n"
)

var (
	errOracleInvalid          = errors.New("frozen oracle is invalid")
	errOracleExists           = errors.New("frozen oracle already exists")
	errOracleNotFound         = errors.New("frozen oracle was not found")
	errOracleFinalized        = errors.New("frozen oracle is already finalized")
	errOracleSelfFinalization = errors.New("an oracle cannot be finalized by its author")
	errOracleSuperseded       = errors.New("frozen oracle version is already superseded")

	// goTestName is a Go test function name: Test, optionally followed by something that does not start lowercase.
	goTestName = regexp.MustCompile(`^Test([A-Z0-9_][A-Za-z0-9_]*)?$`)
)

type frozenOracle struct {
	ID             string     `json:"id"`
	Version        int        `json:"version"`
	Supersedes     string     `json:"supersedes,omitempty"`
	Repository     string     `json:"repository"`
	CheckID        string     `json:"check_id"`
	FindingLineage string     `json:"finding_lineage"`
	Runner         string     `json:"runner"`
	Path           string     `json:"path"`
	Intent         string     `json:"intent"`
	Tests          []string   `json:"tests"`
	Content        []byte     `json:"content"`
	Digest         string     `json:"digest"`
	Author         string     `json:"author"`
	CreatedAt      time.Time  `json:"created_at"`
	State          string     `json:"state"`
	FinalizedBy    string     `json:"finalized_by,omitempty"`
	FinalizedAt    *time.Time `json:"finalized_at,omitempty"`
}

// oracleDraftInput is everything an author supplies. Identity, version, digest and state are the host's.
type oracleDraftInput struct {
	Repository     string   `json:"repository"`
	CheckID        string   `json:"check_id"`
	FindingLineage string   `json:"finding_lineage"`
	Runner         string   `json:"runner"`
	Path           string   `json:"path"`
	Intent         string   `json:"intent"`
	Tests          []string `json:"tests"`
	Content        []byte   `json:"content"`
	Supersedes     string   `json:"supersedes,omitempty"`
}

// oracleDigest is the SHA-256 over a domain tag and the canonical JSON of every field that defines the oracle. The
// author, version and state are not part of it: the same bytes are the same oracle whoever wrote them.
func oracleDigest(input oracleDraftInput) string {
	encoded, err := json.Marshal(struct {
		Repository     string   `json:"repository"`
		CheckID        string   `json:"check_id"`
		FindingLineage string   `json:"finding_lineage"`
		Runner         string   `json:"runner"`
		Path           string   `json:"path"`
		Intent         string   `json:"intent"`
		Tests          []string `json:"tests"`
		Content        []byte   `json:"content"`
	}{input.Repository, input.CheckID, input.FindingLineage, input.Runner, input.Path, input.Intent, input.Tests, input.Content})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(oracleDigestDomain), encoded...))
	return hex.EncodeToString(sum[:])
}

func (oracle frozenOracle) draftInput() oracleDraftInput {
	return oracleDraftInput{Repository: oracle.Repository, CheckID: oracle.CheckID, FindingLineage: oracle.FindingLineage,
		Runner: oracle.Runner, Path: oracle.Path, Intent: oracle.Intent, Tests: oracle.Tests, Content: oracle.Content,
		Supersedes: oracle.Supersedes}
}

func validOracleInput(input oracleDraftInput) bool {
	if !validGitRemote(input.Repository) || !validExecutionCheckID(input.CheckID) ||
		!validExecutionText(input.FindingLineage, maxFindingLineage) || input.Runner != oracleRunnerGoTest ||
		!validOraclePath(input.Path) || !validOracleText(input.Intent, maxOracleIntentBytes) ||
		len(input.Content) == 0 || len(input.Content) > maxOracleContentBytes || !utf8.Valid(input.Content) ||
		bytes.IndexByte(input.Content, 0) >= 0 || (input.Supersedes != "" && !validHexID(input.Supersedes)) ||
		len(input.Tests) == 0 || len(input.Tests) > maxOracleTests {
		return false
	}
	seen := make(map[string]bool, len(input.Tests))
	for _, name := range input.Tests {
		// A required test the file does not define would never be discovered and could never pass.
		if !goTestName.MatchString(name) || seen[name] || !bytes.Contains(input.Content, []byte("func "+name+"(")) {
			return false
		}
		seen[name] = true
	}
	return true
}

// validOraclePath accepts only a clean repository-relative Go test file path that cannot reach Git metadata.
func validOraclePath(value string) bool {
	if !validExecutionText(value, maxOraclePathBytes) || !utf8.ValidString(value) || strings.ContainsRune(value, '\\') ||
		path.IsAbs(value) || path.Clean(value) != value || !strings.HasSuffix(value, "_test.go") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(value, "/"), func(part string) bool {
		return part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git")
	})
}

// validOracleText is free text with newlines and tabs but no other control character.
func validOracleText(value string, maximum int) bool {
	if value == "" || len(value) > maximum || !utf8.ValidString(value) {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) && character != '\n' && character != '\t' {
			return false
		}
	}
	return true
}

type oracleState struct {
	Version int                     `json:"version"`
	Items   map[string]frozenOracle `json:"items"`
}

type oracleStore struct {
	mu    sync.Mutex
	path  string
	items map[string]frozenOracle
}

func newOracleStore() *oracleStore { return &oracleStore{items: map[string]frozenOracle{}} }

// openOracleStore loads the oracles and re-derives every digest, so a tampered or half-written record stops startup.
func openOracleStore(statePath string) (*oracleStore, error) {
	store := &oracleStore{path: statePath, items: map[string]frozenOracle{}}
	if statePath == "" {
		return store, nil
	}
	var state oracleState
	exists, err := loadStateFileWithLimit(statePath, &state, maxAgentRunStateFileSize)
	if err != nil {
		return nil, fmt.Errorf("load frozen oracles: %w", err)
	}
	if !exists {
		return store, nil
	}
	if state.Version != stateFileVersion || state.Items == nil {
		return nil, errors.New("load frozen oracles: unsupported or invalid state")
	}
	for id, oracle := range state.Items {
		if err := validStoredOracle(id, oracle); err != nil {
			return nil, fmt.Errorf("load frozen oracles: %w", err)
		}
	}
	// The rules create enforces on a chain of versions, repeated for a file that can be edited: one check and finding
	// per chain, a root at version 1, and no fork.
	children := make(map[string]bool, len(state.Items))
	for id, oracle := range state.Items {
		if oracle.Supersedes == "" {
			if oracle.Version != 1 {
				return nil, fmt.Errorf("load frozen oracles: oracle %s is a root that is not version 1", id)
			}
			continue
		}
		parent, found := state.Items[oracle.Supersedes]
		if !found || parent.State != oracleFinalized || oracle.Version != parent.Version+1 ||
			parent.Repository != oracle.Repository || parent.CheckID != oracle.CheckID ||
			parent.FindingLineage != oracle.FindingLineage || children[parent.ID] {
			return nil, fmt.Errorf("load frozen oracles: oracle %s has an invalid parent", id)
		}
		children[parent.ID] = true
	}
	store.items = state.Items
	return store, nil
}

func validStoredOracle(id string, oracle frozenOracle) error {
	digest := oracleDigest(oracle.draftInput())
	valid := id == oracle.ID && validDigest(digest) && oracle.Digest == digest && oracle.ID == digest[:32] &&
		validOracleInput(oracle.draftInput()) && oracle.Version >= 1 && githubLoginPattern.MatchString(oracle.Author) &&
		!oracle.CreatedAt.IsZero()
	switch oracle.State {
	case oracleDraft:
		valid = valid && oracle.FinalizedBy == "" && oracle.FinalizedAt == nil
	case oracleFinalized:
		valid = valid && githubLoginPattern.MatchString(oracle.FinalizedBy) && oracle.FinalizedBy != oracle.Author &&
			oracle.FinalizedAt != nil
	default:
		valid = false
	}
	if !valid {
		return fmt.Errorf("oracle %s is invalid or was altered", id)
	}
	return nil
}

func (store *oracleStore) persistLocked() error {
	if store.path == "" {
		return nil
	}
	return writeStateFileWithLimit(store.path, oracleState{Version: stateFileVersion, Items: store.items},
		maxAgentRunStateFileSize)
}

// create records a new draft authored by an identified person. The digest and identity are computed here.
func (store *oracleStore) create(author string, input oracleDraftInput) (frozenOracle, error) {
	digest := oracleDigest(input)
	if !githubLoginPattern.MatchString(author) || !validOracleInput(input) || !validDigest(digest) {
		return frozenOracle{}, errOracleInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	id := digest[:32]
	if _, exists := store.items[id]; exists {
		return frozenOracle{}, errOracleExists
	}
	version := 1
	if input.Supersedes != "" {
		parent, found := store.items[input.Supersedes]
		if !found || parent.State != oracleFinalized || parent.Repository != input.Repository ||
			parent.CheckID != input.CheckID || parent.FindingLineage != input.FindingLineage {
			return frozenOracle{}, errOracleInvalid
		}
		for _, other := range store.items {
			if other.Supersedes == parent.ID {
				return frozenOracle{}, errOracleSuperseded
			}
		}
		version = parent.Version + 1
	}
	oracle := frozenOracle{ID: id, Version: version, Supersedes: input.Supersedes, Repository: input.Repository,
		CheckID: input.CheckID, FindingLineage: input.FindingLineage, Runner: input.Runner, Path: input.Path,
		Intent: input.Intent, Tests: slices.Clone(input.Tests), Content: slices.Clone(input.Content), Digest: digest,
		Author: author, CreatedAt: time.Now().UTC(), State: oracleDraft}
	store.items[id] = oracle
	if err := store.persistLocked(); err != nil {
		delete(store.items, id)
		return frozenOracle{}, fmt.Errorf("persist frozen oracle: %w", err)
	}
	return oracle.clone(), nil
}

// finalize freezes a draft. The finalizer must be a different person from the author; callers must also have
// established that the finalizer is an administrator of an enforced access policy.
func (store *oracleStore) finalize(id, finalizer string) (frozenOracle, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	oracle, found := store.items[id]
	if !found {
		return frozenOracle{}, errOracleNotFound
	}
	if oracle.State == oracleFinalized {
		return frozenOracle{}, errOracleFinalized
	}
	if !githubLoginPattern.MatchString(finalizer) || finalizer == oracle.Author {
		return frozenOracle{}, errOracleSelfFinalization
	}
	before := oracle
	now := time.Now().UTC()
	oracle.State, oracle.FinalizedBy, oracle.FinalizedAt = oracleFinalized, finalizer, &now
	store.items[id] = oracle
	if err := store.persistLocked(); err != nil {
		store.items[id] = before
		return frozenOracle{}, fmt.Errorf("persist frozen oracle: %w", err)
	}
	return oracle.clone(), nil
}

// finalized returns a finalized oracle, the only kind protected execution may use.
func (store *oracleStore) finalized(id string) (frozenOracle, bool) {
	oracle, found := store.get(id)
	return oracle, found && oracle.State == oracleFinalized
}

func (store *oracleStore) get(id string) (frozenOracle, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	oracle, found := store.items[id]
	return oracle.clone(), found
}

func (oracle frozenOracle) clone() frozenOracle {
	oracle.Tests, oracle.Content = slices.Clone(oracle.Tests), slices.Clone(oracle.Content)
	return oracle
}
