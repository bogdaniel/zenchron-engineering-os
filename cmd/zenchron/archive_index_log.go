package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
)

// An archive index is an append-only log of JSON lines, one entry each, so it is never rewritten whole and no file
// limit applies to it: growth cannot fail startup or admission (#744). A later line for the same id replaces an earlier
// one, which is how an interrupted archive pass that is repeated records the same entry again.
// ponytail: the whole index is held in memory once loaded, a few hundred bytes an entry; move it into a database
// before installs reach millions of archived records.
type indexLine[T any] struct {
	ID    string `json:"id"`
	Entry T      `json:"entry"`
}

// loadIndexLog reads every entry of an index log into entries. A final line without its newline was being appended
// when the process stopped; its record is still live, so the fragment is cut off and archived again later. Any other
// line that does not decode is corruption and is reported, never skipped.
func loadIndexLog[T any](path string, entries map[string]T) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open archive index: %w", err)
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	var offset int64
	for number := 1; ; number++ {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) == 0 {
				return nil
			}
			if err := file.Truncate(offset); err != nil {
				return fmt.Errorf("cut the interrupted last line of the archive index: %w", err)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read archive index: %w", err)
		}
		offset += int64(len(line))
		var entry indexLine[T]
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&entry); err != nil {
			return fmt.Errorf("archive index line %d is invalid: %w", number, err)
		}
		if entry.ID == "" {
			return fmt.Errorf("archive index line %d names no id", number)
		}
		entries[entry.ID] = entry.Entry
	}
}

// appendIndexLog adds entries to an index log in one write and syncs it before returning, so an entry is durable
// before the caller removes its record from live state.
func appendIndexLog[T any](path string, entries map[string]T) error {
	var lines bytes.Buffer
	for _, id := range slices.Sorted(maps.Keys(entries)) {
		line, err := json.Marshal(indexLine[T]{ID: id, Entry: entries[id]})
		if err != nil {
			return fmt.Errorf("encode archive index entry %s: %w", id, err)
		}
		lines.Write(append(line, '\n'))
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open archive index: %w", err)
	}
	if _, err := file.Write(lines.Bytes()); err != nil {
		file.Close()
		return fmt.Errorf("append to archive index: %w", err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("sync archive index: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close archive index: %w", err)
	}
	return nil
}
