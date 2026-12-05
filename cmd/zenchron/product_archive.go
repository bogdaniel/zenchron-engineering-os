package main

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// archiveProduct removes a product from the catalog ("Remove product"). It only unlinks: the product record, its
// configuration history and knowledge are kept, objectives keep their links, and no local checkout or GitHub
// repository is touched. A product whose objectives still have an unfinished WorkGraph cannot be archived.
func (store *workGraphStore) archiveProduct(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	item, exists := store.objectives.products.get(id)
	if !exists || !item.visible(access) || !item.active() {
		http.NotFound(w, r)
		return
	}
	// Lock the graph lifecycle through the archive commit. Approval uses this same lock, so it
	// cannot create a new unfinished graph between the check and the product-state transition.
	store.mu.Lock()
	objectives := store.objectives.ofProduct(id)
	running := 0
	for _, objective := range objectives {
		if _, executing := store.executingPlanLocked(objective.ID); executing {
			running++
		}
	}
	if running > 0 {
		store.mu.Unlock()
		http.Error(w, fmt.Sprintf("%d of this product's work graphs are still running; cancel or finish them before removing the product", running),
			http.StatusConflict)
		return
	}
	// Story writes recheck the product under the story lock, so archiving under it leaves no window for a story
	// write to land on an archived product. Lock order: graphs, then stories, then products.
	if stories := store.objectives.products.stories; stories != nil {
		stories.mu.Lock()
		defer stories.mu.Unlock()
	}
	archived, err := store.objectives.products.archive(access, id, time.Now().UTC())
	store.mu.Unlock()
	if err != nil {
		log.Printf("could not archive product %s: %v", id, err)
		http.Error(w, "could not persist the product", http.StatusInternalServerError)
		return
	}
	if !archived {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
