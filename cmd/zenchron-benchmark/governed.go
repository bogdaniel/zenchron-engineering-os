package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/benchmark"
)

// pollInterval spaces approval retries and work-graph polls.
const pollInterval = 5 * time.Second

// api calls a local unauthenticated control plane. Origin equals the base, as a same-origin browser would send.
type api struct{ base string }

// call sends one request. ctx bounds the whole request, the body read included, so a stalled server cannot outlive the
// benchmark's -timeout (#954). The status is 0 when no complete response was read.
func (client api) call(ctx context.Context, method, path string, body any, want ...int) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, client.base+path, reader)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Origin", client.base)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, err
	}
	if len(want) > 0 && !slices.Contains(want, response.StatusCode) {
		return response.StatusCode, data, fmt.Errorf("%s %s: HTTP %d: %s", method, path, response.StatusCode, data)
	}
	return response.StatusCode, data, nil
}

func (client api) decode(ctx context.Context, method, path string, body, target any, want int) error {
	_, data, err := client.call(ctx, method, path, body, want)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

// governed runs a single-producer Zenchron delivery of a case and prints its result.
func governed(args []string) error {
	flags := flag.NewFlagSet("governed", flag.ContinueOnError)
	caseFile := flags.String("case", "", "case file")
	base := flags.String("api", "", "control plane base URL, such as http://127.0.0.1:8080")
	project := flags.String("project", "", "project id")
	producer := flags.String("producer", "", "producer agent profile id")
	reviewer := flags.String("reviewer", "", "reviewer agent profile id")
	checkout := flags.String("checkout", "", "the project's checkout holding the integrated candidate")
	timeout := flags.Duration("timeout", time.Hour, "deadline of the remote exchange: objective, plan, approval, "+
		"work-graph polling and report (not the hidden acceptance run after it)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *caseFile == "" || *base == "" || *project == "" || *producer == "" || *reviewer == "" || *checkout == "" ||
		flags.NArg() != 0 {
		return errors.New(usage)
	}
	item, err := benchmark.ReadCaseFile(*caseFile)
	if err != nil {
		return err
	}
	if len(item.DirectSteps()) != 1 || item.Task == "" {
		return fmt.Errorf("case %s has a two-task protocol; its governed arm is run by hand "+
			"(docs/features/leverage-benchmark.md)",
			item.CaseID)
	}
	client := api{strings.TrimSuffix(*base, "/")}
	// ctx bounds only the remote exchange; the hidden acceptance in governedResult runs after it without this deadline.
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	objectiveID, err := createObjective(ctx, client, item)
	if err != nil {
		return err
	}
	var plan struct {
		Revision int      `json:"revision"`
		Status   string   `json:"status"`
		Problems []string `json:"problems"`
	}
	status, data, err := client.call(ctx, http.MethodPost, "/api/v1/objectives/"+objectiveID+"/plans",
		map[string]any{"project_id": *project, "plan": item.SingleProducerPlan(*producer, *reviewer)},
		http.StatusCreated)
	if err != nil && status != 0 {
		return fmt.Errorf("objective %s was created and is not cancelled; proposing its plan: %w", objectiveID, err)
	}
	if err == nil {
		err = json.Unmarshal(data, &plan)
	}
	if err != nil { // the response was lost or unreadable, so the control plane may have stored the plan
		return fmt.Errorf("objective %s was created and may have a proposed plan; neither is cancelled, check before "+
			"rerunning: %w", objectiveID, err)
	}
	if plan.Status != "proposed" {
		return fmt.Errorf("objective %s plan %d is %s: %s", objectiveID, plan.Revision, plan.Status,
			strings.Join(plan.Problems, "; "))
	}
	approvePath := fmt.Sprintf("/api/v1/objectives/%s/plans/%d/approve", objectiveID, plan.Revision)
	graphID, err := approve(ctx, client, approvePath)
	if err := approvalError(ctx, objectiveID, plan.Revision, err); err != nil {
		return err
	}
	graph, err := awaitGraph(ctx, client, graphID)
	if err != nil {
		return fmt.Errorf("work graph %s was started and is not cancelled: %w", graphID, err)
	}
	_, report, err := client.call(ctx, http.MethodGet, "/api/v1/work-graphs/"+graphID+"/report", nil, http.StatusOK)
	if err != nil {
		return fmt.Errorf("work graph %s is %s; reading its report: %w", graphID, graph.Status, err)
	}
	return governedResult(report, item, graph, *checkout)
}

// createObjective creates the case's objective and returns its id. When the response is lost or unreadable the
// objective may still exist, and the error says its id is unknown.
func createObjective(ctx context.Context, client api, item benchmark.CaseFile) (string, error) {
	status, data, err := client.call(ctx, http.MethodPost, "/api/v1/objectives",
		map[string]string{"title": "Benchmark " + item.CaseID, "description": item.Task}, http.StatusCreated)
	if err != nil && status != 0 {
		return "", err
	}
	var objective struct {
		ID string `json:"id"`
	}
	if err == nil {
		err = json.Unmarshal(data, &objective)
	}
	if err == nil && objective.ID == "" {
		err = fmt.Errorf("response %s has no id", data)
	}
	if err != nil {
		return "", fmt.Errorf("creating the objective: an objective may exist with an unknown id; check before "+
			"rerunning: %w", err)
	}
	return objective.ID, nil
}

// approvalError classifies a failed approval: past the deadline the plan may have been approved, otherwise it was
// refused or failed. A successful approval is never an error, even when the deadline passed just after it.
func approvalError(ctx context.Context, objectiveID string, revision int, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("objective %s plan %d was created and may have been approved; check it before rerunning: %w",
			objectiveID, revision, err)
	}
	return fmt.Errorf("objective %s plan %d: %w", objectiveID, revision, err)
}

// approve retries while the control plane answers 202 (the worker is checking the plan's source). A 409 is a refusal
// (plan problems, a missing reviewer workspace, another plan executing) and is reported at once. It gives up when ctx
// ends, also mid-request.
func approve(ctx context.Context, client api, path string) (string, error) {
	for {
		status, data, err := client.call(ctx, http.MethodPost, path, nil,
			http.StatusCreated, http.StatusAccepted, http.StatusConflict)
		if err != nil {
			return "", err
		}
		if status == http.StatusConflict {
			return "", fmt.Errorf("approval refused: %s", data)
		}
		if status == http.StatusCreated {
			var graph struct {
				ID string `json:"id"`
			}
			return graph.ID, json.Unmarshal(data, &graph)
		}
		if err := wait(ctx); err != nil {
			return "", fmt.Errorf("approval still answers HTTP %d at the deadline: %w", status, err)
		}
	}
}

// wait sleeps one poll interval, or less when ctx ends first.
func wait(ctx context.Context) error {
	timer := time.NewTimer(pollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// finishedGraph is the part of a finished work graph a result needs.
type finishedGraph struct {
	Status     string `json:"status"`
	BaseCommit string `json:"base_commit"`
}

// awaitGraph polls the work graph until it is completed, failed or cancelled, or ctx ends.
func awaitGraph(ctx context.Context, client api, graphID string) (finishedGraph, error) {
	for {
		var graph finishedGraph
		err := client.decode(ctx, http.MethodGet, "/api/v1/work-graphs/"+graphID, nil, &graph, http.StatusOK)
		if err != nil {
			return graph, err
		}
		if slices.Contains([]string{"completed", "failed", "cancelled"}, graph.Status) {
			return graph, nil
		}
		if err := wait(ctx); err != nil {
			return graph, fmt.Errorf("work graph %s is still %s at the deadline: %w", graphID, graph.Status, err)
		}
	}
}

// governedResult builds the result from the delivery report and runs the hidden tests on the integrated candidate.
// The acceptance run is not bounded by -timeout (see acceptance for its bounds).
func governedResult(report []byte, item benchmark.CaseFile, graph finishedGraph, checkout string) error {
	header, candidate, err := benchmark.GovernedHeader(report, item, graph.BaseCommit)
	if err != nil {
		return err
	}
	result, err := benchmark.FromDeliveryReport(report, header)
	if err != nil {
		return err
	}
	if candidate == "" {
		result.Notes = append(result.Notes,
			"graph "+graph.Status+" without an integrated candidate; hidden acceptance not run")
		return printJSON(result)
	}
	outcome, err := acceptance(checkout, candidate, item)
	if err != nil {
		return err
	}
	outcome.Record(&result)
	return printJSON(result)
}
