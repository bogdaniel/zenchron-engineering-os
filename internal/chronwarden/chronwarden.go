// Package chronwarden is the Go host's client for the Chronwarden review core
// (products/chronwarden). It speaks the chronwarden/1 subprocess protocol
// (products/chronwarden/docs/protocol.md) and fails closed on anything it does
// not fully understand.
package chronwarden

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	protocol = "chronwarden/1"
	// maxResponseBytes bounds stdout; a valid response is under 300 bytes.
	maxResponseBytes = 4 << 10
	// maxStderrBytes bounds diagnostics kept for errors.
	maxStderrBytes = 4 << 10
	// defaultTimeout applies when the caller's context has no deadline.
	defaultTimeout = 10 * time.Second
	// exitGrace bounds the wait for output pipes after the process group is killed.
	exitGrace = time.Second
)

// Subject is a subject-check request. Mode is "delivery", "standalone" or "retrospective".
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
	if subject.Request == "-" {
		return nil, errors.New("chronwarden: request id \"-\" is reserved for unvalidated responses")
	}
	fields := [][2]string{
		{"request", subject.Request}, {"repository", subject.Repository}, {"target", subject.Target}, {"mode", subject.Mode},
	}
	switch subject.Mode {
	case "delivery":
		fields = append(fields, [2]string{"run", subject.Run}, [2]string{"run-head", subject.RunHead})
	case "standalone":
		fields = append(fields, [2]string{"pull-request", strconv.FormatUint(subject.PullRequest, 10)})
	case "retrospective":
	default:
		return nil, fmt.Errorf("chronwarden: unknown subject mode %q", subject.Mode)
	}
	fields = append(fields,
		[2]string{"head", subject.Head}, [2]string{"base", subject.Base},
		[2]string{"merge-base", subject.MergeBase}, [2]string{"tree", subject.Tree},
		[2]string{"observed-repository", subject.ObservedRepository},
		[2]string{"observed-target", subject.ObservedTarget},
		[2]string{"observed-head", subject.ObservedHead}, [2]string{"observed-base", subject.ObservedBase})
	var out bytes.Buffer
	out.WriteString(protocol + "\n")
	for _, field := range fields {
		if !validToken(field[1]) {
			return nil, fmt.Errorf("chronwarden: field %s must be 1-200 visible ASCII characters", field[0])
		}
		out.WriteString(field[0] + " " + field[1] + "\n")
	}
	out.WriteString("end\n")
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
	lines := strings.Split(string(data), "\n")
	if len(lines) < 5 || lines[len(lines)-1] != "" || lines[len(lines)-2] != "end" || lines[0] != protocol {
		return Result{}, errors.New("chronwarden: malformed response framing")
	}
	echoed, ok := strings.CutPrefix(lines[1], "request ")
	if !ok || (echoed != request && echoed != "-") {
		return Result{}, fmt.Errorf("chronwarden: response is for request %q, want %q", echoed, request)
	}
	status, ok := strings.CutPrefix(lines[2], "status ")
	if !ok {
		return Result{}, errors.New("chronwarden: malformed response status")
	}
	body := lines[3 : len(lines)-2]
	var result Result
	switch {
	case status == "accepted" && echoed == request && len(body) == 1 && (body[0] == "approvable yes" || body[0] == "approvable no"):
		result = Result{Status: status, Approvable: body[0] == "approvable yes"}
	case status == "rejected" && echoed == request || status == "error":
		code, ok := "", len(body) == 1
		if ok {
			code, ok = strings.CutPrefix(body[0], "code ")
		}
		if !ok || !validToken(code) {
			return Result{}, errors.New("chronwarden: malformed response code")
		}
		result = Result{Status: status, Code: code}
	default:
		return Result{}, errors.New("chronwarden: malformed response status")
	}
	return result, nil
}

var statusExit = map[string]int{"accepted": 0, "rejected": 1, "error": 2}

// CheckSubject runs "binary subject check" once. On timeout or cancellation it
// kills the child's process group (not descendants that leave it with setsid;
// the Rust core starts none). It bounds stdout and stderr and requires the exit
// code to agree with the response status. A nil error does not mean the subject
// is valid: callers must require Status "accepted".
func CheckSubject(ctx context.Context, binary string, subject Subject) (Result, error) {
	request, err := subject.Encode()
	if err != nil {
		return Result{}, err
	}
	if _, has := ctx.Deadline(); !has {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}
	command := exec.CommandContext(ctx, binary, "subject", "check")
	command.Stdin = bytes.NewReader(request)
	stdout := &limitedBuffer{limit: maxResponseBytes}
	stderr := &limitedBuffer{limit: maxStderrBytes}
	command.Stdout, command.Stderr = stdout, stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = exitGrace
	runErr := command.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Result{}, fmt.Errorf("chronwarden: subject check stopped: %w", ctxErr)
	}
	exitCode := 0
	var exitErr *exec.ExitError
	switch {
	case errors.As(runErr, &exitErr):
		exitCode = exitErr.ExitCode()
	case runErr != nil:
		return Result{}, fmt.Errorf("chronwarden: running %s: %w", binary, runErr)
	}
	result, err := ParseResponse(stdout.Bytes(), subject.Request)
	if err != nil {
		return Result{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr.String())
	}
	if statusExit[result.Status] != exitCode {
		return Result{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	return result, nil
}

// limitedBuffer keeps at most limit bytes and discards the rest, so the child
// never blocks on a full pipe. A truncated response fails ParseResponse. It
// deliberately does not embed bytes.Buffer: that would expose ReadFrom, which
// io.Copy prefers over Write, bypassing the limit.
type limitedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (limited *limitedBuffer) Write(data []byte) (int, error) {
	room := max(limited.limit-limited.buffer.Len(), 0)
	limited.buffer.Write(data[:min(len(data), room)])
	return len(data), nil
}

func (limited *limitedBuffer) Bytes() []byte  { return limited.buffer.Bytes() }
func (limited *limitedBuffer) String() string { return limited.buffer.String() }
