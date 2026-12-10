package main

import (
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// attemptClock times the phases of one attempt. Entering a phase ends the previous one; a phase entered twice
// accumulates. It is used from the attempt's own goroutine only. The zero value reads the wall clock.
type attemptClock struct {
	now     func() time.Time
	current string
	since   time.Time
	phases  []workerapi.AttemptPhase
}

func (clock *attemptClock) enter(phase string) {
	clock.stop()
	clock.current, clock.since = phase, clock.read()
}

func (clock *attemptClock) stop() {
	if clock.current == "" {
		return
	}
	elapsed := clock.read().Sub(clock.since).Seconds()
	for index := range clock.phases {
		if clock.phases[index].Name == clock.current {
			clock.phases[index].Seconds += elapsed
			clock.current = ""
			return
		}
	}
	clock.phases = append(clock.phases, workerapi.AttemptPhase{Name: clock.current, Seconds: elapsed})
	clock.current = ""
}

func (clock *attemptClock) read() time.Time {
	if clock.now == nil {
		return time.Now()
	}
	return clock.now()
}

// finish ends the running phase and returns every measured phase.
func (clock *attemptClock) finish() []workerapi.AttemptPhase {
	clock.stop()
	return clock.phases
}
