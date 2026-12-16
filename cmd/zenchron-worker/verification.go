package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	maxWorkerConfigSize     = 1 << 20
	maxVerificationCommands = 20
	verificationOutputTail  = 1500
)

// workerConfig is owned by the workstation operator. It is the only source of commands the worker runs
// on its own behalf, so a control-plane request can never choose what executes on this machine. When it
// is present it is also the allowlist of repositories this worker serves.
type workerConfig struct {
	Repositories map[string]repositoryConfig `json:"repositories"`
	// GitHubAccount optionally pins the account the worker may serve by default. When set, a Git sign-in to any
	// other account grants nothing by default, so changing this Mac's GitHub sign-in cannot silently move access.
	GitHubAccount string `json:"github_account"`
	// NativeEndpoints are model endpoints the operator authorizes for the native harness (#256 K6); none by default.
	NativeEndpoints []nativeEndpoint `json:"native_endpoints"`
	// account is the GitHub login of this worker's own Git credentials (see resolveGitHubAccount). Repositories
	// directly under it are served without a worker.json entry. It comes from this machine, never the control plane.
	account string
	// unlisted marks a worker without worker.json: it serves every project it finds, but clones only its account's.
	unlisted bool
}

type repositoryConfig struct {
	Verify [][]string `json:"verify"`
	// VerifyGroups split verify commands into named groups with their own requirements (#873); used instead of Verify.
	VerifyGroups []verifyGroup `json:"verify_groups"`
	// Environment is added to provider and verification processes, for example a build cache location
	// that a sandboxed agent can write to.
	Environment map[string]string `json:"environment"`
	// ReadPaths are absolute paths a sandboxed provider may read in addition to the worktree, for
	// example a dependency cache in the home directory.
	ReadPaths []string `json:"read_paths"`
	// VerificationVM chooses verification in a VM instead of the host Seatbelt profile.
	VerificationVM *verificationVM `json:"verification_vm"`
}

var environmentNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type runLimits struct {
	wallClock    time.Duration
	inactivity   time.Duration
	toolActivity time.Duration
	verification time.Duration
	// gitStage bounds diff, commit, and push after the provider stops. It is not operator-configurable.
	gitStage time.Duration
}

func loadWorkerConfig() (*workerConfig, error) {
	path := strings.TrimSpace(os.Getenv("ZENCHRON_WORKER_CONFIG"))
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open ZENCHRON_WORKER_CONFIG: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxWorkerConfigSize+1))
	if err != nil || len(data) > maxWorkerConfigSize {
		return nil, errors.New("ZENCHRON_WORKER_CONFIG is unreadable or too large")
	}
	var config *workerConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("decode ZENCHRON_WORKER_CONFIG: %w", err)
	}
	if config == nil {
		return nil, errors.New("decode ZENCHRON_WORKER_CONFIG: must contain one JSON object")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("decode ZENCHRON_WORKER_CONFIG: trailing content: %w", err)
		}
		return nil, errors.New("decode ZENCHRON_WORKER_CONFIG: must contain one JSON object")
	}
	var githubKeys []string
	if config.GitHubAccount != "" && !cloneOwnerPattern.MatchString(config.GitHubAccount) {
		return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG github_account %q is not a GitHub account name", config.GitHubAccount)
	}
	seenEndpoints := map[string]bool{}
	for _, endpoint := range config.NativeEndpoints {
		if problem := endpoint.problem(); problem != "" {
			return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG native endpoint %q: %s", endpoint.ID, problem)
		}
		if seenEndpoints[endpoint.ID] {
			return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG declares native endpoint %q twice", endpoint.ID)
		}
		seenEndpoints[endpoint.ID] = true
	}
	for repository, settings := range config.Repositories {
		if !validRepositoryKey(repository) || len(settings.Verify) > maxVerificationCommands {
			return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG repository %q is invalid", repository)
		}
		if problem := verifyGroupsProblem(settings); problem != "" {
			return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG repository %q: %s", repository, problem)
		}
		// GitHub treats owner/repo case-insensitively. Without rejecting duplicate grants,
		// lookup from a map can choose different verify/env/read-path privileges on each run.
		if strings.HasPrefix(repository, "github.com/") {
			for _, existing := range githubKeys {
				if strings.EqualFold(existing, repository) {
					return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG has ambiguous GitHub entries %q and %q", existing, repository)
				}
			}
			githubKeys = append(githubKeys, repository)
		}
		for name, value := range settings.Environment {
			if !environmentNamePattern.MatchString(name) || strings.ContainsRune(value, 0) || reservedEnvironmentName(name) {
				return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG repository %q sets an invalid or reserved variable %q", repository, name)
			}
		}
		for _, path := range settings.ReadPaths {
			if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
				return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG repository %q lists read path %q, which must be absolute and clean", repository, path)
			}
		}
		if settings.VerificationVM != nil {
			if err := settings.VerificationVM.validate(); err != nil {
				return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG repository %q: %w", repository, err)
			}
		}
		for _, command := range settings.Verify {
			if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
				return nil, fmt.Errorf("ZENCHRON_WORKER_CONFIG repository %q has an empty verification command", repository)
			}
		}
	}
	return config, nil
}

// serves reports whether this worker may advertise and execute work for a repository.
func (config *workerConfig) serves(repository string) bool {
	if config == nil || config.unlisted {
		return true
	}
	return config.grants(repository)
}

// grants reports whether worker.json or the worker's own GitHub account explicitly covers a repository, which a
// new clone requires even on a worker that otherwise serves whatever it finds.
func (config *workerConfig) grants(repository string) bool {
	if config == nil {
		return false
	}
	_, listed := config.settings(repository)
	return listed
}

// accountWildcardSuffix ends a key such as "github.com/alice/*" that serves every repository directly under
// that one account. There is no broader form: no "*", no host-wide wildcard, and no nested groups.
const accountWildcardSuffix = "/*"

func validRepositoryKey(key string) bool {
	if account, isWildcard := strings.CutSuffix(key, accountWildcardSuffix); isWildcard {
		// Account patterns are strictly GitHub-only, and owner names use GitHub's ASCII rules.
		// An operator can still explicitly list a non-GitHub repository, but cannot wildcard it.
		return strings.HasPrefix(account, "github.com/") &&
			cloneOwnerPattern.MatchString(strings.TrimPrefix(account, "github.com/")) &&
			repositoryLocator("https://"+account+"/x") == account+"/x"
	}
	return !strings.Contains(key, "*") && repositoryLocator("https://"+key) == key
}

// settings returns the operator's configuration for a repository: its own entry if listed, otherwise the
// wildcard entry of the account that directly owns it. Only this local file grants either.
func (config *workerConfig) settings(repository string) (repositoryConfig, bool) {
	if settings, listed := config.Repositories[repository]; listed {
		return settings, true
	}
	if repositoryLocator("https://"+repository) != repository || strings.Count(repository, "/") != 2 ||
		!strings.HasPrefix(repository, "github.com/") {
		return repositoryConfig{}, false
	}
	// Give a GitHub-specific entry priority even if the discovered origin uses other casing.
	// Ambiguous case-folded entries were rejected when loading worker.json.
	for key, settings := range config.Repositories {
		if !strings.Contains(key, "*") && strings.EqualFold(key, repository) {
			return settings, true
		}
	}
	account := repository[:strings.LastIndex(repository, "/")]
	for key, settings := range config.Repositories {
		// GitHub account names are case-insensitive; the host is already lower-case.
		if wildcard, isWildcard := strings.CutSuffix(key, accountWildcardSuffix); isWildcard && strings.EqualFold(wildcard, account) {
			return settings, true
		}
	}
	if config.account != "" && strings.EqualFold(account, "github.com/"+config.account) {
		return repositoryConfig{}, true
	}
	return repositoryConfig{}, false
}

func (config *workerConfig) verificationCommands(repository string) [][]string {
	if config == nil {
		return nil
	}
	settings, _ := config.settings(repository)
	if len(settings.VerifyGroups) == 0 {
		return settings.Verify
	}
	var commands [][]string
	for _, group := range settings.VerifyGroups {
		commands = append(commands, group.Commands...)
	}
	return commands
}

// verifyGroupsProblem says why a repository's verify groups are invalid, or "".
func verifyGroupsProblem(settings repositoryConfig) string {
	if len(settings.VerifyGroups) == 0 {
		return ""
	}
	if len(settings.Verify) > 0 {
		return "verify and verify_groups cannot both be set"
	}
	names, commands := map[string]bool{}, 0
	for _, group := range settings.VerifyGroups {
		if problem := group.problem(); problem != "" {
			return problem
		}
		if names[group.Name] {
			return fmt.Sprintf("verify group %q is defined twice", group.Name)
		}
		names[group.Name], commands = true, commands+len(group.Commands)
	}
	if commands > maxVerificationCommands {
		return fmt.Sprintf("verify groups have %d commands; at most %d", commands, maxVerificationCommands)
	}
	return ""
}

// verificationVM is the repository's VM verification settings, or nil for host verification.
func (config *workerConfig) verificationVM(repository string) *verificationVM {
	if config == nil {
		return nil
	}
	settings, _ := config.settings(repository)
	return settings.VerificationVM
}

// processEnvironment is what provider and verification processes for a repository run with.
func (config *workerConfig) processEnvironment(repository string) []string {
	environment := providerEnvironment(os.Environ())
	if config == nil {
		return environment
	}
	settings, _ := config.settings(repository)
	for name, value := range settings.Environment {
		environment = append(environment, name+"="+value)
	}
	return environment
}

// verificationEnvironments lists the environments this worker can verify the repository in right now (#873), for
// the control plane to refuse a run before dispatch instead of at verification.
func (config *workerConfig) verificationEnvironments(repository string) []string {
	if config == nil {
		return []string{}
	}
	environments := []string{}
	if launcher, err := verificationLauncher(runtime.GOOS, exec.LookPath); err == nil && launcher != "" {
		environments = append(environments, workerapi.VerificationEnvironmentHostConfined)
	}
	if vm := config.verificationVM(repository); vm != nil {
		if _, err := vmAvailability(vm, runtime.GOOS, runtime.GOARCH, exec.LookPath); err == nil {
			environments = append(environments, workerapi.VerificationEnvironmentVM)
		}
	}
	return environments
}

// verificationRequirements are the requirements of the repository's operator-declared verify groups (#873).
func (config *workerConfig) verificationRequirements(repository string) []string {
	// A worker without worker.json declares nothing, as verificationEnvironments allows.
	if config == nil {
		return nil
	}
	settings, _ := config.settings(repository)
	var requirements []string
	for _, group := range settings.VerifyGroups {
		requirements = append(requirements, group.Requires...)
	}
	return slices.Compact(slices.Sorted(slices.Values(requirements)))
}

// reportedImageName is the image directory's name as evidence may carry it: letters, digits, '-', '_' and '.', at
// most 64 bytes. Any other character becomes '_', so an operator's folder name never invalidates a result.
func reportedImageName(image string) string {
	name := []rune(filepath.Base(image))
	for index, character := range name {
		if !(character == '-' || character == '_' || character == '.' || character >= '0' && character <= '9' ||
			character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z') {
			name[index] = '_'
		}
	}
	return string(name[:min(len(name), 64)])
}

// repositoryEnvironment is the repository's own worker.json environment, without the worker's.
func (config *workerConfig) repositoryEnvironment(repository string) map[string]string {
	if config == nil {
		return nil
	}
	settings, _ := config.settings(repository)
	return maps.Clone(settings.Environment)
}

// hasVerificationVM reports whether the operator configured a verification VM for the repository.
func (config *workerConfig) hasVerificationVM(repository string) bool {
	if config == nil {
		return false
	}
	settings, _ := config.settings(repository)
	return settings.VerificationVM != nil
}

func (config *workerConfig) readPaths(repository string) []string {
	if config == nil {
		return nil
	}
	settings, _ := config.settings(repository)
	return slices.Clone(settings.ReadPaths)
}

func loadRunLimits() (runLimits, error) {
	limits := runLimits{wallClock: 2 * time.Hour, inactivity: 15 * time.Minute, toolActivity: 45 * time.Minute,
		verification: 30 * time.Minute, gitStage: 2 * time.Minute}
	for name, target := range map[string]*time.Duration{
		"ZENCHRON_RUN_TIMEOUT": &limits.wallClock, "ZENCHRON_RUN_INACTIVITY_TIMEOUT": &limits.inactivity,
		"ZENCHRON_RUN_TOOL_TIMEOUT": &limits.toolActivity, "ZENCHRON_VERIFY_TIMEOUT": &limits.verification,
	} {
		value := strings.TrimSpace(os.Getenv(name))
		if value == "" {
			continue
		}
		duration, err := time.ParseDuration(value)
		if err != nil || duration <= 0 {
			return runLimits{}, fmt.Errorf("%s must be a positive duration such as 30m", name)
		}
		*target = duration
	}
	return limits, nil
}

// verifyCandidate runs verification with Git pointed at a fresh agent Git directory: a copy of the run and base
// branches with the committed candidate, without the checkout's configuration, remotes or other objects. Verification
// may read it, not write it, and the checkout's own Git directory stays unreadable (#865). A guard, when the command
// carries a mutation guard mode, then checks that verification detects seeded faults in the candidate (#1024).
func verifyCandidate(
	ctx context.Context, checkout string, command workerapi.AgentRunCommand, workspace runWorkspace,
	split verificationSplit, timeout time.Duration, emit func(kind, message string), guard *mutationGuard,
) (string, *workerapi.RiskVerification, error) {
	if len(split.host) == 0 && len(split.vm) == 0 {
		status, err := runVerification(ctx, workspace, nil, timeout, emit)
		if err != nil {
			return status, nil, err
		}
		return status, guard.skipped(status), nil
	}
	// A linked-worktree checkout keeps its common Git directory outside the checkout; it must be unreadable too.
	common, err := gitOutput(ctx, "-C", checkout, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", nil, fmt.Errorf("find the checkout's Git directory: %w", err)
	}
	workspace.denyPaths = append(slices.Clone(workspace.denyPaths), strings.TrimSpace(common))
	defer os.RemoveAll(agentGitDirectory(workspace.path))
	if err := prepareAgentGitDirectory(ctx, checkout, workspace.path, command.Branch, command.BaseBranch); err != nil {
		return "", nil, fmt.Errorf("prepare verification's Git directory: %w", err)
	}
	// A publication verifies the authorized candidate, which the branch may have moved past or rewritten, so the
	// candidate is fetched from the trusted checkout before HEAD names it.
	if command.PublishCommit != "" {
		if _, err := gitOutput(ctx, "--git-dir="+agentGitDirectory(workspace.path), "fetch", "--quiet", "--no-tags",
			"--", checkout, command.PublishCommit); err != nil {
			return "", nil, fmt.Errorf("copy the candidate into verification's Git directory: %w", err)
		}
		if _, err := gitOutput(ctx, "--git-dir="+agentGitDirectory(workspace.path), "update-ref", "--no-deref", "HEAD",
			command.PublishCommit); err != nil {
			return "", nil, fmt.Errorf("point verification's Git directory at the candidate: %w", err)
		}
	}
	// Host groups run first, confined; the VM groups then share one session (#873). A failure stops verification.
	// ponytail: the host part and the VM session each get the verification timeout; share one budget if total time
	// matters.
	host := workspace
	host.environment = append(slices.Clone(workspace.environment), agentGitEnvironment(workspace.path)...)
	host.readPaths = append(slices.Clone(workspace.readPaths), agentGitDirectory(workspace.path))
	status, baseline := workerapi.VerificationPassed, time.Duration(0)
	if len(split.host) > 0 {
		started := time.Now()
		status, err = runVerification(ctx, host, split.host, timeout, emit)
		baseline = time.Since(started)
	}
	if err == nil && status == workerapi.VerificationPassed && len(split.vm) > 0 {
		status, err = runVMVerification(ctx, workspace, split.machine, agentGitDirectory(workspace.path), split.vm, timeout,
			emit)
	}
	if err != nil {
		return status, nil, err
	}
	if status != workerapi.VerificationPassed {
		return status, guard.skipped(status), nil
	}
	// The guard reruns the host groups while verification's Git directory still holds the candidate.
	return guard.verify(ctx, host, split, baseline, timeout, emit)
}

// runVerification executes the operator's commands in the worktree, under the attempt's ownership so
// they stop with the worker like the provider does, and in the isolated verification environment where the
// machine has one. Every command must exit zero. An error means the environment could not be prepared: that
// is the worker's failure, never the candidate's.
func runVerification(
	ctx context.Context, workspace runWorkspace, commands [][]string, timeout time.Duration,
	emit func(kind, message string),
) (string, error) {
	if len(commands) == 0 {
		emit("verification", "No verification commands are configured for this repository on the worker.")
		return workerapi.VerificationNotConfigured, nil
	}
	verifyCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sandbox, err := isolatedVerificationPrefix(workspace)
	if err != nil {
		return "", fmt.Errorf("prepare the isolated verification environment: %w", err)
	}
	for _, arguments := range commands {
		label := strings.Join(arguments, " ")
		output := &tailBuffer{limit: verificationOutputTail}
		command := workspace.owner.command(verifyCtx, append(slices.Clone(sandbox), arguments...))
		command.Dir, command.Env = workspace.path, workspace.environment
		if workspace.tempDir != "" {
			command.Env = append(slices.Clone(command.Env), "TMPDIR="+workspace.tempDir, "TMP="+workspace.tempDir, "TEMP="+workspace.tempDir)
		}
		if sandbox != nil {
			// The home directory's Go build cache is denied in the isolated environment.
			command.Env = append(command.Env, "GOCACHE="+runGoCache(workspace.tempDir))
			// The global Git configuration lives in the denied home directory, and Git stops when it cannot read it.
			command.Env = append(command.Env, "GIT_CONFIG_GLOBAL=/dev/null")
		}
		command.Stdout, command.Stderr = output, output
		sweep, err := workspace.owner.start(command)
		if err == nil {
			err = command.Wait()
			sweep()
		}
		if errors.Is(verifyCtx.Err(), context.DeadlineExceeded) {
			emit("verification", fmt.Sprintf("timed out after %s: %s", timeout, label))
			return workerapi.VerificationFailed, nil
		}
		if err != nil {
			emit("verification", fmt.Sprintf("failed: %s\n%s", label, output.String()))
			return workerapi.VerificationFailed, nil
		}
		emit("verification", "passed: "+label)
	}
	return workerapi.VerificationPassed, nil
}
