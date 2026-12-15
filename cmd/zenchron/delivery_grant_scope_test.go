package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// #1014: a delivery grant authorizes only the actions it names. Publication never implies merge or plan approval, and a
// grant stops authorizing anything once it has expired, whatever it names.
func TestDeliveryGrantAuthorizesOnlyItsNamedActions(t *testing.T) {
	harness, run, productID := publishedCandidate(t, false)
	products := harness.store.graphs.objectives.products
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if code := harness.call(http.MethodPut, "/api/v1/products/"+productID+"/delivery-delegation", `{"delegate":"`+delegate+
		`","repository_ids":["`+testProjectID+`"],"publish":true,"expires_at":"`+expires+`"}`).Code; code != http.StatusOK {
		t.Fatalf("publish-only grant = HTTP %d", code)
	}
	if _, granted := products.deliveryGrant(requestAccess{}, delegate, testProjectID, false); !granted {
		t.Fatal("a publish-only grant does not authorize publication")
	}
	merge := func() string {
		_, _, problem := harness.store.delegatedMergeCheck(requestAccess{}, delegate, run.Repository, run.PullRequestNumber, commit(4))
		return problem
	}
	if problem := merge(); !strings.Contains(problem, "no active delivery delegation with merge") {
		t.Fatalf("a publish-only grant authorized a merge: %q", problem)
	}
	if _, granted := products.planApprovalGrant(requestAccess{}, delegate, productID); granted {
		t.Fatal("a publish-only grant authorized plan approval")
	}
	// The API refuses a grant that is already expired, so the stored grant is aged in place: the check at use, not at
	// issue, is what this proves.
	products.mu.Lock()
	item := products.items[productID]
	expired := *item.DeliveryDelegation
	expired.Merge, expired.ApprovePlans, expired.ExpiresAt = true, true, time.Now().Add(-time.Second)
	item.DeliveryDelegation = &expired
	products.items[productID] = item
	products.mu.Unlock()
	if _, granted := products.deliveryGrant(requestAccess{}, delegate, testProjectID, false); granted {
		t.Fatal("an expired grant authorized publication")
	}
	if problem := merge(); !strings.Contains(problem, "no active delivery delegation with merge") {
		t.Fatalf("an expired grant authorized a merge: %q", problem)
	}
	if _, granted := products.planApprovalGrant(requestAccess{}, delegate, productID); granted {
		t.Fatal("an expired grant authorized plan approval")
	}
}
