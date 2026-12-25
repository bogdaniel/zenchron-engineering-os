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
	"strings"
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
// line that does not decode is corruption and is reported, never skipped. Fields this binary does not know are
// ignored, so a binary rolled back past a release that added an index field still starts.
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
		if err := json.Unmarshal(line, &entry); err != nil {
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
//
// A failed append whose cut also failed leaves a partial last line, which is removed here before appending after it
// (#975); a failed removal refuses the append. A last line that is complete JSON and only lacks its newline is kept:
// the newline is written first.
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
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open archive index: %w", err)
	}
	size, added, err := endOnALine(file, lines.Bytes())
	if err != nil {
		file.Close()
		return err
	}
	if err := appendIndexBytes(file, size, added); err != nil {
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

// endOnALine readies the log for appending added, returning the log's size and the bytes to write. A log that ends in
// a newline, or is empty, is only read at its last byte. Otherwise the whole log is read once to find the last line: a
// complete one gets its newline written first, a partial one is cut.
func endOnALine(file *os.File, added []byte) (int64, []byte, error) {
	info, err := file.Stat()
	if err != nil {
		return 0, nil, fmt.Errorf("inspect archive index: %w", err)
	}
	size := info.Size()
	if size == 0 {
		return size, added, nil
	}
	last := make([]byte, 1)
	if _, err := file.ReadAt(last, size-1); err != nil {
		return 0, nil, fmt.Errorf("read archive index: %w", err)
	}
	if last[0] == '\n' {
		return size, added, nil
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return 0, nil, fmt.Errorf("read archive index: %w", err)
	}
	tail := data[bytes.LastIndexByte(data, '\n')+1:]
	if json.Valid(tail) {
		return size, append([]byte{'\n'}, added...), nil
	}
	size -= int64(len(tail))
	if err := file.Truncate(size); err != nil {
		return 0, nil, fmt.Errorf("cut the partial last line of the archive index: %w", err)
	}
	return size, added, nil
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

// refuseOrphanedRecords fails when dir's index.json names a log that is not there while dir holds a record known does
// not recognise: the index was lost, for example by a restore that left it out, and opening without it would silently
// drop every record archived into it (#977). The index is not rebuilt: records do not hold everything it did. Records
// that are all known open, as after a stop between marking index.json and creating the log.
func refuseOrphanedRecords(dir string, known func(name string) bool) error {
	var index map[string]json.RawMessage
	if _, err := loadStateFile(filepath.Join(dir, "index.json"), &index); err != nil {
		return fmt.Errorf("load the archive index.json: %w", err)
	}
	if _, marked := index[legacyIndexLogField]; !marked {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(dir, "index.jsonl")); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list the archive: %w", err)
	}
	for _, file := range files {
		name, isJSON := strings.CutSuffix(file.Name(), ".json")
		if isJSON && name != "index" && !known(name) {
			return fmt.Errorf("%s has no index.jsonl but holds the record %s that nothing else names; restore index.jsonl "+
				"from the same backup as the records", dir, file.Name())
		}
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
