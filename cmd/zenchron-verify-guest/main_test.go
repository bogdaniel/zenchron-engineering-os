//go:build linux

package main

import (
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
	exit, text := runAndReap(command, output)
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
	if exit, text := runAndReap(exec.Command("/bin/sh", "-c", "exit 3"), &tail{}); exit != 3 {
		t.Fatalf("next command: exit %d, %q", exit, text)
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
