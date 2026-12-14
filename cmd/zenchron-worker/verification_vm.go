package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// verificationVM is a repository's choice of verification in a VM (docs/architecture/verification-vm.md): a
// vfkit guest with no network device, booted from an immutable base image for one verification session only.
type verificationVM struct {
	// Image is a directory written by scripts/build-verification-image.sh.
	Image     string `json:"image"`
	CPUs      int    `json:"cpus"`
	MemoryMiB int    `json:"memory_mib"`
}

const (
	defaultVMCPUs      = 2
	defaultVMMemoryMiB = 2048
	maxVMCPUs          = 8
	minVMMemoryMiB     = 1024
	maxVMMemoryMiB     = 8192
	// The guest writes one line per command with at most 1500 bytes of output; anything near these limits is not
	// the guest program speaking, and the VM is stopped.
	vmResultLimit  = 64 << 10
	vmConsoleLimit = 1 << 20
	vmPollInterval = 200 * time.Millisecond
	// The run disk has about 2.3 GiB free; the input is extracted onto it.
	vmInputLimit       = 1 << 30
	vmModuleCacheLimit = 1 << 30
)

var (
	errVerificationVMUnavailable = errors.New("the verification VM is unavailable")
	// errVMInputRejected is the candidate's doing: its files or dependencies exceed what a session may carry, or it
	// requires Go modules the proxy does not serve or whose checksums do not verify.
	errVMInputRejected = errors.New("the candidate's verification input was rejected")
)

// goModuleProxy is the only source of the candidate's Go modules. Tests point it at a local listener.
var goModuleProxy = "https://proxy.golang.org"

func (vm *verificationVM) validate() error {
	if !filepath.IsAbs(vm.Image) || filepath.Clean(vm.Image) != vm.Image {
		return fmt.Errorf("verification_vm image %q must be an absolute, clean path", vm.Image)
	}
	if vm.CPUs < 0 || vm.CPUs > maxVMCPUs {
		return fmt.Errorf("verification_vm cpus must be between 1 and %d, or 0 for the default %d", maxVMCPUs, defaultVMCPUs)
	}
	if vm.MemoryMiB != 0 && (vm.MemoryMiB < minVMMemoryMiB || vm.MemoryMiB > maxVMMemoryMiB) {
		return fmt.Errorf("verification_vm memory_mib must be between %d and %d, or 0 for the default %d",
			minVMMemoryMiB, maxVMMemoryMiB, defaultVMMemoryMiB)
	}
	return nil
}

// vfkitArguments boots the guest with the run's disk clone, the read-only input and two serial ports: the console
// and the result channel. There is deliberately no network, file-sharing, vsock or REST device.
func (vm *verificationVM) vfkitArguments(vfkit, disk, input, console, results string) []string {
	cpus, memory := vm.CPUs, vm.MemoryMiB
	if cpus == 0 {
		cpus = defaultVMCPUs
	}
	if memory == 0 {
		memory = defaultVMMemoryMiB
	}
	return []string{vfkit, "--cpus", fmt.Sprint(cpus), "--memory", fmt.Sprint(memory),
		"--kernel", filepath.Join(vm.Image, "Image"), "--initrd", filepath.Join(vm.Image, "initrd.cpio"),
		"--kernel-cmdline", "console=hvc0 quiet zenchron.mode=verify",
		"--device", "virtio-blk,path=" + disk, "--device", "virtio-blk,path=" + input + ",readonly",
		"--device", "virtio-serial,logFilePath=" + console, "--device", "virtio-serial,logFilePath=" + results}
}

// vmAvailability returns the vfkit path, or why VM verification cannot run here. Only Apple silicon macOS runs the
// guest; everything else is reported unavailable, never verified another way.
func vmAvailability(vm *verificationVM, goos, goarch string, lookPath func(string) (string, error)) (string, error) {
	if goos != "darwin" || goarch != "arm64" {
		return "", fmt.Errorf("%w: it needs macOS on Apple silicon, not %s/%s", errVerificationVMUnavailable, goos, goarch)
	}
	vfkit, err := lookPath("vfkit")
	if err != nil {
		return "", fmt.Errorf("%w: %v", errVerificationVMUnavailable, err)
	}
	for _, name := range []string{"Image", "initrd.cpio", "root.img", "go-version"} {
		if _, err := os.Stat(filepath.Join(vm.Image, name)); err != nil {
			return "", fmt.Errorf("%w: image: %v", errVerificationVMUnavailable, err)
		}
	}
	return vfkit, nil
}

// vmManifest tells the guest what to run. Its nonce never reaches the candidate, and every result line must echo
// it with the run and commit, so a result cannot be taken from another run or another candidate.
type vmManifest struct {
	Nonce    string     `json:"nonce"`
	Run      string     `json:"run"`
	Commit   string     `json:"commit"`
	Commands [][]string `json:"commands"`
	Time     int64      `json:"time"`
	// Environment is the repository's worker.json environment as the guest may use it (#869).
	Environment []string `json:"environment,omitempty"`
}

type vmResult struct {
	Nonce   string `json:"nonce"`
	Run     string `json:"run"`
	Commit  string `json:"commit"`
	Command int    `json:"command"`
	Exit    int    `json:"exit"`
	Output  string `json:"output"`
	// OutputIncomplete says the guest stopped collecting output a background process still held after the command
	// exited (#964); an older guest never sets it.
	OutputIncomplete bool   `json:"output_incomplete"`
	Done             bool   `json:"done"`
	Error            string `json:"error"`
	// Rejected says the candidate's input could not be unpacked in the guest, for example on a full disk.
	Rejected string `json:"rejected"`
}

// runVMVerification verifies the commit gitDir's HEAD names in a fresh guest and removes everything it made. The
// timeout covers the whole session, from packing the input to the guest's power-off. An error is the environment's
// failure, never the candidate's.
func runVMVerification(
	ctx context.Context, workspace runWorkspace, vm *verificationVM, gitDir string, commands [][]string,
	timeout time.Duration, emit func(kind, message string),
) (string, error) {
	vfkit, err := vmAvailability(vm, runtime.GOOS, runtime.GOARCH, exec.LookPath)
	if err != nil {
		return "", err
	}
	verifyCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	status, err := runVMSession(verifyCtx, workspace, vm, vfkit, gitDir, commands, emit)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(verifyCtx.Err(), context.DeadlineExceeded):
		emit("verification", fmt.Sprintf("timed out after %s in the verification VM session", timeout))
		return workerapi.VerificationFailed, nil
	case errors.Is(err, errVMInputRejected):
		emit("verification", "failed: "+err.Error())
		return workerapi.VerificationFailed, nil
	}
	return status, err
}

func runVMSession(
	ctx context.Context, workspace runWorkspace, vm *verificationVM, vfkit, gitDir string, commands [][]string,
	emit func(kind, message string),
) (string, error) {
	directory := filepath.Join(workspace.tempDir, "vm")
	if err := os.Mkdir(directory, 0o700); err != nil {
		return "", fmt.Errorf("create the verification VM directory: %w", err)
	}
	defer os.RemoveAll(directory)
	head, err := gitOutput(ctx, "--git-dir="+gitDir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolve the candidate: %w", err)
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	environment, withheld := guestEnvironment(workspace.repositoryEnvironment)
	if len(withheld) > 0 {
		emit("verification", "Not passed to the verification VM: "+strings.Join(withheld, ", ")+".")
	}
	manifest := vmManifest{Nonce: hex.EncodeToString(nonce), Run: filepath.Base(workspace.path),
		Commit: strings.TrimSpace(head), Commands: commands, Time: time.Now().Unix(), Environment: environment}
	input := filepath.Join(directory, "input.tar")
	if err := writeVMInput(ctx, input, directory, gitDir, vm, manifest, workspace); err != nil {
		return "", err
	}
	disk := filepath.Join(directory, "disk.img")
	// An APFS clone: the base image is never written, and the run's disk costs only what the run writes.
	if output, err := exec.CommandContext(ctx, "/bin/cp", "-c", filepath.Join(vm.Image, "root.img"), disk).CombinedOutput(); err != nil {
		return "", fmt.Errorf("clone the base image: %v: %s", err, output)
	}
	if err := os.Chmod(disk, 0o600); err != nil {
		return "", err
	}
	console, results := filepath.Join(directory, "console.log"), filepath.Join(directory, "results.log")
	stopReason, exitErr, err := runGuest(ctx, workspace, vm.vfkitArguments(vfkit, disk, input, console, results), console, results)
	if err != nil || ctx.Err() != nil {
		return "", errors.Join(err, ctx.Err())
	}
	if stopReason != "" {
		emit("verification", "failed: the verification VM was stopped because "+stopReason)
		return workerapi.VerificationFailed, nil
	}
	data, err := os.ReadFile(results)
	if err != nil {
		return "", fmt.Errorf("read the verification VM results: %w", err)
	}
	return judgeVMResults(data, manifest, exitErr, emit)
}

// runGuest runs vfkit under the attempt's owner, so a cancelled run or a dead worker stops the guest like any
// other run process, and stops it early when a serial log outgrows its limit. stopReason names such a stop.
func runGuest(
	ctx context.Context, workspace runWorkspace, arguments []string, console, results string,
) (stopReason string, exitErr error, err error) {
	output := &tailBuffer{limit: verificationOutputTail}
	command := workspace.owner.command(ctx, arguments)
	command.Stdout, command.Stderr = output, output
	sweep, err := workspace.owner.start(command)
	if err != nil {
		return "", nil, fmt.Errorf("start vfkit: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	ticker := time.NewTicker(vmPollInterval)
	defer ticker.Stop()
	for {
		select {
		case waitErr := <-exited:
			sweep()
			if stopReason == "" {
				// The final sizes decide, so a guest that exits before the next poll meets the same limit (#969).
				stopReason = oversizedLog(console, vmConsoleLimit, results, vmResultLimit)
			}
			if waitErr != nil && stopReason == "" && ctx.Err() == nil {
				waitErr = fmt.Errorf("%w: %s", waitErr, output.String())
			}
			return stopReason, waitErr, nil
		case <-ticker.C:
			if stopReason == "" {
				stopReason = oversizedLog(console, vmConsoleLimit, results, vmResultLimit)
				if stopReason != "" {
					_ = command.Cancel()
				}
			}
		}
	}
}

func oversizedLog(console string, consoleLimit int64, results string, resultLimit int64) string {
	if info, err := os.Stat(results); err == nil && info.Size() > resultLimit {
		return "its result channel exceeded the output limit"
	}
	if info, err := os.Stat(console); err == nil && info.Size() > consoleLimit {
		return "its console exceeded the output limit"
	}
	return ""
}

// incompleteOutputNote qualifies a passed command whose output the guest stopped collecting (#964). A failed
// command's output may be incomplete too, but the guest cannot tell, so it carries no note.
const incompleteOutputNote = " (output incomplete: a background process still held the output when the command " +
	"exited, so later output was not collected)"

// judgeVMResults reads the guest's result lines, which are untrusted: each must carry this session's nonce, run
// and commit, commands must report in order, and the session must end with a done line.
func judgeVMResults(data []byte, manifest vmManifest, exitErr error, emit func(kind, message string)) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 4096), vmResultLimit)
	next := 0
	for scanner.Scan() {
		var line vmResult
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			return "", fmt.Errorf("the verification VM wrote an unreadable result: %w", err)
		}
		if line.Error != "" && line.Nonce == "" {
			return "", fmt.Errorf("the verification VM could not start verification: %s", truncateText(line.Error, verificationOutputTail))
		}
		if line.Nonce != manifest.Nonce || line.Run != manifest.Run || line.Commit != manifest.Commit {
			return "", errors.New("the verification VM reported a result for another session")
		}
		if line.Rejected != "" {
			emit("verification", "failed: the candidate's input could not be unpacked in the verification VM: "+
				truncateText(line.Rejected, verificationOutputTail))
			return workerapi.VerificationFailed, nil
		}
		if line.Done {
			if next == len(manifest.Commands) {
				return workerapi.VerificationPassed, nil
			}
			return "", errors.New("the verification VM finished without reporting every command")
		}
		if line.Command != next || next >= len(manifest.Commands) {
			return "", errors.New("the verification VM reported commands out of order")
		}
		label := strings.Join(manifest.Commands[next], " ")
		if line.Exit != 0 {
			emit("verification", fmt.Sprintf("failed: %s\n%s", label, truncateText(line.Output, verificationOutputTail)))
			return workerapi.VerificationFailed, nil
		}
		if line.OutputIncomplete {
			// The reporter keeps only the head of a long message, so the label gives way to the note.
			label = truncateText(label, workerapi.MaxEventMessageSize-len("passed: ")-len(incompleteOutputNote)) +
				incompleteOutputNote
		}
		emit("verification", "passed: "+label)
		next++
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("the verification VM's result channel is malformed: %w", err)
	}
	if exitErr != nil {
		return "", fmt.Errorf("vfkit: %w", exitErr)
	}
	emit("verification", "failed: the verification VM stopped before reporting every command")
	return workerapi.VerificationFailed, nil
}
