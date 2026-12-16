package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) > 1 && os.Args[1] == "guard" {
		os.Exit(runGuard(os.Args[2:]))
	}
	if len(os.Args) == 2 && os.Args[1] == "build-info" {
		return json.NewEncoder(os.Stdout).Encode(map[string]int{"protocol_version": workerapi.ProtocolVersion})
	}
	controlPlaneURL := strings.TrimRight(os.Getenv("ZENCHRON_CONTROL_PLANE_URL"), "/")
	if controlPlaneURL == "" {
		controlPlaneURL = "http://127.0.0.1:8080"
	}
	baseURL, err := url.ParseRequestURI(controlPlaneURL)
	if err != nil || (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.Host == "" {
		return fmt.Errorf("ZENCHRON_CONTROL_PLANE_URL must be an http or https URL")
	}
	workerToken := strings.TrimSpace(os.Getenv("ZENCHRON_WORKER_TOKEN"))
	if !isLoopbackWorkerHost(baseURL.Hostname()) && workerToken == "" {
		return fmt.Errorf("ZENCHRON_WORKER_TOKEN is required for a remote control plane")
	}
	if !isLoopbackWorkerHost(baseURL.Hostname()) && baseURL.Scheme != "https" {
		return fmt.Errorf("remote control plane URLs must use https")
	}
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("get worker hostname: %w", err)
	}
	name := strings.TrimSpace(os.Getenv("ZENCHRON_WORKER_NAME"))
	if name == "" {
		name = hostname
	}
	if err := validateWorkerName(name); err != nil {
		return err
	}
	identity, err := os.UserConfigDir()
	if err != nil {
		return fmt.Errorf("get user config directory: %w", err)
	}
	workerID, err := persistentWorkerID(identity, hostname)
	if err != nil {
		return err
	}
	projectsRoot := strings.TrimSpace(os.Getenv("ZENCHRON_PROJECTS_ROOT"))
	if projectsRoot == "" {
		projectsRoot = "."
	}
	config, err := loadWorkerConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 {
		switch {
		case len(os.Args) == 2 && os.Args[1] == "cleanup-worktrees":
			return runWorktreeCleanup(ctx, projectsRoot, workerID, withGitHubAccount(ctx, config, gitHubAPIURL))
		case len(os.Args) == 2 && os.Args[1] == "id":
			// The stable id an operator enrolls in the control plane's access file.
			fmt.Println(workerID)
			return nil
		}
		return fmt.Errorf("unknown command; the commands are id and cleanup-worktrees")
	}
	// Every subsystem below shares this one configuration, including the worker's own GitHub account.
	config = withGitHubAccount(ctx, config, gitHubAPIURL)
	runner := &agentRunner{client: newWorkerHTTPClient(workerToken), baseURL: baseURL, workerID: workerID,
		token: workerToken, config: config}
	clis := newCLIProviders()
	runner.providers = agentProviders(clis)
	native, err := nativeProviders(config)
	if err != nil {
		log.Fatal(err)
	}
	for id, provider := range native {
		runner.providers[id] = provider
	}
	if runner.limits, err = loadRunLimits(); err != nil {
		return err
	}
	// ponytail: providers are detected once at startup; restart the worker after installing or signing in to a CLI.
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the worker binary for the process guard: %w", err)
	}
	runner.guard = []string{self, "guard"}
	runner.independentExecution = os.Getenv("ZENCHRON_WORKER_INDEPENDENT_EXECUTION") == "true"
	concurrency, err := loadRunConcurrency()
	if err != nil {
		return err
	}
	runner.slots = make(chan struct{}, concurrency)
	// Runs stop with ctx; the worker exits only after each has released its worktree.
	defer runner.running.Wait()
	providersDetected, sandboxesProved := detectProvidersAsync(ctx, clis)
	defer func() {
		stop()
		<-sandboxesProved
	}()
	ticker := time.NewTicker(workerHeartbeatInterval)
	defer ticker.Stop()
	var previousSkipped []workerapi.SkippedProject
	clones := &cloner{root: projectsRoot, workerID: workerID, config: config,
		receipts: filepath.Join(identity, "zenchron", "clone-receipts")}
	clones.loadReceipts()
	defer clones.wait()
	worktrees, err := worktreeRoot()
	if err != nil {
		return err
	}
	// The sandboxes cannot isolate runs in a root inside a confidential location; refuse before claiming any.
	absoluteProjects, err := filepath.Abs(projectsRoot)
	if err != nil {
		return fmt.Errorf("resolve projects root: %w", err)
	}
	if err := validateRunRoot(worktrees, confidentialRoots([]discoveredProject{{Path: absoluteProjects}})); err != nil {
		return err
	}
	deletions := &deleter{root: projectsRoot, worktrees: worktrees, workerID: workerID, config: config}
	defer deletions.wait()
	for {
		// Take clone results before discovery, so every reported clone's checkout is in this heartbeat's projects.
		cloneResults := clones.takeResults()
		deletionResults := deletions.takeResults()
		projects, err := discoverServedProjects(projectsRoot, workerID, config)
		if err != nil {
			clones.returnResults(cloneResults)
			deletions.returnResults(deletionResults)
			log.Printf("project discovery failed: %v", err)
		} else {
			providersReady := false
			select {
			case <-providersDetected:
				providersReady = true
			default:
			}
			var providers []workerapi.ProviderStatus
			if providersReady {
				providers = runner.providerStatuses(ctx)
			}
			heartbeat := workerapi.Heartbeat{Name: name, Projects: wireProjects(projects, config), Providers: providers,
				ProtocolVersion: workerapi.ProtocolVersion, ReleaseRevision: os.Getenv("ZENCHRON_RELEASE_REVISION"),
				Features:     workerFeatures(runner.independentExecution),
				CloneResults: cloneResults, DeletionResults: deletionResults}
			reply, err := sendHeartbeat(ctx, runner.client, baseURL, workerID, heartbeat)
			if err != nil {
				clones.returnResults(heartbeat.CloneResults)
				deletions.returnResults(heartbeat.DeletionResults)
				log.Printf("worker heartbeat failed: %v", err)
			} else {
				clones.delivered(cloneResults)
				previousSkipped = reportSkippedProjects(log.Writer(), previousSkipped, reply.SkippedProjects, projects)
				// Clones run in the background; their results go out with a later heartbeat.
				clones.enqueue(ctx, reply.Clones)
				deletions.enqueue(ctx, reply.Deletions)
				if providersReady {
					if err := runner.dispatch(ctx, projects); err != nil {
						log.Printf("worker command failed: %v", err)
					}
					if err := runner.dispatchIndependentExecution(ctx, projects); err != nil {
						log.Printf("independent execution claim failed: %v", err)
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// detectProvidersAsync detects every provider, then proves each one's command sandbox. The first channel
// closes once detection is done and readiness can be reported; the second once the proofs are done too,
// which can take a model call, while runs without a shell already proceed.
func detectProvidersAsync(ctx context.Context, providers map[string]*cliProvider) (detected, proved <-chan struct{}) {
	detectedDone, provedDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(provedDone)
		for _, provider := range providers {
			provider.detect(ctx)
		}
		close(detectedDone)
		var proofs sync.WaitGroup
		for _, provider := range providers {
			proofs.Go(func() { provider.proveCommandSandbox(ctx) })
		}
		proofs.Wait()
	}()
	return detectedDone, provedDone
}

// workerFeatures lists the additive command fields this worker honors. Independent execution is advertised only when the
// operator enabled it.
func workerFeatures(independentExecution bool) []string {
	features := []string{workerapi.FeatureAdmitCommit, workerapi.FeaturePublishBranch}
	if independentExecution {
		features = append(features, workerapi.FeatureIndependentExecution)
	}
	return features
}

const (
	workerHeartbeatInterval = 5 * time.Second
	defaultRunConcurrency   = 2
	maxRunConcurrency       = 8
)

// loadRunConcurrency reads how many runs this worker may execute at once. Each run has its own worktree
// and branch, so the limit protects the machine and the provider accounts, not the checkouts.
func loadRunConcurrency() (int, error) {
	value := strings.TrimSpace(os.Getenv("ZENCHRON_WORKER_CONCURRENCY"))
	if value == "" {
		return defaultRunConcurrency, nil
	}
	concurrency, err := strconv.Atoi(value)
	if err != nil || concurrency < 1 || concurrency > maxRunConcurrency {
		return 0, fmt.Errorf("ZENCHRON_WORKER_CONCURRENCY must be a number between 1 and %d", maxRunConcurrency)
	}
	return concurrency, nil
}

// discoverServedProjects returns the checkouts this worker may advertise and execute work for.
func discoverServedProjects(root, workerID string, config *workerConfig) ([]discoveredProject, error) {
	projects, err := discoverProjects(root, workerID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(projects, func(project discoveredProject) bool { return !config.serves(project.Remote) }), nil
}

func wireProjects(projects []discoveredProject, config *workerConfig) []workerapi.Project {
	wire := make([]workerapi.Project, 0, len(projects))
	for _, project := range projects {
		verification := workerapi.VerificationSetupMissing
		if len(config.verificationCommands(project.Remote)) > 0 {
			verification = workerapi.VerificationSetupConfigured
		}
		wire = append(wire, workerapi.Project{ID: project.ID, Name: project.Name, Branch: project.Branch, Remote: project.Remote,
			Head: project.Head, Verification: verification,
			VerificationEnvironments: config.verificationEnvironments(project.Remote),
			VerificationRequirements: config.verificationRequirements(project.Remote)})
	}
	return wire
}

func runWorktreeCleanup(ctx context.Context, projectsRoot, workerID string, config *workerConfig) error {
	projects, err := discoverServedProjects(projectsRoot, workerID, config)
	if err != nil {
		return err
	}
	root, err := worktreeRoot()
	if err != nil {
		return err
	}
	removed, kept, err := cleanupWorktrees(ctx, root, projects)
	// Worktrees of runs that finished before the default root moved out of the home directory.
	if legacy := legacyWorktreeRoot(); legacy != "" {
		if _, statErr := os.Stat(legacy); statErr == nil {
			legacyRemoved, legacyKept, legacyErr := cleanupWorktrees(ctx, legacy, projects)
			removed, kept, err = append(removed, legacyRemoved...), append(kept, legacyKept...), errors.Join(err, legacyErr)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("inspect the legacy worktrees root: %w", statErr))
		}
	}
	fmt.Printf("removed %d worktree(s); kept %d active or modified worktree(s)\n", len(removed), len(kept))
	for _, label := range kept {
		fmt.Println("kept " + label)
	}
	return err
}

func validateWorkerName(name string) error {
	if name == "" || len(name) > 128 {
		return fmt.Errorf("worker name must be between 1 and 128 bytes")
	}
	for _, character := range name {
		if unicode.IsControl(character) {
			return fmt.Errorf("worker name must not contain control characters")
		}
	}
	return nil
}

func isLoopbackWorkerHost(host string) bool {
	return strings.EqualFold(host, "localhost") || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())
}

type workerAuthTransport struct {
	token string
}

func (transport workerAuthTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if transport.token == "" && !isLoopbackWorkerHost(request.URL.Hostname()) {
		return http.DefaultTransport.RoundTrip(request)
	}
	request = request.Clone(request.Context())
	if transport.token != "" {
		request.Header.Set("Authorization", "Bearer "+transport.token)
	}
	if isLoopbackWorkerHost(request.URL.Hostname()) {
		request.Header.Set("Origin", request.URL.Scheme+"://"+request.URL.Host)
	}
	return http.DefaultTransport.RoundTrip(request)
}

func newWorkerHTTPClient(token string) *http.Client {
	return &http.Client{Transport: workerAuthTransport{token: token}, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func sendHeartbeat(
	ctx context.Context, client *http.Client, baseURL *url.URL, id string, heartbeat workerapi.Heartbeat,
) (workerapi.HeartbeatReply, error) {
	endpoint := *baseURL
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/api/v1/workers/" + id + "/heartbeat"
	body, err := json.Marshal(heartbeat)
	if err != nil {
		return workerapi.HeartbeatReply{}, fmt.Errorf("encode heartbeat: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return workerapi.HeartbeatReply{}, fmt.Errorf("create heartbeat request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return workerapi.HeartbeatReply{}, fmt.Errorf("send heartbeat: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return workerapi.HeartbeatReply{}, fmt.Errorf("heartbeat returned HTTP %d", response.StatusCode)
	}
	var reply workerapi.HeartbeatReply
	if err := json.NewDecoder(io.LimitReader(response.Body, workerapi.MaxJSONRequestBodySize)).Decode(&reply); err != nil {
		return workerapi.HeartbeatReply{}, fmt.Errorf("decode heartbeat response: %w", err)
	}
	return reply, nil
}

func reportSkippedProjects(
	out io.Writer, previous, skipped []workerapi.SkippedProject, projects []discoveredProject,
) []workerapi.SkippedProject {
	names := make(map[string]string, len(projects))
	for _, project := range projects {
		names[project.ID] = project.Name
	}
	current := make([]workerapi.SkippedProject, 0, len(skipped))
	seen := make(map[string]struct{}, len(skipped))
	for _, project := range skipped {
		if _, ok := names[project.ID]; !ok {
			continue
		}
		if _, duplicate := seen[project.ID]; duplicate {
			continue
		}
		if project.Reason != workerapi.SkippedProjectRepositoryNotGranted &&
			project.Reason != workerapi.SkippedProjectRegisteredElsewhere {
			continue
		}
		seen[project.ID] = struct{}{}
		current = append(current, project)
	}
	slices.SortFunc(current, func(a, b workerapi.SkippedProject) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	if slices.Equal(previous, current) {
		return previous
	}
	for _, project := range current {
		_, _ = fmt.Fprintf(out, "project %q skipped: %s\n", names[project.ID], project.Reason)
	}
	return current
}
