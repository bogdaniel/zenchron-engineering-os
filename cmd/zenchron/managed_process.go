package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func startManagedChild(path string, args []string, directory string, environment []string) (*managedChild, error) {
	command := exec.Command(path, args...)
	command.Dir, command.Env, command.Stdout, command.Stderr = directory, environment, os.Stdout, os.Stderr
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", filepath.Base(path), err)
	}
	child := &managedChild{command: command, done: make(chan error, 1)}
	go func() { child.done <- command.Wait() }()
	return child, nil
}

func (child *managedChild) stop(timeout time.Duration) error {
	if child == nil || child.command == nil || child.command.Process == nil {
		return nil
	}
	if err := child.command.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("signal %s to stop: %w", child.command.Path, err)
	} else if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	select {
	case <-child.done:
		return nil
	case <-time.After(timeout):
		if err := child.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("force stop %s: %w", child.command.Path, err)
		}
		<-child.done
		return fmt.Errorf("%s did not stop within %s", child.command.Path, timeout)
	}
}

func waitManagedHealth(ctx context.Context, client *http.Client, api *managedChild, activeRevision func() (string, error)) error {
	deadline := time.Now().Add(updateHealthTimeout)
	clientWithoutRedirects := *client
	clientWithoutRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var apiDone <-chan error
	if api != nil {
		apiDone = api.done
	}
	for time.Now().Before(deadline) {
		expectedRevision, err := activeRevision()
		if err != nil {
			return fmt.Errorf("read active managed release: %w", err)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
		if err != nil {
			return err
		}
		response, err := clientWithoutRedirects.Do(request)
		if err == nil {
			var health struct {
				Status   string `json:"status"`
				Revision string `json:"revision"`
			}
			decodeErr := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&health)
			response.Body.Close()
			if decodeErr == nil && response.StatusCode == http.StatusOK && health.Status == "ok" && health.Revision == expectedRevision {
				return nil
			}
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case err := <-apiDone:
			timer.Stop()
			return fmt.Errorf("control plane failed before activation: %w", err)
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return errors.New("control plane did not report the expected managed release identity")
}

func waitManagedWorker(ctx context.Context, client *http.Client, api, worker *managedChild, expectedRevision, supervisorToken string) error {
	deadline := time.Now().Add(updateHealthTimeout)
	for time.Now().Before(deadline) {
		if err := managedChildrenAlive(api, worker); err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8080/api/v1/system/update/worker-compatible", nil)
		if err != nil {
			return err
		}
		request.Header.Set("X-Zenchron-Supervisor-Token", supervisorToken)
		response, err := client.Do(request)
		if err == nil {
			var result struct {
				Compatible bool `json:"compatible"`
			}
			decodeErr := json.NewDecoder(io.LimitReader(response.Body, 1024)).Decode(&result)
			response.Body.Close()
			if decodeErr == nil && response.StatusCode == http.StatusOK && result.Compatible {
				return managedChildrenAlive(api, worker)
			}
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case err := <-worker.done:
			timer.Stop()
			return fmt.Errorf("local worker exited before readiness: %w", err)
		case err := <-api.done:
			timer.Stop()
			return fmt.Errorf("control plane exited before worker readiness: %w", err)
		case <-timer.C:
		}
	}
	return errors.New("worker did not report the active release and protocol")
}

func managedChildrenAlive(api, worker *managedChild) error {
	if api != nil {
		if api.command.ProcessState != nil {
			return errors.New("control plane exited before release activation")
		}
		select {
		case err := <-api.done:
			return fmt.Errorf("control plane exited before release activation: %w", err)
		default:
		}
	}
	if worker != nil {
		if worker.command.ProcessState != nil {
			return errors.New("local worker exited before release activation")
		}
		select {
		case err := <-worker.done:
			return fmt.Errorf("local worker exited before release activation: %w", err)
		default:
		}
	}
	return nil
}

func waitManagedDashboard(ctx context.Context, client *http.Client) error {
	clientWithoutRedirects := *client
	clientWithoutRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8080/", nil)
	if err != nil {
		return err
	}
	response, err := clientWithoutRedirects.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
		return fmt.Errorf("dashboard returned HTTP %d with content type %q", response.StatusCode, response.Header.Get("Content-Type"))
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20)); err != nil {
		return fmt.Errorf("read dashboard response: %w", err)
	}
	return nil
}

func openVerifiedManagedDashboard(ctx context.Context, client *http.Client, activeRevision func() (string, error), open func() error) error {
	if err := waitManagedHealth(ctx, client, nil, activeRevision); err != nil {
		return fmt.Errorf("managed control plane did not report the active release; dashboard was not opened: %w", err)
	}
	if err := waitManagedDashboard(ctx, client); err != nil {
		return fmt.Errorf("managed dashboard is unavailable; dashboard was not opened: %w", err)
	}
	return open()
}

func withEnvironment(environment []string, values map[string]string) []string {
	result := make([]string, 0, len(environment)+len(values))
	result = append(result, environment...)
	for key, value := range values {
		result = withoutEnvironment(result, key)
		result = append(result, key+"="+value)
	}
	return result
}

func withoutEnvironment(environment []string, key string) []string {
	result := make([]string, 0, len(environment))
	for _, value := range environment {
		if !strings.HasPrefix(value, key+"=") {
			result = append(result, value)
		}
	}
	return result
}

func managedWorkerEnvironment(base []string, projectsRoot, revision string) []string {
	environment := withEnvironment(base, map[string]string{
		"ZENCHRON_CONTROL_PLANE_URL": "http://127.0.0.1:8080", "ZENCHRON_PROJECTS_ROOT": projectsRoot,
		"ZENCHRON_RELEASE_REVISION": revision,
	})
	// Every ZENCHRON_GITHUB_ setting (tokens, every role's App and key path, OAuth and webhook secrets) stays with the
	// control plane, so a role or setting added later cannot be forgotten here.
	environment = slices.DeleteFunc(environment, func(entry string) bool { return strings.HasPrefix(entry, "ZENCHRON_GITHUB_") })
	for _, key := range []string{"ZENCHRON_INSTALLATION_ID", "ZENCHRON_SESSION_SECRET", "ZENCHRON_PUBLIC_URL",
		"ZENCHRON_ACCESS_FILE", "ZENCHRON_DATA_DIR", "ZENCHRON_UPDATE_REPOSITORY", "ZENCHRON_LOCAL_STATUS_TOKEN"} {
		environment = withoutEnvironment(environment, key)
	}
	return environment
}
