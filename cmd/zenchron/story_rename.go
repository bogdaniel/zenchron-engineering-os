package main

import (
	"net/http"
	"strings"
	"time"
)

// rename changes a story's title when the caller read its current revision. Entries are never touched (#621).
func (store *storyStore) rename(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title            string `json:"title"`
		ExpectedRevision int    `json:"expected_revision"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if _, ok := store.visibleStory(w, r, true); !ok {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	previous := store.items[strings.ToLower(r.PathValue("id"))]
	if !store.writableLocked(w, r, previous.ProductID) {
		return
	}
	if input.ExpectedRevision != previous.Revision {
		http.Error(w, "the story changed since it was read; reload it and try again", http.StatusConflict)
		return
	}
	item := previous
	item.Title, item.Revision, item.UpdatedAt = strings.TrimSpace(input.Title), previous.Revision+1, time.Now().UTC()
	if err := validStory(item); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = previous
		http.Error(w, "could not persist story", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, item)
}
