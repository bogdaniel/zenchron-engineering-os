package main

import "testing"

// Enforced access without a compiled policy has no way to resolve the plan creator's rights: forUser would hand back the
// caller's own access, so an administrator-shaped caller would stand in for the proposer. The lesson scope must fail closed.
func TestLessonProposerFailsClosedWithoutAPolicy(t *testing.T) {
	plan := objectivePlan{CreatedBy: "alice", Repository: "github.com/acme/platform"}
	for name, access := range map[string]requestAccess{
		"enforced without policy":       {enforced: true, user: "bob"},
		"enforced admin without policy": {enforced: true, admin: true, user: "bob"},
	} {
		if proposer, ok := lessonProposer(plan, access); ok {
			t.Errorf("%s: lessonProposer returned %#v, want no proposer", name, proposer)
		}
	}
}
