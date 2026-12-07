package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"
)

// Work item kinds share the objective record so existing IDs, plans, WorkGraphs and deep links stay valid.
const (
	kindObjective = "objective"
	kindTask      = "task"
	kindSubtask   = "subtask"
	// maxHierarchyDepth bounds nesting so ancestor walks and UI trees stay small.
	maxHierarchyDepth = 8
)

// workflowBinding is the workflow that governs an item and where that choice came from, so selection is explainable.
type workflowBinding struct {
	WorkflowID string
	// Source names the deciding record, such as "request", "task", "objective \"Checkout\"" or "product default".
	Source string
}

// resolveWorkflow walks from item up its ancestors and returns the nearest bound workflow, then the product
// default. It returns the zero binding when nothing is bound; the caller then plans dynamically or by hand.
func (store *objectiveStore) resolveWorkflow(item objective, productDefault string) workflowBinding {
	store.mu.RLock()
	defer store.mu.RUnlock()
	for current, depth := item, 0; depth <= maxHierarchyDepth; depth++ {
		if current.WorkflowID != "" {
			return workflowBinding{WorkflowID: current.WorkflowID, Source: current.Kind + " " + strconv.Quote(current.Title)}
		}
		parent, exists := store.items[current.ParentID]
		if current.ParentID == "" || !exists {
			break
		}
		current = parent
	}
	if productDefault != "" {
		return workflowBinding{WorkflowID: productDefault, Source: "product default"}
	}
	return workflowBinding{}
}

// workflowBindingChange is one append-only entry of an item's binding history (#626): who changed the binding,
// when, from which workflow to which, and the version the new workflow had then. To is empty when cleared.
type workflowBindingChange struct {
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
	From    string    `json:"from,omitempty"`
	To      string    `json:"to,omitempty"`
	Version int       `json:"version,omitempty"`
}

// recordBindingChange appends a history entry when item's binding differs from previous. It never rewrites
// earlier entries.
// ponytail: history is unbounded; bindings change rarely, cap it if a record ever grows large.
func (store *objectiveStore) recordBindingChange(item *objective, previous, by string, at time.Time) {
	item.WorkflowHistory = withBindingChange(item.WorkflowHistory, workflowBindingChange{By: by, At: at, From: previous,
		To: item.WorkflowID, Version: store.products.workflowVersion(item.WorkflowID)})
}

// withBindingChange returns history with change appended, or history itself when change binds nothing new. The
// earlier entries are never rewritten. Work items and product defaults share it (#626).
func withBindingChange(history []workflowBindingChange, change workflowBindingChange) []workflowBindingChange {
	if change.From == change.To {
		return history
	}
	return append(slices.Clip(history), change)
}

// maxDependencies bounds one item's depends_on list.
const maxDependencies = 50

// checkDependenciesLocked validates that item may depend on ids: visible, same product, not itself, and acyclic.
// The caller holds store.mu.
func (store *objectiveStore) checkDependenciesLocked(access requestAccess, item objective, ids []string) error {
	if len(ids) > maxDependencies {
		return fmt.Errorf("depends_on holds at most %d items", maxDependencies)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		dependency, exists := store.items[id]
		if !exists || !store.visible(access, dependency) || seen[id] {
			return fmt.Errorf("depends_on must list distinct visible work items")
		}
		seen[id] = true
		if id == item.ID || store.dependsOnLocked(id, item.ID, map[string]bool{}) {
			return fmt.Errorf("depends_on would create a dependency cycle")
		}
		if dependency.ProductID != item.ProductID {
			return fmt.Errorf("dependency belongs to a different product")
		}
	}
	return nil
}

// dependsOnLocked reports whether from transitively depends on target.
func (store *objectiveStore) dependsOnLocked(from, target string, visited map[string]bool) bool {
	if visited[from] {
		return false
	}
	visited[from] = true
	for _, next := range store.items[from].DependsOn {
		if next == target || store.dependsOnLocked(next, target, visited) {
			return true
		}
	}
	return false
}

// deliveryCycle reports whether the items' delivery order is impossible. Two edges order delivery: a dependency must
// finish before its dependant, and a child before its parent. Each graph can be acyclic on its own while the
// combination is not, for example a child that depends on its own parent.
// ponytail: whole-graph DFS per write, fine for local workspaces below ~10k items; index edges if this grows.
func deliveryCycle(items map[string]objective) bool {
	before := map[string][]string{}
	for id, item := range items {
		before[id] = append(before[id], item.DependsOn...)
		if item.ParentID != "" {
			before[item.ParentID] = append(before[item.ParentID], id)
		}
	}
	const unvisited, active, done = 0, 1, 2
	state := map[string]int{}
	var visit func(id string) bool
	visit = func(id string) bool {
		switch state[id] {
		case active:
			return true
		case done:
			return false
		}
		state[id] = active
		for _, next := range before[id] {
			if visit(next) {
				return true
			}
		}
		state[id] = done
		return false
	}
	for id := range items {
		if state[id] == unvisited && visit(id) {
			return true
		}
	}
	return false
}

// deliveryCycleWithLocked reports whether storing item would make delivery order impossible. The caller holds store.mu.
func (store *objectiveStore) deliveryCycleWithLocked(item objective) bool {
	items := maps.Clone(store.items)
	items[item.ID] = item
	return deliveryCycle(items)
}

func validWorkItemKind(kind string) bool {
	return kind == kindObjective || kind == kindTask || kind == kindSubtask
}

// allowedParentKind reports whether a child of kind may sit directly under a parent of parentKind.
func allowedParentKind(kind, parentKind string) bool {
	switch kind {
	case kindObjective, kindTask:
		return parentKind == kindObjective
	case kindSubtask:
		return parentKind == kindTask || parentKind == kindSubtask
	}
	return false
}

// hierarchyProblem checks a whole snapshot the way runtime writes are checked: kind nesting, same product, a
// parent for every Subtask, no cycles, and at most maxHierarchyDepth levels. Loading uses it so malformed persisted
// state is refused at startup instead of surviving until the next write.
func hierarchyProblem(items map[string]objective) error {
	for id, item := range items {
		if item.Kind == kindSubtask && item.ParentID == "" {
			return fmt.Errorf("subtask %q has no parent", id)
		}
		depth := 1
		for current := item; current.ParentID != ""; depth++ {
			parent, exists := items[current.ParentID]
			if !exists || !allowedParentKind(current.Kind, parent.Kind) || parent.ProductID != current.ProductID {
				return fmt.Errorf("invalid parent for %q", current.ID)
			}
			if parent.ID == id || depth >= maxHierarchyDepth {
				return fmt.Errorf("hierarchy of %q has a cycle or exceeds %d levels", id, maxHierarchyDepth)
			}
			current = parent
		}
	}
	return nil
}

// migrateLegacyObjective fills v2 fields on records written before hierarchy existed.
func migrateLegacyObjective(item objective) objective {
	if item.Kind == "" {
		item.Kind = kindObjective
	}
	if item.Revision == 0 {
		item.Revision = 1
	}
	item.GitHubIssue = migrateLegacyIssueLink(item.GitHubIssue)
	return item
}

// checkParentLocked validates placing item under parentID. The caller holds store.mu.
func (store *objectiveStore) checkParentLocked(access requestAccess, item objective, parentID string) error {
	if parentID == "" {
		if item.Kind == kindSubtask {
			return fmt.Errorf("a subtask requires a parent task")
		}
		return nil
	}
	parent, exists := store.items[parentID]
	if !exists || !store.visible(access, parent) {
		return fmt.Errorf("parent_id does not identify a visible work item")
	}
	if !allowedParentKind(item.Kind, parent.Kind) {
		return fmt.Errorf("a %s cannot be placed under a %s", item.Kind, parent.Kind)
	}
	if parent.ProductID != item.ProductID {
		return fmt.Errorf("parent belongs to a different product")
	}
	// Levels are counted as hierarchyProblem counts them at startup: every ancestor, the item and its subtree.
	height := store.subtreeHeightLocked(item.ID, 0)
	depth := 1
	for ancestor := parent; ; depth++ {
		if ancestor.ID == item.ID {
			return fmt.Errorf("parent_id would create a cycle")
		}
		if depth+1+height > maxHierarchyDepth {
			return fmt.Errorf("hierarchy exceeds %d levels", maxHierarchyDepth)
		}
		if ancestor.ParentID == "" {
			return nil
		}
		ancestor = store.items[ancestor.ParentID]
	}
}

// subtreeHeightLocked returns how many levels hang below id. The caller holds store.mu.
// ponytail: linear scan per level, fine for local workspaces below ~10k items; index children if this grows.
func (store *objectiveStore) subtreeHeightLocked(id string, depth int) int {
	if depth > maxHierarchyDepth {
		return depth
	}
	height := 0
	for _, child := range store.items {
		if child.ParentID == id {
			height = max(height, 1+store.subtreeHeightLocked(child.ID, depth+1))
		}
	}
	return height
}

// checkPlacementLocked validates item's parent and dependencies. The caller holds store.mu.
func (store *objectiveStore) checkPlacementLocked(access requestAccess, item objective) error {
	if len(item.WorkflowID) > 100 {
		return fmt.Errorf("workflow_id exceeds 100 bytes")
	}
	if err := store.checkParentLocked(access, item, item.ParentID); err != nil {
		return err
	}
	if err := store.checkDependenciesLocked(access, item, item.DependsOn); err != nil {
		return err
	}
	if err := store.checkRelatedLocked(access, item); err != nil {
		return err
	}
	if store.deliveryCycleWithLocked(item) {
		return fmt.Errorf("this parent and dependencies would make delivery order impossible (an item would wait for its own parent or child)")
	}
	return nil
}

// hasRelationOutsideProductLocked reports whether moving id to productID would split it from a child or from an
// item that depends on it.
func (store *objectiveStore) hasRelationOutsideProductLocked(id, productID string) bool {
	for _, other := range store.items {
		if other.ProductID != productID && (other.ParentID == id || slices.Contains(other.DependsOn, id) || slices.Contains(other.Related, id)) {
			return true
		}
	}
	return false
}

// checkRelatedLocked validates related links: distinct visible items of the same product, never the item itself.
// They carry no order, so they cannot form a delivery cycle.
func (store *objectiveStore) checkRelatedLocked(access requestAccess, item objective) error {
	if len(item.Related) > maxDependencies {
		return fmt.Errorf("related holds at most %d items", maxDependencies)
	}
	seen := map[string]bool{}
	for _, id := range item.Related {
		other, exists := store.items[id]
		if !exists || !store.visible(access, other) || seen[id] || id == item.ID || other.ProductID != item.ProductID {
			return fmt.Errorf("related must list distinct visible work items of the same product, other than the item")
		}
		seen[id] = true
	}
	return nil
}
