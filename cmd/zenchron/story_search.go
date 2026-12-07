package main

import (
	"fmt"
	"net/http"
	"strings"
)

// maxStorySearch bounds the search text of a story listing (#621).
const maxStorySearch = 200

// storySearchQuery reads the optional, trimmed, lower-cased q parameter, or writes 400 when it is too long.
func storySearchQuery(w http.ResponseWriter, r *http.Request) (string, bool) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > maxStorySearch {
		http.Error(w, fmt.Sprintf("q must be at most %d bytes", maxStorySearch), http.StatusBadRequest)
		return "", false
	}
	return strings.ToLower(query), true
}

// matches reports whether the story's title or any entry text contains the lower-cased query; an empty query matches.
// ponytail: linear scan of every entry, fine for local products; add an index if stories grow past thousands.
func (item story) matches(query string) bool {
	if query == "" || strings.Contains(strings.ToLower(item.Title), query) {
		return true
	}
	for _, entry := range item.Entries {
		if strings.Contains(strings.ToLower(entry.Text), query) {
			return true
		}
	}
	return false
}
