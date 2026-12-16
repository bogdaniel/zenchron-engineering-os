package chronwarden

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The review-receipt wire contract (chronwarden `review receipt`, #36). Chronwarden validates the portable receipt
// semantics: the receipt names this exact subject, finding lineage, protected check and frozen oracle digest, and its
// counts are consistent. It cannot authenticate anything. The host owns that: it derives every field from its own frozen
// execution expectation and its own captured output, admits a receipt id once, and only then asks. A receipt a caller
// could have written, or whose digest the caller supplied, is not evidence however valid it looks.

// ExecutionReceipt is the host's record of one protected execution. Every field comes from the host's runtime-owned
// state: the executor identity and class from enrollment, the counts from its own manifest, OutputSHA256 from bounded
// output the host captured itself.
type ExecutionReceipt struct {
	ID, Repository, Target, Head, Base, MergeBase, Tree string
	Finding, Check                                      string
	OracleSHA256, OutputSHA256                          string
	Executor, ExecutorClass, Outcome                    string
	Discovered, Executed, Skipped, Ignored              uint32
}

// ReceiptRequest asks whether Receipt is a valid execution receipt for this subject, finding lineage, protected check
// and frozen oracle digest.
type ReceiptRequest struct {
	Subject
	Finding, Check, FrozenOracleSHA256 string
	Receipt                            ExecutionReceipt
}

// ReceiptResult is a validated response. Result is "confirmed", "disproven" or "not-tested" when Status is "accepted".
// It is evidence only: it never clears an obligation and is never an approval.
type ReceiptResult struct {
	Status, Code, Result string
}

const maxReceiptCount = 1_000_000

var receiptResults = []string{"confirmed", "disproven", "not-tested"}

// Encode renders the request: the subject, the lineage the host expects, and the one receipt line.
func (request ReceiptRequest) Encode() ([]byte, error) {
	fields, err := request.Subject.fields()
	if err != nil {
		return nil, err
	}
	receipt := request.Receipt
	for _, count := range []uint32{receipt.Discovered, receipt.Executed, receipt.Skipped, receipt.Ignored} {
		if count > maxReceiptCount {
			return nil, fmt.Errorf("chronwarden: a receipt count is above %d", maxReceiptCount)
		}
	}
	tokens := []string{receipt.ID, receipt.Repository, receipt.Target, receipt.Head, receipt.Base, receipt.MergeBase,
		receipt.Tree, receipt.Finding, receipt.Check, receipt.OracleSHA256, receipt.OutputSHA256, receipt.Executor,
		receipt.ExecutorClass, receipt.Outcome, strconv.FormatUint(uint64(receipt.Discovered), 10),
		strconv.FormatUint(uint64(receipt.Executed), 10), strconv.FormatUint(uint64(receipt.Skipped), 10),
		strconv.FormatUint(uint64(receipt.Ignored), 10)}
	if slices.ContainsFunc(tokens, func(token string) bool { return !validToken(token) }) {
		return nil, errors.New("chronwarden: the execution receipt has an invalid token")
	}
	fields = append(fields, [2]string{"finding", request.Finding}, [2]string{"check", request.Check},
		[2]string{"frozen-oracle-sha256", request.FrozenOracleSHA256})
	return encode(fields, []string{"execution-receipt " + strings.Join(tokens, " ")})
}

// ParseReceiptResult validates a review-receipt response to the request with the given id.
func ParseReceiptResult(data []byte, request string) (ReceiptResult, error) {
	status, body, err := frame(data, request)
	if err != nil {
		return ReceiptResult{}, err
	}
	if status != "accepted" {
		code, err := failureCode(body)
		return ReceiptResult{Status: status, Code: code}, err
	}
	result, ok := "", len(body) == 1
	if ok {
		result, ok = strings.CutPrefix(body[0], "receipt ")
	}
	if !ok || !slices.Contains(receiptResults, result) {
		return ReceiptResult{}, errors.New("chronwarden: malformed receipt result")
	}
	return ReceiptResult{Status: status, Result: result}, nil
}

// ValidateReceipt runs "binary review receipt" once, under the same bounds and fail-closed rules as the other commands.
// A nil error with Status "accepted" means Chronwarden found the receipt well formed and bound to this request; the host's
// own admission of the receipt (identity, artifact digest, replay) is separate and must already have happened.
func ValidateReceipt(ctx context.Context, binary *Binary, request ReceiptRequest) (ReceiptResult, error) {
	encoded, err := request.Encode()
	if err != nil {
		return ReceiptResult{}, err
	}
	stdout, exitCode, stderr, err := binary.run(ctx, []string{"review", "receipt"}, encoded)
	if err != nil {
		return ReceiptResult{}, err
	}
	result, err := ParseReceiptResult(stdout, request.Request)
	if err != nil {
		return ReceiptResult{}, fmt.Errorf("%w (exit %d, stderr %q)", err, exitCode, stderr)
	}
	if statusExit[result.Status] != exitCode {
		return ReceiptResult{}, fmt.Errorf("chronwarden: exit %d contradicts status %s", exitCode, result.Status)
	}
	if result.Status == "accepted" {
		if err := request.Receipt.admits(result.Result); err != nil {
			return ReceiptResult{}, err
		}
	}
	return result, nil
}

// admits refuses a result no receipt of this outcome and these counts can yield, so a substituted binary cannot turn a
// failed or partial run into a disproof. It checks the contract's invariants; the classification itself is Chronwarden's.
func (receipt ExecutionReceipt) admits(result string) error {
	complete := receipt.Discovered > 0 && receipt.Executed == receipt.Discovered && receipt.Skipped == 0 && receipt.Ignored == 0
	switch {
	case result == "disproven" && (receipt.Outcome != "passed" || !complete):
		return fmt.Errorf("chronwarden: a %s receipt with %d of %d tests executed cannot disprove", receipt.Outcome, receipt.Executed, receipt.Discovered)
	case result == "confirmed" && (receipt.Outcome != "failed" || receipt.Executed == 0):
		return fmt.Errorf("chronwarden: a %s receipt with %d tests executed cannot confirm", receipt.Outcome, receipt.Executed)
	case result == "not-tested" && receipt.Outcome == "failed" && receipt.Executed > 0:
		return errors.New("chronwarden: an executed protected failure is not not-tested")
	}
	return nil
}
