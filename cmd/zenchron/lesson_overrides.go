package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Override actions: suppress keeps a lesson from planners, correct replaces its advice, restore undoes either.
const (
	lessonSuppress = "suppress"
	lessonCorrect  = "correct"
	lessonRestore  = "restore"

	maxLessonOverrideText = 1000
)

// lessonOverride is one operator decision about a repository's planning lesson (#822). Overrides are append-only:
// the latest one for a lesson holds and the earlier ones stay on record.
type lessonOverride struct {
	ID         string    `json:"id"`
	Repository string    `json:"repository"`
	Lesson     string    `json:"lesson"`
	Action     string    `json:"action"`
	Advice     string    `json:"advice,omitempty"`
	Reason     string    `json:"reason"`
	By         string    `json:"by"`
	At         time.Time `json:"at"`
}

type lessonOverrideState struct {
	Version   int              `json:"version"`
	Overrides []lessonOverride `json:"overrides"`
}

func (store *workGraphStore) lessonOverridesPath() string {
	return store.path + ".lessons.json"
}

// openLessonOverridesLocked loads the overrides; an invalid file stops startup rather than silently dropping a
// suppression.
func (store *workGraphStore) openLessonOverridesLocked() error {
	if store.path == "" {
		return nil
	}
	var state lessonOverrideState
	exists, err := loadStateFileWithLimit(store.lessonOverridesPath(), &state, maxGraphStateFileSize)
	if err != nil {
		return fmt.Errorf("load planning lesson overrides: %w", err)
	}
	if !exists {
		return nil
	}
	if state.Version != stateFileVersion || slices.ContainsFunc(state.Overrides, func(override lessonOverride) bool {
		return override.Lesson == "" || override.Repository == "" || override.By == "" || override.At.IsZero() ||
			!slices.Contains([]string{lessonSuppress, lessonCorrect, lessonRestore}, override.Action)
	}) {
		return fmt.Errorf("load planning lesson overrides: unsupported or invalid state")
	}
	store.lessonOverrides = state.Overrides
	return nil
}

// planningLessons answers GET /api/v1/planning-lessons?repository=<remote>: the lessons of a repository built from work
// of objectives the caller may see, with status and latest override; a planner receives its proposer's view.
func (store *workGraphStore) planningLessons(w http.ResponseWriter, r *http.Request) {
	repository := strings.TrimSpace(r.URL.Query().Get("repository"))
	if repository == "" || !accessFor(r).allows(repository) {
		http.NotFound(w, r)
		return
	}
	store.mu.Lock()
	lessons := store.repositoryLessonsLocked(accessFor(r), repository, time.Now().UTC())
	store.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		Repository string           `json:"repository"`
		Lessons    []planningLesson `json:"lessons"`
	}{repository, append([]planningLesson{}, lessons...)})
}

// overrideLesson answers POST /api/v1/planning-lessons/overrides with {"repository", "lesson", "action", "advice",
// "reason"}. Overrides change what every planner of the repository reads, so when access is enforced only an
// administrator who may read the repository may suppress, correct or restore one of its current lessons; the decision
// is recorded with who made it and why.
func (store *workGraphStore) overrideLesson(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Repository string `json:"repository"`
		Lesson     string `json:"lesson"`
		Action     string `json:"action"`
		Advice     string `json:"advice"`
		Reason     string `json:"reason"`
	}
	if !decodeJSONBody(w, r, &input) {
		return
	}
	input.Repository, input.Advice, input.Reason = strings.TrimSpace(input.Repository), strings.TrimSpace(input.Advice),
		strings.TrimSpace(input.Reason)
	access := accessFor(r)
	switch {
	case input.Repository == "" || !access.allows(input.Repository):
		http.NotFound(w, r)
		return
	case access.enforced && !access.admin:
		http.Error(w, "only an administrator may override planning lessons", http.StatusForbidden)
		return
	case !slices.Contains([]string{lessonSuppress, lessonCorrect, lessonRestore}, input.Action):
		http.Error(w, "action must be suppress, correct or restore", http.StatusBadRequest)
		return
	case input.Reason == "" || len(input.Reason) > maxLessonOverrideText:
		http.Error(w, fmt.Sprintf("reason must be between 1 and %d bytes", maxLessonOverrideText), http.StatusBadRequest)
		return
	case (input.Action == lessonCorrect) != (input.Advice != "") || len(input.Advice) > maxLessonOverrideText:
		http.Error(w, fmt.Sprintf("a correction needs advice of at most %d bytes; other actions take none",
			maxLessonOverrideText), http.StatusBadRequest)
		return
	}
	id, err := newHexID()
	if err != nil {
		http.Error(w, "could not create an override id", http.StatusInternalServerError)
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	now := time.Now().UTC()
	if !slices.ContainsFunc(store.repositoryLessonsLocked(accessFor(r), input.Repository, now), func(lesson planningLesson) bool {
		return lesson.ID == input.Lesson
	}) {
		http.Error(w, "the repository has no such planning lesson", http.StatusNotFound)
		return
	}
	override := lessonOverride{ID: id, Repository: input.Repository, Lesson: input.Lesson, Action: input.Action,
		Advice: input.Advice, Reason: input.Reason, By: cmp.Or(access.user, localOperator), At: now}
	store.lessonOverrides = append(store.lessonOverrides, override)
	if store.path != "" {
		if err := writeStateFileWithLimit(store.lessonOverridesPath(), lessonOverrideState{Version: stateFileVersion,
			Overrides: store.lessonOverrides}, maxGraphStateFileSize); err != nil {
			store.lessonOverrides = store.lessonOverrides[:len(store.lessonOverrides)-1]
			http.Error(w, "could not persist the override", http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, http.StatusCreated, override)
}
