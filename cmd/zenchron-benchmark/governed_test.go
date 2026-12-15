package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #954: -timeout bounds every request, the body read and the poll wait, not only the gaps between polls.
func TestGovernedCallsStopAtTheDeadline(t *testing.T) {
	release := make(chan struct{})
	handlers := map[string]http.HandlerFunc{
		"delayed success": func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(180 * time.Millisecond)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"g1"}`))
		},
		"stalled headers": func(_ http.ResponseWriter, r *http.Request) {
			select { // bounded, so a regression fails the test instead of hanging it
			case <-r.Context().Done():
			case <-release:
			case <-time.After(2 * time.Second):
			}
		},
		"partial body": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":`))
			w.(http.Flusher).Flush()
			select { // bounded, so a regression fails the test instead of hanging it
			case <-r.Context().Done():
			case <-release:
			case <-time.After(2 * time.Second):
			}
		},
		"accepted just before expiry": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		},
	}
	for name, handler := range handlers {
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		started := time.Now()
		graph, err := approve(ctx, api{server.URL}, "/approve")
		elapsed := time.Since(started)
		cancel()
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: graph %q, err %v; want a deadline error", name, graph, err)
		}
		if elapsed > time.Second {
			t.Errorf("%s: returned after %s, past the 50ms deadline", name, elapsed)
		}
	}
	t.Cleanup(func() { close(release) })
}

func TestAwaitGraphStopsAtTheDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"running"}`))
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := awaitGraph(ctx, api{server.URL}, "g1")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > time.Second {
		t.Fatalf("err %v after %s; want a deadline error well before the %s poll interval", err, time.Since(started),
			pollInterval)
	}
}

// governedArgs writes a single-task case file and returns governed's arguments against server, with timeout.
func governedArgs(t *testing.T, server *httptest.Server, timeout string) []string {
	t.Helper()
	caseFile := filepath.Join(t.TempDir(), "case.json")
	data := `{"case_id":"small-fix","corpus_version":"v","task":"fix it","hidden_acceptance_tests":{"a/a_test.go":"package a\n\nimport \"testing\"\n\nfunc TestHidden(t *testing.T) {}\n"}}`
	if err := os.WriteFile(caseFile, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return []string{"-case", caseFile, "-api", server.URL, "-project", "p", "-producer", "a", "-reviewer", "b",
		"-checkout", t.TempDir(), "-timeout", timeout}
}

// Review of #1054: a failed plan proposal names the objective already created, and a lost or unreadable proposal
// response says a plan may exist; a lost objective response does not pretend to identify it.
func TestGovernedErrorsNameOnlyKnownRemoteState(t *testing.T) {
	cases := map[string]struct {
		objective, plan http.HandlerFunc
		want            string
	}{
		"plan refused": {
			objective: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"obj-7"}`))
			},
			plan: func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "bad plan", http.StatusBadRequest) },
			want: "objective obj-7 was created",
		},
		"plan response lost": {
			objective: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"obj-7"}`))
			},
			plan: func(_ http.ResponseWriter, r *http.Request) {
				select { // bounded, so a regression fails the test instead of hanging it
				case <-r.Context().Done():
				case <-time.After(time.Second):
				}
			},
			want: "objective obj-7 was created and may have a proposed plan",
		},
		"plan response unreadable": {
			objective: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"obj-7"}`))
			},
			plan: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"revision":`))
			},
			want: "objective obj-7 was created and may have a proposed plan",
		},
		"objective response lost": {
			objective: func(_ http.ResponseWriter, r *http.Request) {
				select { // bounded, so a regression fails the test instead of hanging it
				case <-r.Context().Done():
				case <-time.After(time.Second):
				}
			},
			want: "may exist with an unknown id",
		},
		"objective response unreadable": {
			objective: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":`))
			},
			want: "may exist with an unknown id",
		},
	}
	for name, test := range cases {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /api/v1/objectives", test.objective)
		if test.plan != nil {
			mux.HandleFunc("POST /api/v1/objectives/obj-7/plans", test.plan)
		}
		server := httptest.NewServer(mux)
		err := governed(governedArgs(t, server, "200ms"))
		server.Close()
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: err %v; want it to contain %q", name, err, test.want)
		}
	}
}

// Review of #1054: a successful approval is never reported as an error, even when the deadline passes right after it;
// a failed one is a deadline or a refusal, never both.
func TestApprovalErrorClassifiesOnlyFailures(t *testing.T) {
	expired, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	<-expired.Done()
	if err := approvalError(expired, "obj-7", 1, nil); err != nil {
		t.Errorf("successful approval after the deadline: %v", err)
	}
	if err := approvalError(expired, "obj-7", 1, context.DeadlineExceeded); err == nil ||
		!strings.Contains(err.Error(), "may have been approved") || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("deadline: %v", err)
	}
	refusal := approvalError(context.Background(), "obj-7", 1, errors.New("approval refused: problems"))
	if refusal == nil || strings.Contains(refusal.Error(), "may have been approved") ||
		!strings.Contains(refusal.Error(), "objective obj-7 plan 1") {
		t.Errorf("refusal: %v", refusal)
	}
}
