package main

import "fmt"

// Work item kinds share the objective record so existing IDs, plans, WorkGraphs and deep links stay valid.
const (
	kindObjective = "objective"
	kindTask      = "task"
	kindSubtask   = "subtask"
	// maxHierarchyDepth bounds nesting so ancestor walks and UI trees stay small.
	maxHierarchyDepth = 8
)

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

// hasChildOutsideProductLocked reports whether moving id to productID would split it from a child.
func (store *objectiveStore) hasChildOutsideProductLocked(id, productID string) bool {
	for _, child := range store.items {
		if child.ParentID == id && child.ProductID != productID {
			return true
		}
	}
	return false
}
