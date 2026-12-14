//go:build linux

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// #964: a command that leaves a helper holding its output returns promptly, with its output, and the helper is gone.
func TestCommandWithBackgroundHelperReturnsPromptlyAndHelperIsStopped(t *testing.T) {
	command := exec.Command("/bin/sh", "-c", "sleep 30 & echo $! ready")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	output := &tail{}
	started := time.Now()
	exit, text, _ := runAndReap(command, output)
	if elapsed := time.Since(started); elapsed > outputDrain+2*time.Second {
		t.Fatalf("took %s", elapsed)
	}
	fields := strings.Fields(text)
	if exit != 0 || len(fields) != 2 || fields[1] != "ready" {
		t.Fatalf("exit %d, output %q", exit, text)
	}
	helper, err := strconv.Atoi(fields[0])
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); isRunning(helper); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("helper %d still running", helper)
		}
	}
	if exit, text, _ := runAndReap(exec.Command("/bin/sh", "-c", "exit 3"), &tail{}); exit != 3 {
		t.Fatalf("next command: exit %d, %q", exit, text)
	}
}

// #964: a background writer that keeps writing after the command exits does not change the command's exit, and the
// output collected up to the drain limit is reported as incomplete rather than as the command's whole output.
func TestBackgroundWriterOutputIsReportedIncomplete(t *testing.T) {
	command := exec.Command("/bin/sh", "-c", "echo ready; (while :; do echo tick; sleep 0.05; done) &")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	started := time.Now()
	exit, text, incomplete := runAndReap(command, &tail{})
	if elapsed := time.Since(started); elapsed > outputDrain+2*time.Second {
		t.Fatalf("took %s", elapsed)
	}
	if exit != 0 || !incomplete || !strings.HasPrefix(text, "ready\n") {
		t.Fatalf("exit %d, incomplete %v, output %q", exit, incomplete, text)
	}
}

// A command whose output closed when it exited is complete, including one that fails.
func TestCompleteOutputIsNotReportedIncomplete(t *testing.T) {
	for script, want := range map[string]int{"echo done": 0, "echo done; exit 4": 4} {
		exit, text, incomplete := runAndReap(exec.Command("/bin/sh", "-c", script), &tail{})
		if exit != want || incomplete || text != "done\n" {
			t.Errorf("%s: exit %d, incomplete %v, output %q", script, exit, incomplete, text)
		}
	}
}

// isRunning is false once pid has exited, including as an unreaped zombie: as PID 1 the guest does not reap orphans.
func isRunning(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z"
}

// #964: the host decodes output_incomplete; cmd/zenchron-worker's TestIncompleteOutputNoteSurvivesIntoTheReportedEvent
// starts from this wire form.
func TestIncompleteOutputIsOnTheResultLine(t *testing.T) {
	line, err := json.Marshal(result{Nonce: "n1", Run: "r1", Commit: "c1", Output: "ready\n", OutputIncomplete: true})
	want := `{"nonce":"n1","run":"r1","commit":"c1","command":0,"exit":0,"output":"ready\n","output_incomplete":true}`
	if err != nil || string(line) != want {
		t.Fatalf("result line = %s, %v; want %s", line, err, want)
	}
}
