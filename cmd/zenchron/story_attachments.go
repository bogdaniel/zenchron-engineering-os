package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// maxStoryAttachment bounds one uploaded client document.
const maxStoryAttachment = 5 << 20

// storyAttachmentTypes are the document types a story accepts. Anything else is refused rather than stored.
var storyAttachmentTypes = []string{"application/pdf", "image/png", "image/jpeg", "text/plain", "text/markdown", "text/csv"}

// storyAttachment describes an uploaded client document. The bytes live beside the story state; the record keeps the
// digest so the stored file can be verified.
type storyAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

func (store *storyStore) attachmentPath(storyID, entryID string) string {
	return filepath.Join(filepath.Dir(store.path), "story-attachments", storyID, entryID)
}

// uploadAttachment stores a client document as an append-only attachment entry. The file name is only a label; the
// stored path is built from IDs, so a name cannot address another file.
func (store *storyStore) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	name := strings.TrimSpace(r.Header.Get("X-Zenchron-File-Name"))
	if err != nil || !slices.Contains(storyAttachmentTypes, contentType) {
		http.Error(w, "attachments may be PDF, PNG, JPEG, plain text, Markdown or CSV", http.StatusUnsupportedMediaType)
		return
	}
	if name == "" || len(name) > 200 || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n") {
		http.Error(w, "X-Zenchron-File-Name must be a 1 to 200 byte file name", http.StatusBadRequest)
		return
	}
	if store.path == "" {
		http.Error(w, "attachments need the persistent control plane", http.StatusServiceUnavailable)
		return
	}
	if _, ok := store.visibleStory(w, r, true); !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxStoryAttachment))
	if err != nil || len(body) == 0 {
		http.Error(w, fmt.Sprintf("an attachment must be 1 byte to %d MiB", maxStoryAttachment>>20), http.StatusRequestEntityTooLarge)
		return
	}
	entryID, err := newStoryID()
	if err != nil {
		http.Error(w, "could not create entry id", http.StatusInternalServerError)
		return
	}
	digest := sha256.Sum256(body)
	store.mu.Lock()
	defer store.mu.Unlock()
	item := store.items[strings.ToLower(r.PathValue("id"))]
	if !store.writableLocked(w, r, item.ProductID) {
		return
	}
	if len(item.Entries) >= maxStoryEntries {
		http.Error(w, fmt.Sprintf("a story holds at most %d entries", maxStoryEntries), http.StatusConflict)
		return
	}
	path := store.attachmentPath(item.ID, entryID)
	if err := writeAttachmentFile(path, body); err != nil {
		http.Error(w, "could not store the attachment", http.StatusInternalServerError)
		return
	}
	entry := storyEntry{ID: entryID, Kind: "attachment", Text: name, Author: cmp.Or(accessFor(r).user, "local"),
		CreatedAt: time.Now().UTC(), Attachment: &storyAttachment{Name: name, ContentType: contentType,
			Size: int64(len(body)), SHA256: hex.EncodeToString(digest[:])}}
	previous := item
	item.Entries = append(slices.Clone(item.Entries), entry)
	item.UpdatedAt = entry.CreatedAt
	store.items[item.ID] = item
	if err := store.persistLocked(); err != nil {
		store.items[item.ID] = previous
		_ = os.Remove(path)
		http.Error(w, "could not persist the attachment entry", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

// writeAttachmentFile writes the bytes through a temporary file and a rename, so a crash never leaves a partial file
// under the final name.
func writeAttachmentFile(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(body); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// downloadAttachment serves an attachment to a caller who may read the story, refusing a file whose bytes no longer
// match the recorded digest.
func (store *storyStore) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	item, ok := store.visibleStory(w, r, false)
	if !ok {
		return
	}
	entryID := strings.ToLower(r.PathValue("entry"))
	index := slices.IndexFunc(item.Entries, func(entry storyEntry) bool { return entry.ID == entryID && entry.Attachment != nil })
	if index < 0 {
		http.NotFound(w, r)
		return
	}
	attachment := item.Entries[index].Attachment
	body, err := os.ReadFile(store.attachmentPath(item.ID, entryID))
	digest := sha256.Sum256(body)
	if err != nil || hex.EncodeToString(digest[:]) != attachment.SHA256 {
		http.Error(w, "the stored attachment is missing or does not match its recorded digest", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", attachment.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": attachment.Name}))
	_, _ = w.Write(body)
}
