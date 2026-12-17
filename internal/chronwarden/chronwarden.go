// Package chronwarden is the Go host's client for the Chronwarden review core
// (github.com/bogdaniel/chronwarden, a separate repository). It speaks the
// chronwarden/1 subprocess protocol (docs/protocol.md there) and fails closed
// on anything it does not fully understand. testdata/fixtures is a copy of
// that repository's canonical fixtures at the revision named in
// testdata/SOURCE.
package chronwarden

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrRequestTooLarge is returned, before anything runs, for a request the core would refuse as too large.
var ErrRequestTooLarge = fmt.Errorf("chronwarden: request exceeds %d bytes", maxRequestBytes)

const (
	protocol = "chronwarden/1"
	// maxRequestBytes is the core's request limit; a larger request is refused before anything spawns.
	maxRequestBytes = 64 << 10
	// maxResponseBytes bounds stdout; it matches the request limit, which bounds how many ids a decision lists.
	maxResponseBytes = 64 << 10
	// maxStderrBytes bounds diagnostics kept for errors.
	maxStderrBytes = 4 << 10
	// defaultTimeout applies when the caller's context has no deadline.
	defaultTimeout = 10 * time.Second
	// exitGrace bounds the wait for output pipes after the process group is killed.
	exitGrace = time.Second
)

// Subject is a subject-check request. Mode is "delivery", "standalone", "retrospective" or "local". The Observed fields
// are the host's own independent readings of the repository; Chronwarden compares them with the claimed subject and never
// takes the claimed values as proof of themselves.
type Subject struct {
	Request            string
	Repository         string
	Target             string
	Mode               string
	PullRequest        uint64
	Run                string
	RunHead            string
	Head               string
	Base               string
	MergeBase          string
	Tree               string
	ObservedRepository string
	ObservedTarget     string
	ObservedHead       string
	ObservedBase       string
	ObservedMergeBase  string
	ObservedTree       string
}

// Result is a validated response. Status is "accepted", "rejected" or "error"; Code is set unless accepted.
type Result struct {
	Status     string
	Approvable bool
	Code       string
}

// Encode renders the request exactly as the protocol specifies. It refuses
// values that are empty or contain whitespace, so a host bug cannot inject
// extra fields.
func (subject Subject) Encode() ([]byte, error) {
	fields, err := subject.fields()
	if err != nil {
		return nil, err
	}
	return encode(fields, nil)
}

func (subject Subject) fields() ([][2]string, error) {
	if subject.Request == "-" {
		return nil, errors.New("chronwarden: request id \"-\" is reserved for unvalidated responses")
	}
	fields := [][2]string{
		{"request", subject.Request}, {"repository", subject.Repository}, {"target", subject.Target}, {"mode", subject.Mode},
	}
	if err := subject.checkProvenance(); err != nil {
		return nil, err
	}
	switch subject.Mode {
	case "delivery":
		fields = append(fields, [2]string{"run", subject.Run}, [2]string{"run-head", subject.RunHead})
	case "standalone":
		fields = append(fields, [2]string{"pull-request", strconv.FormatUint(subject.PullRequest, 10)})
	case "retrospective", "local":
	default:
		return nil, fmt.Errorf("chronwarden: unknown subject mode %q", subject.Mode)
	}
	fields = append(fields,
		[2]string{"head", subject.Head}, [2]string{"base", subject.Base},
		[2]string{"merge-base", subject.MergeBase}, [2]string{"tree", subject.Tree},
		[2]string{"observed-repository", subject.ObservedRepository},
		[2]string{"observed-target", subject.ObservedTarget},
		[2]string{"observed-head", subject.ObservedHead}, [2]string{"observed-base", subject.ObservedBase},
		[2]string{"observed-merge-base", subject.ObservedMergeBase}, [2]string{"observed-tree", subject.ObservedTree})
	return fields, nil
}

// checkProvenance refuses fields the mode does not have instead of dropping
// them: a standalone subject that names a run is a host bug, and the core must
// not be asked a cleaner question than the host holds.
func (subject Subject) checkProvenance() error {
	hasRun, hasPull := subject.Run != "" || subject.RunHead != "", subject.PullRequest != 0
	if subject.Mode != "delivery" && hasRun || subject.Mode != "standalone" && hasPull {
		return fmt.Errorf("chronwarden: a %s subject carries provenance of another mode", subject.Mode)
	}
	return nil
}

// encode renders single-token fields, then pre-validated multi-token lines,
// and refuses the request as soon as it outgrows the core's limit.
func encode(fields [][2]string, lines []string) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString(protocol + "\n")
	for _, field := range fields {
		if !validToken(field[1]) {
			return nil, fmt.Errorf("chronwarden: field %s must be 1-200 visible ASCII characters", field[0])
		}
		out.WriteString(field[0] + " " + field[1] + "\n")
	}
	for _, line := range lines {
		if out.Len() > maxRequestBytes {
			return nil, ErrRequestTooLarge
		}
		out.WriteString(line + "\n")
	}
	out.WriteString("end\n")
	if out.Len() > maxRequestBytes {
		return nil, ErrRequestTooLarge
	}
	return out.Bytes(), nil
}

// maxTokenLength matches the core's identifier limit; longer values are refused before the call.
const maxTokenLength = 200

func validToken(value string) bool {
	if value == "" || len(value) > maxTokenLength {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool { return r < '!' || r > '~' })
}

// ParseResponse validates a response to the request with the given id. An
// error response that could not echo the id (request "-") is accepted as such.
func ParseResponse(data []byte, request string) (Result, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return Result{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return Result{Status: status, Code: code}, err
	}
	if len(body) != 1 || (body[0] != "approvable yes" && body[0] != "approvable no") {
		return Result{}, errors.New("chronwarden: malformed subject response")
	}
	return Result{Status: status, Approvable: body[0] == "approvable yes"}, nil
}

// frame checks the version, the echoed request id and the status line, and
// returns the status and the lines between it and "end". Only an error may
// carry the unvalidated id "-".
func frame(data []byte, request string) (string, []string, error) {
	lines := strings.Split(string(data), "\n")
	if len(lines) < 5 || lines[len(lines)-1] != "" || lines[len(lines)-2] != "end" || lines[0] != protocol {
		return "", nil, errors.New("chronwarden: malformed response framing")
	}
	echoed, ok := strings.CutPrefix(lines[1], "request ")
	if !ok || (echoed != request && echoed != "-") {
		return "", nil, fmt.Errorf("chronwarden: response is for request %q, want %q", echoed, request)
	}
	status, ok := strings.CutPrefix(lines[2], "status ")
	if _, known := statusExit[status]; !ok || !known {
		return "", nil, errors.New("chronwarden: malformed response status")
	}
	if echoed == "-" && status != "error" {
		return "", nil, errors.New("chronwarden: only an error may omit the request id")
	}
	return status, lines[3 : len(lines)-2], nil
}

func failureCode(body []string) (string, error) {
	code, ok := "", len(body) == 1
	if ok {
		code, ok = strings.CutPrefix(body[0], "code ")
	}
	if !ok || !validToken(code) {
		return "", errors.New("chronwarden: malformed response code")
	}
	return code, nil
}

// failureCodeIn is failureCode for a command whose documented refusal codes are a closed set; an undocumented code is refused.
func failureCodeIn(body []string, codes []string) (string, error) {
	code, err := failureCode(body)
	if err != nil {
		return "", err
	}
	if !slices.Contains(codes, code) {
		return "", fmt.Errorf("chronwarden: undocumented response code %q", code)
	}
	return code, nil
}

var statusExit = map[string]int{"accepted": 0, "rejected": 1, "error": 2}

// CheckSubject runs "binary subject check" once. On timeout or cancellation it
// kills the child's process group (not descendants that leave it with setsid;
// the Rust core starts none). It bounds stdout and stderr and requires the exit
// code to agree with the response status. A nil error does not mean the subject
// is valid: callers must require Status "accepted".
func CheckSubject(ctx context.Context, binary *Binary, subject Subject) (Result, error) {
	request, err := subject.Encode()
	if err != nil {
		return Result{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"subject", "check"}, request)
	if err != nil {
		return Result{}, err
	}
	result, err := ParseResponse(stdout, subject.Request)
	if err != nil {
		return Result{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return Result{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	// Only a merged (retrospective) revision is never approvable; an accepted current subject always is.
	if result.Status == "accepted" && result.Approvable != (subject.Mode != "retrospective") {
		return Result{}, fmt.Errorf("chronwarden: approvable %t contradicts a %s subject", result.Approvable, subject.Mode)
	}
	return result, nil
}

// run re-verifies the binary, then executes one command with its request on
// stdin, under the shared timeout, process-group and output bounds.
func (binary *Binary) run(ctx context.Context, args []string, request []byte) ([]byte, int, string, error) {
	if binary == nil {
		return nil, 0, "", errors.New("chronwarden: no binary; use Open")
	}
	if _, has := ctx.Deadline(); !has {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}
	if err := binary.verify(ctx); err != nil {
		return nil, 0, "", err
	}
	command := exec.CommandContext(ctx, binary.path, args...)
	command.Stdin = bytes.NewReader(request)
	// The core reads no environment; inheriting the host's would hand it tokens and DYLD_ variables.
	command.Env = []string{}
	stdout := &limitedBuffer{limit: maxResponseBytes}
	stderr := &limitedBuffer{limit: maxStderrBytes}
	command.Stdout, command.Stderr = stdout, stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = exitGrace
	runErr := command.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, 0, "", fmt.Errorf("chronwarden: %s stopped: %w", strings.Join(args, " "), ctxErr)
	}
	if stdout.overflowed {
		return nil, 0, "", fmt.Errorf("chronwarden: %s wrote more than %d bytes", strings.Join(args, " "), maxResponseBytes)
	}
	var exitErr *exec.ExitError
	switch {
	case errors.As(runErr, &exitErr):
		return stdout.Bytes(), exitErr.ExitCode(), stderr.String(), nil
	case runErr != nil:
		return nil, 0, "", fmt.Errorf("chronwarden: running %s: %w", binary.path, runErr)
	}
	return stdout.Bytes(), 0, stderr.String(), nil
}

// limitedBuffer keeps at most limit bytes and discards the rest, so the child
// never blocks on a full pipe, and records that it did: stdout past the bound
// is rejected even when the kept prefix parses. Truncated stderr is only a
// diagnostic and is kept as is. It deliberately does not embed bytes.Buffer:
// that would expose ReadFrom, which io.Copy prefers over Write, bypassing the
// limit.
type limitedBuffer struct {
	buffer     bytes.Buffer
	limit      int
	overflowed bool
}

func (limited *limitedBuffer) Write(data []byte) (int, error) {
	room := max(limited.limit-limited.buffer.Len(), 0)
	limited.overflowed = limited.overflowed || len(data) > room
	limited.buffer.Write(data[:min(len(data), room)])
	return len(data), nil
}

func (limited *limitedBuffer) Bytes() []byte  { return limited.buffer.Bytes() }
func (limited *limitedBuffer) String() string { return limited.buffer.String() }
