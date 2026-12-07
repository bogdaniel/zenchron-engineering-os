package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// deliveryDelegation is a person's explicit, bounded delegation of pull request publication (and, when allowed,
// merging) to a named delegate such as an agent operating Zenchron (#632). Without one, every publication is
// authorized by a signed-in person as before. A delegated authorization is recorded as the delegate acting under
// the delegating person's grant, never as that person. It never bypasses Zenchron's own gates: the candidate must
// still pass its independent reviews, and the publication run still verifies the exact candidate before pushing.
type deliveryDelegation struct {
	DelegatedBy string    `json:"delegated_by"`
	DelegatedAt time.Time `json:"delegated_at"`
	// Delegate names who acts under the grant, for example "Claude Code (agent)".
	Delegate string `json:"delegate"`
	// Source records where the person granted it, for example an instruction in a working session.
	Source        string   `json:"source"`
	RepositoryIDs []string `json:"repository_ids"`
	Publish       bool     `json:"publish"`
	Merge         bool     `json:"merge"`
	// ApprovePlans lets the delegate approve engineering plans of this product through the ordinary approval path.
	ApprovePlans bool      `json:"approve_plans,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	Paused       bool      `json:"paused,omitempty"`
}

// maxDeliveryDelegation bounds how long one grant may last.
const maxDeliveryDelegation = 30 * 24 * time.Hour

func (delegation deliveryDelegation) problem(now time.Time) error {
	switch {
	case strings.TrimSpace(delegation.Delegate) == "" || len(delegation.Delegate) > 100 || len(delegation.Source) > 500:
		return fmt.Errorf("a delivery delegation names a delegate of at most 100 bytes and a source of at most 500")
	case len(delegation.RepositoryIDs) == 0 || len(delegation.RepositoryIDs) > 50 || !delegation.Publish:
		return fmt.Errorf("a delivery delegation covers 1 to 50 repositories and at least publication")
	case !delegation.ExpiresAt.After(now) || delegation.ExpiresAt.Sub(now) > maxDeliveryDelegation:
		return fmt.Errorf("expires_at must be in the future and at most 30 days away")
	}
	return nil
}

// covers reports whether the grant lets its delegate perform the action on the repository now.
func (delegation *deliveryDelegation) covers(delegate, repositoryID string, merge bool, now time.Time) bool {
	return delegation != nil && !delegation.Paused && now.Before(delegation.ExpiresAt) && delegation.Delegate == delegate &&
		slices.Contains(delegation.RepositoryIDs, repositoryID) && delegation.Publish && (!merge || delegation.Merge)
}

// setDeliveryDelegation answers PUT and DELETE /api/v1/products/{id}/delivery-delegation. Only a local or signed-in
// person with access to every repository of the active product may grant or revoke it; the grant is recorded as theirs.
func (store *objectiveStore) setDeliveryDelegation(w http.ResponseWriter, r *http.Request) {
	if !localOrAuthorizedClient(r) {
		http.Error(w, "only a local or signed-in person may delegate delivery", http.StatusForbidden)
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	access := accessFor(r)
	linked, exists := store.products.get(id)
	if !exists || !linked.visible(access) || !linked.active() {
		http.Error(w, "delegation needs an active product", http.StatusConflict)
		return
	}
	if !store.mayAcceptLocked(access, objective{ProductID: id}) {
		http.Error(w, "delegation needs access to every repository of the product", http.StatusForbidden)
		return
	}
	var delegation *deliveryDelegation
	if r.Method != http.MethodDelete {
		delegation = &deliveryDelegation{}
		if !decodeJSONBody(w, r, delegation) {
			return
		}
		now := time.Now().UTC()
		if err := delegation.problem(now); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, repository := range delegation.RepositoryIDs {
			if !slices.Contains(linked.RepositoryIDs, repository) {
				http.Error(w, "every delegated repository must belong to the product", http.StatusConflict)
				return
			}
		}
		delegation.Delegate, delegation.DelegatedAt = strings.TrimSpace(delegation.Delegate), now
		// A signed-in person is recorded by login even without an access policy; only an anonymous local caller is the
		// local operator.
		delegation.DelegatedBy = cmp.Or(access.user, localOperator)
	}
	products := store.products
	products.mu.Lock()
	defer products.mu.Unlock()
	current, exists := products.items[id]
	if !exists {
		http.NotFound(w, r)
		return
	}
	previous := current
	current.DeliveryDelegation, current.UpdatedAt = delegation, time.Now().UTC()
	products.items[id] = current
	if err := products.persistLocked(); err != nil {
		products.items[id] = previous
		http.Error(w, "could not persist the delivery delegation", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"delivery_delegation": current.DeliveryDelegation})
}

// planApprovalGrant returns the product's active grant when it lets delegate approve plans. The caller must not hold
// the plan store lock: this takes the product store's.
func (products *productStore) planApprovalGrant(access requestAccess, delegate, productID string) (*deliveryDelegation, bool) {
	grant, granted := products.productGrant(access, delegate, productID)
	if !granted || !grant.ApprovePlans {
		return nil, false
	}
	return grant, true
}

// productGrant returns a copy of the product's active (unpaused, unexpired) grant to delegate, when the caller may see
// the active product. The caller must not hold the product store lock.
func (products *productStore) productGrant(access requestAccess, delegate, productID string) (*deliveryDelegation, bool) {
	products.mu.Lock()
	defer products.mu.Unlock()
	item, exists := products.items[productID]
	grant := item.DeliveryDelegation
	if !exists || !item.visible(access) || !item.active() || grant == nil || grant.Paused ||
		!time.Now().UTC().Before(grant.ExpiresAt) || grant.Delegate != delegate {
		return nil, false
	}
	copied := *grant
	return &copied, true
}

// delegateActor reads an optional delegate declaration (asDelegate, else the as_delegate query parameter) for a record
// created in productID. It returns "" when none is declared, "delegate:<name>" when the product's delivery delegation
// grants it, and otherwise writes 403 and returns false. Callers record their person actor when it returns "".
func (products *productStore) delegateActor(w http.ResponseWriter, r *http.Request, asDelegate, productID string) (string, bool) {
	delegate := strings.TrimSpace(cmp.Or(asDelegate, r.URL.Query().Get("as_delegate")))
	if delegate == "" {
		return "", true
	}
	grant, granted := products.productGrant(accessFor(r), delegate, productID)
	if !granted {
		http.Error(w, "no active delivery delegation of this product lets "+delegate+" act on it", http.StatusForbidden)
		return "", false
	}
	return "delegate:" + grant.Delegate, true
}

// deliveryGrant finds an active grant that lets delegate act on the repository, from a product the caller may see.
// The caller must not hold the run store lock: this takes the product store's.
func (products *productStore) deliveryGrant(access requestAccess, delegate, repositoryID string, merge bool) (*deliveryDelegation, bool) {
	products.mu.Lock()
	defer products.mu.Unlock()
	now := time.Now().UTC()
	for _, item := range products.items {
		if item.visible(access) && item.active() && item.DeliveryDelegation.covers(delegate, repositoryID, merge, now) {
			grant := *item.DeliveryDelegation
			return &grant, true
		}
	}
	return nil, false
}
