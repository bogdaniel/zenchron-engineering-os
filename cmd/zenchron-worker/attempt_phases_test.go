package main

import (
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

func TestAttemptClockAccumulatesPhases(t *testing.T) {
	at := time.Unix(0, 0)
	clock := attemptClock{now: func() time.Time { return at }}
	step := func(seconds int, phase string) {
		at = at.Add(time.Duration(seconds) * time.Second)
		clock.enter(phase)
	}
	step(0, workerapi.PhaseRepositoryPreparation)
	step(2, workerapi.PhaseProviderExecution)
	step(30, workerapi.PhaseCandidateCommit)
	step(1, workerapi.PhaseVerification)
	step(5, workerapi.PhasePublication)
	step(3, workerapi.PhasePublication) // re-entering accumulates
	at = at.Add(time.Second)
	phases := clock.finish()
	want := map[string]float64{workerapi.PhaseRepositoryPreparation: 2, workerapi.PhaseProviderExecution: 30,
		workerapi.PhaseCandidateCommit: 1, workerapi.PhaseVerification: 5, workerapi.PhasePublication: 4}
	if len(phases) != len(want) || !workerapi.ValidAttemptPhases(phases) {
		t.Fatalf("phases = %#v", phases)
	}
	for _, phase := range phases {
		if phase.Seconds != want[phase.Name] {
			t.Errorf("%s = %v, want %v", phase.Name, phase.Seconds, want[phase.Name])
		}
	}
}

func TestValidAttemptPhasesRejectsUnknownRepeatedAndNegative(t *testing.T) {
	for _, phases := range [][]workerapi.AttemptPhase{
		{{Name: "thinking", Seconds: 1}},
		{{Name: workerapi.PhaseVerification, Seconds: 1}, {Name: workerapi.PhaseVerification, Seconds: 1}},
		{{Name: workerapi.PhaseVerification, Seconds: -1}},
	} {
		if workerapi.ValidAttemptPhases(phases) {
			t.Errorf("accepted %#v", phases)
		}
	}
}

// A reporter built without a clock still times phases (the zero value reads the wall clock).
func TestZeroAttemptClockReadsTheWallClock(t *testing.T) {
	var clock attemptClock
	clock.enter(workerapi.PhaseVerification)
	if phases := clock.finish(); len(phases) != 1 || phases[0].Seconds < 0 {
		t.Fatalf("phases = %#v", phases)
	}
}
