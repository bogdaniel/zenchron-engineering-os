package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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
)

var errVerificationVMUnavailable = errors.New("the verification VM is unavailable")

func (vm *verificationVM) validate() error {
	if !filepath.IsAbs(vm.Image) || filepath.Clean(vm.Image) != vm.Image {
		return fmt.Errorf("verification_vm image %q must be an absolute, clean path", vm.Image)
	}
	if vm.CPUs < 0 || vm.CPUs > maxVMCPUs {
		return fmt.Errorf("verification_vm cpus must be between 1 and %d", maxVMCPUs)
	}
	if vm.MemoryMiB != 0 && (vm.MemoryMiB < minVMMemoryMiB || vm.MemoryMiB > maxVMMemoryMiB) {
		return fmt.Errorf("verification_vm memory_mib must be between %d and %d", minVMMemoryMiB, maxVMMemoryMiB)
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
}

type vmResult struct {
	Nonce   string `json:"nonce"`
	Run     string `json:"run"`
	Commit  string `json:"commit"`
	Command int    `json:"command"`
	Exit    int    `json:"exit"`
	Output  string `json:"output"`
	Done    bool   `json:"done"`
	Error   string `json:"error"`
}

// runVMVerification verifies the commit gitDir's HEAD names in a fresh guest and removes everything it made. An
// error is the environment's failure, never the candidate's.
func runVMVerification(
	ctx context.Context, workspace runWorkspace, vm *verificationVM, gitDir string, commands [][]string,
	timeout time.Duration, emit func(kind, message string),
) (string, error) {
	vfkit, err := vmAvailability(vm, runtime.GOOS, runtime.GOARCH, exec.LookPath)
	if err != nil {
		return "", err
	}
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
	manifest := vmManifest{Nonce: hex.EncodeToString(nonce), Run: filepath.Base(workspace.path),
		Commit: strings.TrimSpace(head), Commands: commands, Time: time.Now().Unix()}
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
	verifyCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stopReason, exitErr, err := runGuest(verifyCtx, workspace, vm.vfkitArguments(vfkit, disk, input, console, results), console, results)
	if err != nil {
		return "", err
	}
	if errors.Is(verifyCtx.Err(), context.DeadlineExceeded) {
		emit("verification", fmt.Sprintf("timed out after %s in the verification VM", timeout))
		return workerapi.VerificationFailed, nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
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
		emit("verification", "passed: "+label)
		next++
	}
	if exitErr != nil {
		return "", fmt.Errorf("vfkit: %w", exitErr)
	}
	emit("verification", "failed: the verification VM stopped before reporting every command")
	return workerapi.VerificationFailed, nil
}

// writeVMInput writes the guest's read-only input disk: the manifest, the candidate as `git archive` produces it,
// and offline dependencies: a Go module cache downloaded on the host from the candidate's go.mod and go.sum, and
// the project's npm cache. Nothing else from the host is in it.
func writeVMInput(
	ctx context.Context, path, directory, gitDir string, vm *verificationVM, manifest vmManifest, workspace runWorkspace,
) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := tar.NewWriter(file)
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if err := writeTarFile(writer, "manifest.json", encoded); err != nil {
		return err
	}
	if err := writeCandidateArchive(ctx, writer, gitDir, manifest.Commit); err != nil {
		return fmt.Errorf("archive the candidate: %w", err)
	}
	modules, err := downloadGoModules(ctx, directory, gitDir, vm, manifest.Commit, workspace.environment)
	if err != nil {
		return err
	}
	if modules != "" {
		if err := writeTarTree(writer, "gomodcache", modules); err != nil {
			return fmt.Errorf("pack the Go module cache: %w", err)
		}
	}
	if cache := npmCache(workspace.agentEnvironment); cache != "" {
		if err := writeTarTree(writer, "npm-cache", cache); err != nil {
			return fmt.Errorf("pack the npm cache: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return file.Close()
}

func writeTarFile(writer *tar.Writer, name string, content []byte) error {
	if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err := writer.Write(content)
	return err
}

// writeCandidateArchive copies `git archive` of the commit under candidate/.
func writeCandidateArchive(ctx context.Context, writer *tar.Writer, gitDir, commit string) error {
	archive := gitCommand(ctx, "--git-dir="+gitDir, "archive", "--format=tar", commit)
	stdout, err := archive.StdoutPipe()
	if err != nil {
		return err
	}
	if err := archive.Start(); err != nil {
		return err
	}
	reader := tar.NewReader(stdout)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = archive.Process.Kill()
			_ = archive.Wait()
			return err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		header.Name = "candidate/" + header.Name
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if _, err := io.Copy(writer, reader); err != nil {
			return err
		}
	}
	return archive.Wait()
}

// writeTarTree adds a host directory under prefix: directories, regular files and symbolic links only.
func writeTarTree(writer *tar.Writer, prefix, root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		link := ""
		if entry.Type()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		} else if !entry.IsDir() && !entry.Type().IsRegular() {
			return nil
		}
		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(filepath.Join(prefix, relative))
		header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(writer, file)
		return err
	})
}

// downloadGoModules fills a module cache from the candidate's root go.mod and go.sum, read from Git rather than the
// worktree, and returns it; "" when the candidate has no go.mod. A go directive newer than the image's Go is the
// environment's limit, so it is reported unavailable rather than failing the candidate.
func downloadGoModules(
	ctx context.Context, directory, gitDir string, vm *verificationVM, commit string, environment []string,
) (string, error) {
	listed, err := gitOutput(ctx, "--git-dir="+gitDir, "ls-tree", "--name-only", commit, "--", "go.mod", "go.sum")
	if err != nil {
		return "", fmt.Errorf("list the candidate's Go module files: %w", err)
	}
	files := strings.Fields(listed)
	if !slices.Contains(files, "go.mod") {
		return "", nil
	}
	goMod, err := gitOutput(ctx, "--git-dir="+gitDir, "show", commit+":go.mod")
	if err != nil {
		return "", fmt.Errorf("read the candidate's go.mod: %w", err)
	}
	imageGo, err := os.ReadFile(filepath.Join(vm.Image, "go-version"))
	if err != nil {
		return "", fmt.Errorf("%w: %v", errVerificationVMUnavailable, err)
	}
	if required := goDirective(goMod); required != "" && version.Compare("go"+required, strings.TrimSpace(string(imageGo))) > 0 {
		return "", fmt.Errorf("%w: the candidate needs go %s and the image has %s", errVerificationVMUnavailable,
			required, strings.TrimSpace(string(imageGo)))
	}
	module := filepath.Join(directory, "gomod")
	if err := os.Mkdir(module, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte(goMod), 0o600); err != nil {
		return "", err
	}
	if slices.Contains(files, "go.sum") {
		goSum, err := gitOutput(ctx, "--git-dir="+gitDir, "show", commit+":go.sum")
		if err != nil {
			return "", fmt.Errorf("read the candidate's go.sum: %w", err)
		}
		if err := os.WriteFile(filepath.Join(module, "go.sum"), []byte(goSum), 0o600); err != nil {
			return "", err
		}
	}
	cache := filepath.Join(directory, "gomodcache")
	download := exec.CommandContext(ctx, "go", "mod", "download")
	download.Dir = module
	download.Env = append(slices.Clone(environment), "GOMODCACHE="+cache, "GOFLAGS=-modcacherw", "GOTOOLCHAIN=local")
	if output, err := download.CombinedOutput(); err != nil {
		return "", fmt.Errorf("download the candidate's Go modules: %v: %s", err, truncateText(string(output), verificationOutputTail))
	}
	if _, err := os.Stat(cache); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return cache, nil
}

func goDirective(goMod string) string {
	for _, line := range strings.Split(goMod, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "go" {
			return fields[1]
		}
	}
	return ""
}

// npmCache is the project's offline npm cache the worker prepared for the agent, if any.
func npmCache(agentEnvironment []string) string {
	for _, entry := range agentEnvironment {
		if cache, found := strings.CutPrefix(entry, "npm_config_cache="); found {
			return cache
		}
	}
	return ""
}
