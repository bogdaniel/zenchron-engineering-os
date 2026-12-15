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
	"path/filepath"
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

func parseIndexLine[T any](line []byte, number int) (indexLine[T], error) {
	var entry indexLine[T]
	if err := json.Unmarshal(line, &entry); err != nil {
		return indexLine[T]{}, fmt.Errorf("archive index line %d is invalid: %w", number, err)
	}
	if entry.ID == "" {
		return indexLine[T]{}, fmt.Errorf("archive index line %d names no id", number)
	}
	return entry, nil
}

// loadIndexLog reads every entry of an index log into entries. An incomplete JSON fragment at EOF without a newline
// was being appended when the process stopped; its record is still live, so the fragment is cut off and archived
// again later. A complete final JSON entry whose trailing newline was lost is preserved and its newline restored so
// later appends start cleanly. Malformed complete lines and any non-final invalid lines are reported as corruption,
// never skipped or truncated. Fields this binary does not know are ignored, so a binary rolled back past a release
// that added an index field still starts.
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
			if !json.Valid(line) {
				if err := json.NewDecoder(bytes.NewReader(line)).Decode(new(any)); err == nil {
					return fmt.Errorf("archive index line %d has trailing data after JSON value", number)
				}
				if err := file.Truncate(offset); err != nil {
					return fmt.Errorf("cut the interrupted last line of the archive index: %w", err)
				}
				if err := file.Sync(); err != nil {
					return fmt.Errorf("sync archive index after cutting interrupted last line: %w", err)
				}
				return nil
			}
			entry, err := parseIndexLine[T](line, number)
			if err != nil {
				return err
			}
			// Restore the missing trailing newline so subsequent O_APPEND writes do not concatenate onto this record.
			if _, err := file.WriteAt([]byte{'\n'}, offset+int64(len(line))); err != nil {
				return fmt.Errorf("restore archive index trailing newline: %w", err)
			}
			if err := file.Sync(); err != nil {
				return fmt.Errorf("sync archive index after restoring trailing newline: %w", err)
			}
			entries[entry.ID] = entry.Entry
			return nil
		}
		if err != nil {
			return fmt.Errorf("read archive index: %w", err)
		}
		offset += int64(len(line))
		entry, err := parseIndexLine[T](line, number)
		if err != nil {
			return err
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
	_, statErr := os.Lstat(path)
	created := errors.Is(statErr, os.ErrNotExist)
	if created {
		if err := markLegacyIndex(filepath.Dir(path)); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open archive index: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return fmt.Errorf("inspect archive index: %w", err)
	}
	if err := appendIndexBytes(file, info.Size(), lines.Bytes()); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close archive index: %w", err)
	}
	if !created {
		return nil
	}
	return syncDirectory(filepath.Dir(path))
}

// indexFile is the part of an open index log appendIndexBytes uses; tests fake a failing write through it.
type indexFile interface {
	Write(data []byte) (int, error)
	Sync() error
	Truncate(size int64) error
}

// appendIndexBytes appends data at the end of file, which is size bytes long, and syncs it. When the write or sync
// fails, the file is cut back to size, so a partial line never sits before a later append and corrupts the log; a
// failed cut is reported with the original error.
func appendIndexBytes(file indexFile, size int64, data []byte) error {
	err := writeAndSync(file, data)
	if err == nil {
		return nil
	}
	if cut := file.Truncate(size); cut != nil {
		return errors.Join(err, fmt.Errorf("cut the archive index back to %d bytes: %w", size, cut))
	}
	return err
}

func writeAndSync(file indexFile, data []byte) error {
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("append to archive index: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync archive index: %w", err)
	}
	return nil
}

// legacyIndexLogField is the field markLegacyIndex adds to an archive's index.json.
const legacyIndexLogField = "log"

// markLegacyIndex names the log in the archive's index.json before the log is first created. A binary from before
// the log reads only index.json and refuses unknown fields, so after a rollback it fails to start, naming the field,
// instead of silently missing every entry archived since (#744). The entries index.json already holds are kept.
func markLegacyIndex(dir string) error {
	path := filepath.Join(dir, "index.json")
	index := map[string]json.RawMessage{}
	if _, err := loadStateFile(path, &index); err != nil {
		return fmt.Errorf("load the archive index.json: %w", err)
	}
	if _, marked := index[legacyIndexLogField]; marked {
		return nil
	}
	if _, versioned := index["version"]; !versioned {
		index["version"] = json.RawMessage(fmt.Sprint(stateFileVersion))
	}
	index[legacyIndexLogField] = json.RawMessage(`"index.jsonl"`)
	if err := writeStateFile(path, index); err != nil {
		return fmt.Errorf("mark the archive index.json: %w", err)
	}
	return nil
}

// ensureDurableDirectory creates dir and any missing parents privately, syncing each parent a directory was created
// in, so archive records written into it survive a crash.
func ensureDurableDirectory(dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		return ensurePrivateDirectory(dir)
	}
	if err := ensureDurableDirectory(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := ensurePrivateDirectory(dir); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(dir))
}

// syncDirectory makes a file just created in dir durable: its directory entry is synced too.
func syncDirectory(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s to sync it: %w", filepath.Base(dir), err)
	}
	defer handle.Close()
	if err := handle.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", filepath.Base(dir), err)
	}
	return nil
}
