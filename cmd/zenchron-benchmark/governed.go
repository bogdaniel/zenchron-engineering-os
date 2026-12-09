package main

import (
	"bytes"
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

func (client api) call(method, path string, body any, want ...int) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, client.base+path, reader)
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

func (client api) decode(method, path string, body, target any, want int) error {
	_, data, err := client.call(method, path, body, want)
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
	timeout := flags.Duration("timeout", time.Hour, "longest wait for approval and for the work graph")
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
	deadline := time.Now().Add(*timeout)
	var objective struct {
		ID string `json:"id"`
	}
	if err := client.decode(http.MethodPost, "/api/v1/objectives",
		map[string]string{"title": "Benchmark " + item.CaseID, "description": item.Task}, &objective,
		http.StatusCreated); err != nil {
		return err
	}
	var plan struct {
		Revision int      `json:"revision"`
		Status   string   `json:"status"`
		Problems []string `json:"problems"`
	}
	if err := client.decode(http.MethodPost, "/api/v1/objectives/"+objective.ID+"/plans", map[string]any{
		"project_id": *project, "plan": item.SingleProducerPlan(*producer, *reviewer)}, &plan,
		http.StatusCreated); err != nil {
		return err
	}
	if plan.Status != "proposed" {
		return fmt.Errorf("plan is %s: %s", plan.Status, strings.Join(plan.Problems, "; "))
	}
	approvePath := fmt.Sprintf("/api/v1/objectives/%s/plans/%d/approve", objective.ID, plan.Revision)
	graphID, err := approve(client, approvePath, deadline)
	if err != nil {
		return err
	}
	graph, err := awaitGraph(client, graphID, deadline)
	if err != nil {
		return err
	}
	_, report, err := client.call(http.MethodGet, "/api/v1/work-graphs/"+graphID+"/report", nil, http.StatusOK)
	if err != nil {
		return err
	}
	return governedResult(report, item, graph, *checkout)
}

// approve retries while the control plane answers 202 (the worker is checking the plan's source). A 409 is a refusal
// (plan problems, a missing reviewer workspace, another plan executing) and is reported at once.
func approve(client api, path string, deadline time.Time) (string, error) {
	for {
		status, data, err := client.call(http.MethodPost, path, nil,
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
		if time.Now().After(deadline) {
			return "", fmt.Errorf("approval still answers HTTP %d at the deadline: %s", status, data)
		}
		time.Sleep(pollInterval)
	}
}

// finishedGraph is the part of a finished work graph a result needs.
type finishedGraph struct {
	Status     string `json:"status"`
	BaseCommit string `json:"base_commit"`
}

// awaitGraph polls the work graph until it is completed, failed or cancelled.
func awaitGraph(client api, graphID string, deadline time.Time) (finishedGraph, error) {
	for {
		var graph finishedGraph
		err := client.decode(http.MethodGet, "/api/v1/work-graphs/"+graphID, nil, &graph, http.StatusOK)
		if err != nil {
			return graph, err
		}
		if slices.Contains([]string{"completed", "failed", "cancelled"}, graph.Status) {
			return graph, nil
		}
		if time.Now().After(deadline) {
			return graph, fmt.Errorf("work graph %s is still %s at the deadline", graphID, graph.Status)
		}
		time.Sleep(pollInterval)
	}
}

// governedResult builds the result from the delivery report and runs the hidden tests on the integrated candidate.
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
