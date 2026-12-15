//go:build linux

// Command zenchron-verify-guest is PID 1 of the verification VM (docs/architecture/verification-vm.md). The worker
// boots it with a per-run clone of the base image as /dev/vda and a read-only input tar as /dev/vdb. It runs the
// manifest's commands as an unprivileged user in the candidate, and writes one JSON line per command and a final
// line to /dev/hvc1, the run's result channel. The candidate never sees the input disk, the result channel or the
// manifest's nonce. In prepare mode it builds the base image instead (scripts/build-verification-image.sh).
package main

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	newRoot       = "/newroot"
	resultChannel = "/dev/hvc1"
	verifyUID     = 1000
	outputTail    = 1500
	workDirectory = "/work"
)

// manifest is written by the worker; the guest trusts it only as far as the worker does.
type manifest struct {
	Nonce    string     `json:"nonce"`
	Run      string     `json:"run"`
	Commit   string     `json:"commit"`
	Commands [][]string `json:"commands"`
	Time     int64      `json:"time"`
	// Environment is the repository's environment the worker passed (#869); the guest's own variables override it.
	Environment []string `json:"environment"`
}

// result is one line on the result channel.
type result struct {
	Nonce   string `json:"nonce,omitempty"`
	Run     string `json:"run,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Command int    `json:"command"`
	Exit    int    `json:"exit"`
	Output  string `json:"output,omitempty"`
	// OutputIncomplete says a background process still held the output open when the command exited, so output
	// written after the drain limit was not collected (#964). The exit is the command's own.
	OutputIncomplete bool   `json:"output_incomplete,omitempty"`
	Done             bool   `json:"done,omitempty"`
	Error            string `json:"error,omitempty"`
	// Rejected is an input the guest could not unpack, such as one that fills the run disk: the candidate's doing.
	Rejected string `json:"rejected,omitempty"`
}

func main() {
	if err := mountBase(); err != nil {
		fmt.Fprintln(os.Stderr, "guest:", err)
		powerOff()
	}
	results, err := os.OpenFile(resultChannel, os.O_WRONLY, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "guest: open result channel:", err)
		powerOff()
	}
	encoder := json.NewEncoder(results)
	cmdline, _ := os.ReadFile("/proc/cmdline")
	if strings.Contains(string(cmdline), "zenchron.mode=prepare") {
		err = prepare(encoder)
	} else {
		err = verify(encoder)
	}
	if err != nil {
		_ = encoder.Encode(result{Error: err.Error()})
	}
	_ = results.Sync()
	powerOff()
}

func powerOff() {
	syscall.Sync()
	_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
	select {}
}

func mountBase() error {
	for _, mount := range []struct{ source, target, kind string }{
		{"devtmpfs", "/dev", "devtmpfs"}, {"proc", "/proc", "proc"}, {"sysfs", "/sys", "sysfs"},
	} {
		if err := os.MkdirAll(mount.target, 0o755); err != nil {
			return err
		}
		if err := syscall.Mount(mount.source, mount.target, mount.kind, 0, ""); err != nil {
			return fmt.Errorf("mount %s: %w", mount.target, err)
		}
	}
	console, err := os.OpenFile("/dev/hvc0", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	os.Stdout, os.Stderr = console, console
	return nil
}

func verify(encoder *json.Encoder) error {
	if err := os.MkdirAll(newRoot, 0o755); err != nil {
		return err
	}
	if err := syscall.Mount("/dev/vda", newRoot, "ext4", 0, ""); err != nil {
		return fmt.Errorf("mount the run disk: %w", err)
	}
	input, err := os.Open("/dev/vdb")
	if err != nil {
		return fmt.Errorf("open the input disk: %w", err)
	}
	defer input.Close()
	plan, err := extractInput(input, newRoot+workDirectory)
	if err != nil && plan.Nonce != "" {
		// The manifest comes first, so everything after it is the candidate's files and dependencies.
		return encoder.Encode(result{Nonce: plan.Nonce, Run: plan.Run, Commit: plan.Commit, Rejected: err.Error()})
	}
	if err != nil {
		return fmt.Errorf("extract the input: %w", err)
	}
	if err := setClock(strconv.FormatInt(plan.Time, 10)); err != nil {
		return err
	}
	if err := prepareRunRoot(); err != nil {
		return err
	}
	if err := bringUpLoopback(); err != nil {
		return fmt.Errorf("bring up loopback: %w", err)
	}
	for index, arguments := range plan.Commands {
		exit, output, incomplete := runCommand(arguments, plan.Environment)
		line := result{Nonce: plan.Nonce, Run: plan.Run, Commit: plan.Commit, Command: index, Exit: exit, Output: output,
			OutputIncomplete: incomplete}
		if err := encoder.Encode(line); err != nil {
			return err
		}
		if exit != 0 {
			break
		}
	}
	return encoder.Encode(result{Nonce: plan.Nonce, Run: plan.Run, Commit: plan.Commit, Done: true})
}

// prepareRunRoot gives the candidate a minimal /dev: no block devices and no result channel.
func prepareRunRoot() error {
	for _, mount := range []struct{ source, target, kind, data string }{
		{"proc", "/proc", "proc", ""}, {"tmpfs", "/dev", "tmpfs", "mode=0755,size=1m"},
	} {
		if err := syscall.Mount(mount.source, newRoot+mount.target, mount.kind, 0, mount.data); err != nil {
			return fmt.Errorf("mount %s in the run root: %w", mount.target, err)
		}
	}
	devices := []struct {
		name         string
		major, minor uint32
	}{{"null", 1, 3}, {"zero", 1, 5}, {"full", 1, 7}, {"random", 1, 8}, {"urandom", 1, 9}, {"tty", 5, 0}}
	for _, device := range devices {
		number := int(device.major<<8 | device.minor)
		if err := syscall.Mknod(newRoot+"/dev/"+device.name, syscall.S_IFCHR|0o666, number); err != nil {
			return fmt.Errorf("create /dev/%s: %w", device.name, err)
		}
		// Mknod applies the umask.
		if err := os.Chmod(newRoot+"/dev/"+device.name, 0o666); err != nil {
			return err
		}
	}
	for _, directory := range []string{"/dev/shm", "/dev/pts"} {
		if err := os.Mkdir(newRoot+directory, 0o755); err != nil {
			return err
		}
	}
	if err := syscall.Mount("tmpfs", newRoot+"/dev/shm", "tmpfs", 0, "mode=1777,size=64m"); err != nil {
		return err
	}
	if err := syscall.Mount("devpts", newRoot+"/dev/pts", "devpts", 0, "newinstance,ptmxmode=0666"); err != nil {
		return err
	}
	if err := os.Symlink("pts/ptmx", newRoot+"/dev/ptmx"); err != nil {
		return err
	}
	if err := os.Chmod(newRoot+"/tmp", 0o1777); err != nil {
		return err
	}
	return os.MkdirAll(newRoot+"/home/verify", 0o755)
}

// bringUpLoopback sets IFF_UP on lo; the kernel then assigns 127.0.0.1 and ::1. There is no other interface.
func bringUpLoopback() error {
	socket, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(socket)
	var request [40]byte
	copy(request[:], "lo")
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(socket), syscall.SIOCGIFFLAGS,
		uintptr(unsafe.Pointer(&request[0]))); errno != 0 {
		return errno
	}
	flags := (*uint16)(unsafe.Pointer(&request[16]))
	*flags |= syscall.IFF_UP | syscall.IFF_RUNNING
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(socket), syscall.SIOCSIFFLAGS,
		uintptr(unsafe.Pointer(&request[0]))); errno != 0 {
		return errno
	}
	return nil
}

const guestPath = "/usr/local/go/bin:/usr/local/node/bin:/usr/local/bin:/usr/bin:/bin"

// lookPath finds a command the way the shell in the run root would; this process lives outside it.
func lookPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	for _, directory := range strings.Split(guestPath, ":") {
		candidate := directory + "/" + name
		if info, err := os.Stat(newRoot + candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s: command not found", name)
}

var environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func runCommand(arguments, environment []string) (int, string, bool) {
	output := &tail{}
	path, err := lookPath(arguments[0])
	if err != nil {
		return 127, err.Error(), false
	}
	command := &exec.Cmd{Path: path, Args: arguments, Dir: workDirectory + "/candidate"}
	// Workspace mode refuses -mod=mod (#870): a candidate with a go.work at its root builds read-only from the cache;
	// any other go.work, such as a nested one, is ignored, as on the host's module download.
	goFlags, goWork := "GOFLAGS=-mod=mod", "GOWORK=off"
	if info, err := os.Stat(newRoot + workDirectory + "/candidate/go.work"); err == nil && info.Mode().IsRegular() {
		goFlags, goWork = "GOFLAGS=", "GOWORK="+workDirectory+"/candidate/go.work"
	}
	// The guest's variables come last: exec keeps the last value of a repeated name, so none can be overridden.
	command.Env = append(slices.Clone(environment),
		"PATH="+guestPath,
		"HOME=/home/verify", "USER=verify", "TMPDIR=/tmp", "LANG=C.UTF-8", "CI=true",
		"GOTOOLCHAIN=local", "GOPROXY=off", goFlags, goWork, "GOMODCACHE="+workDirectory+"/gomodcache",
		"GOCACHE=/home/verify/.cache/go-build",
		// Git trusts only the candidate's root-owned, read-only repository, from command-line-level configuration.
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0="+workDirectory+"/candidate",
		"npm_config_cache="+workDirectory+"/npm-cache", "npm_config_offline=true", "npm_config_update_notifier=false",
	)
	command.SysProcAttr = &syscall.SysProcAttr{
		Chroot: newRoot, Setpgid: true,
		Credential: &syscall.Credential{Uid: verifyUID, Gid: verifyUID, Groups: []uint32{}},
	}
	// The command's path and working directory are resolved inside the chroot.
	return runAndReap(command, output)
}

// outputDrain bounds how long a command's output is read after it exits: a background helper it started may hold
// the output open, and only the group kill below stops it (#964).
const outputDrain = time.Second

// runAndReap runs a command started in its own process group, then kills whatever remains of that group. It returns
// the exit, the output's tail, and whether the output was cut off because a background process still held it open
// after the command exited: the command's exit stands, but its output is not complete (#964).
func runAndReap(command *exec.Cmd, output *tail) (int, string, bool) {
	command.Stdout, command.Stderr, command.WaitDelay = output, output, outputDrain
	if err := command.Start(); err != nil {
		return 127, err.Error(), false
	}
	err := command.Wait()
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, output.String(), false
	case errors.Is(err, exec.ErrWaitDelay):
		// ponytail: Wait reports ErrWaitDelay only after a successful exit, so a failing command whose output was also
		// held is not marked incomplete; it already fails verification. Own the pipes and time the drain if a failing
		// command's output must be qualified too.
		return 0, output.String(), true
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return exit.ExitCode(), output.String(), false
	default:
		return 1, output.String() + err.Error(), false
	}
}

// tail keeps the last outputTail bytes written to it.
type tail struct{ data []byte }

func (buffer *tail) Write(data []byte) (int, error) {
	buffer.data = append(buffer.data, data...)
	if len(buffer.data) > outputTail {
		buffer.data = buffer.data[len(buffer.data)-outputTail:]
	}
	return len(data), nil
}

func (buffer *tail) String() string { return strings.ToValidUTF8(string(buffer.data), "?") }

// extractInput unpacks the input tar into directory through an os.Root, so no entry can write outside it, and
// returns the manifest, which stays in memory: the candidate never reads its nonce. The candidate's files belong to
// the verification user; the dependency caches stay root's and read-only to it.
func extractInput(input io.Reader, directory string) (manifest, error) {
	var plan manifest
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return plan, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return plan, err
	}
	defer root.Close()
	// git archive has no entry for its own root.
	if err := root.Mkdir("candidate", 0o755); err != nil {
		return plan, err
	}
	if err := root.Lchown("candidate", verifyUID, verifyUID); err != nil {
		return plan, err
	}
	reader := tar.NewReader(input)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return plan, err
		}
		name := strings.TrimSuffix(header.Name, "/")
		if name == "manifest.json" {
			if err := json.NewDecoder(io.LimitReader(reader, 1<<20)).Decode(&plan); err != nil {
				return plan, fmt.Errorf("decode manifest: %w", err)
			}
			continue
		}
		if err := extractEntry(root, name, header, reader); err != nil {
			return plan, fmt.Errorf("%s: %w", name, err)
		}
	}
	if plan.Nonce == "" || len(plan.Commands) == 0 {
		return manifest{}, errors.New("the input has no manifest")
	}
	for _, entry := range plan.Environment {
		name, _, found := strings.Cut(entry, "=")
		if !found || !environmentName.MatchString(name) || strings.ContainsRune(entry, 0) {
			return manifest{}, fmt.Errorf("the manifest's environment entry %q is invalid", name)
		}
	}
	return plan, nil
}

func extractEntry(root *os.Root, name string, header *tar.Header, content io.Reader) error {
	mode := os.FileMode(header.Mode) & 0o755
	switch header.Typeflag {
	case tar.TypeDir:
		if err := root.MkdirAll(name, 0o755); err != nil {
			return err
		}
	case tar.TypeReg:
		file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(file, content)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	case tar.TypeSymlink:
		if err := root.Symlink(header.Linkname, name); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported entry type %q", header.Typeflag)
	}
	// The candidate's files belong to the unprivileged user; its Git directory stays root's, read-only to it (#868).
	if strings.HasPrefix(name, "candidate") && name != "candidate/.git" && !strings.HasPrefix(name, "candidate/.git/") {
		return root.Lchown(name, verifyUID, verifyUID)
	}
	return nil
}
