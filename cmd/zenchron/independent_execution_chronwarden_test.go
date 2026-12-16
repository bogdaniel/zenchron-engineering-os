//go:build chronwarden_integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/chronwarden"
	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// This test sends a receipt the host admitted through the real worker channel to the built Chronwarden binary's
// "review receipt", with every expected fact taken from the host's own frozen expectation. It is shadow verification of
// the portable contract against a candidate binary (#1023): the host does not call Chronwarden anywhere in production,
// and a Chronwarden answer never admits, clears or approves anything.

func receiptBinary(t *testing.T) *chronwarden.Binary {
	t.Helper()
	path, tree := os.Getenv("CHRONWARDEN_BIN"), os.Getenv("CHRONWARDEN_PRODUCT_TREE")
	if path == "" || tree == "" {
		t.Skip("CHRONWARDEN_BIN and CHRONWARDEN_PRODUCT_TREE are not set")
	}
	target := map[string]string{"darwin/arm64": "aarch64-apple-darwin", "linux/amd64": "x86_64-unknown-linux-gnu"}[runtime.GOOS+"/"+runtime.GOARCH]
	if target == "" {
		t.Skipf("no Chronwarden release target for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The digest is computed from the supplied file: this proves compatibility, not provenance.
	binary, err := chronwarden.Open(ctx, path, chronwarden.Identity{Target: target, ProductTree: tree, SHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

// chronwardenClass is the host's executor class in Chronwarden's closed vocabulary: a worker an administrator enrolled as
// an independent executor is a protected runner; nothing the candidate, its producer or the worker advertises is.
func chronwardenClass(hostClass string) string {
	if hostClass == executorClassProtectedWorker {
		return "protected-runner"
	}
	return "candidate-controlled"
}

func chronwardenReceiptRequest(receipt admittedExecutionReceipt, oracleDigest string) chronwarden.ReceiptRequest {
	subject := receipt.Subject
	return chronwarden.ReceiptRequest{
		Subject: chronwarden.Subject{Request: "receipt-" + receipt.ReceiptID, Repository: subject.Repository, Target: subject.Target,
			Mode: "delivery", Run: receipt.RunID, RunHead: subject.Head, Head: subject.Head, Base: subject.Base, MergeBase: subject.MergeBase,
			Tree: subject.Tree, ObservedRepository: subject.Repository, ObservedTarget: subject.Target, ObservedHead: subject.Head,
			ObservedBase: subject.Base, ObservedMergeBase: subject.MergeBase, ObservedTree: subject.Tree},
		Finding: receipt.FindingLineage, Check: receipt.CheckID, FrozenOracleSHA256: oracleDigest,
		Receipt: chronwarden.ExecutionReceipt{ID: receipt.ReceiptID, Repository: subject.Repository, Target: subject.Target, Head: subject.Head,
			Base: subject.Base, MergeBase: subject.MergeBase, Tree: subject.Tree, Finding: receipt.FindingLineage, Check: receipt.CheckID,
			OracleSHA256: receipt.OracleDigest, OutputSHA256: receipt.OutputDigest, Executor: receipt.ExecutorID,
			ExecutorClass: chronwardenClass(receipt.ExecutorClass), Outcome: receipt.Outcome, Discovered: uint32(receipt.Discovered),
			Executed: uint32(receipt.Executed), Skipped: uint32(receipt.Skipped)},
	}
}

// admittedThroughTheWorkerChannel runs the production path with the given second-test status and returns the receipt the
// host stored, reloaded from disk, with the oracle digest the host froze.
func admittedThroughTheWorkerChannel(t *testing.T, second string) (admittedExecutionReceipt, string) {
	t.Helper()
	harness := newProductionHarness(t)
	oracle := harness.finalizedOracle()
	var dispatched map[string]string
	if response := harness.dispatch(oracle.ID); response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &dispatched) != nil {
		t.Fatalf("dispatch = %d %s", response.Code, response.Body.String())
	}
	harness.enroll(sharedWorkerID, true)
	harness.heartbeatWith(sharedWorkerID, sharedToken, workerapi.FeatureIndependentExecution)
	if got := harness.claim(sharedWorkerID, sharedToken); got.Code != http.StatusOK {
		t.Fatalf("claim = %d %s", got.Code, got.Body.String())
	}
	if got := harness.upload(sharedWorkerID, sharedToken, dispatched["receipt_id"], guardManifest(second)); got.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", got.Code, got.Body.String())
	}
	reopened, err := openAgentRunStore(harness.runsPath, harness.registry, newAgentProfileStore())
	if err != nil {
		t.Fatal(err)
	}
	receipt, kept := reopened.independentExecutionReceipts[dispatched["receipt_id"]]
	if !kept {
		t.Fatal("the receipt was not kept")
	}
	return receipt, oracle.Digest
}

func TestChronwardenValidatesAReceiptTheHostAdmittedThroughTheWorkerChannel(t *testing.T) {
	binary := receiptBinary(t)
	for second, want := range map[string]string{"pass": "disproven", "fail": "confirmed"} {
		t.Run(second, func(t *testing.T) {
			receipt, digest := admittedThroughTheWorkerChannel(t, second)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			got, err := chronwarden.ValidateReceipt(ctx, binary, chronwardenReceiptRequest(receipt, digest))
			if err != nil || got.Status != "accepted" || got.Result != want {
				t.Fatalf("ValidateReceipt() = %+v, %v; want accepted %s", got, err, want)
			}

			// Every fact the host froze is one Chronwarden checks: a receipt that disagrees with any of them is refused,
			// not reclassified.
			for name, refusal := range map[string]struct {
				mutate func(*chronwarden.ReceiptRequest)
				code   string
			}{
				"another oracle":                      {func(r *chronwarden.ReceiptRequest) { r.FrozenOracleSHA256 = receipt.OutputDigest }, "receipt-binding-mismatch"},
				"another head":                        {func(r *chronwarden.ReceiptRequest) { r.Receipt.Head = receipt.Subject.Base }, "receipt-subject-mismatch"},
				"another finding":                     {func(r *chronwarden.ReceiptRequest) { r.Finding = "finding-8" }, "receipt-binding-mismatch"},
				"another check":                       {func(r *chronwarden.ReceiptRequest) { r.Check = "protected-other" }, "receipt-binding-mismatch"},
				"a candidate class":                   {func(r *chronwarden.ReceiptRequest) { r.Receipt.ExecutorClass = "candidate-controlled" }, "ineligible-executor"},
				"the host's own class name, unmapped": {func(r *chronwarden.ReceiptRequest) { r.Receipt.ExecutorClass = receipt.ExecutorClass }, "invalid-receipt"},
			} {
				request := chronwardenReceiptRequest(receipt, digest)
				refusal.mutate(&request)
				got, err := chronwarden.ValidateReceipt(ctx, binary, request)
				if err != nil || got.Status == "accepted" || got.Code != refusal.code {
					t.Errorf("%s: %+v, %v; want a refusal with code %s", name, got, err, refusal.code)
				}
			}
		})
	}
}
