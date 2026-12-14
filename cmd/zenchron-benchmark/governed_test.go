package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
