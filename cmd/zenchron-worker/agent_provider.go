package main

import (
	"context"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// agentProvider is one way this worker executes an agent attempt (#256 K2). Two kinds implement it: an external coding
// CLI (cliProvider) and the native harness (kernelProvider). Both run under the same run lifecycle, workspace,
// confinement, verification, telemetry and #73 readiness hold; only the execution of one attempt differs.
type agentProvider interface {
	status(ctx context.Context) workerapi.ProviderStatus
	readyForRuns() bool
	versionLabel() string
	execute(ctx context.Context, command workerapi.AgentRunCommand, workspace runWorkspace, limits runLimits,
		emit func(kind, message string)) (executionResult, error)
	holdUnavailable(until time.Time, message string)
}

// agentProviders lists CLI providers in the runner's provider map; the worker detects the CLIs on their concrete type.
func agentProviders(clis map[string]*cliProvider) map[string]agentProvider {
	providers := make(map[string]agentProvider, len(clis))
	for id, provider := range clis {
		providers[id] = provider
	}
	return providers
}

func (provider *cliProvider) versionLabel() string { return provider.version }
