package main

import (
	"strings"
	"testing"
)

// A node that names a persona (its role) resolves among several eligible profiles to the least-privileged one and the
// plan records why; a single eligible profile needs no explanation.
func TestPersonaRoleResolvesToTheLeastPrivilegedProfileWithAnExplanation(t *testing.T) {
	persona := strings.Repeat("9", 32)
	active := &agentPersona{ID: persona, Name: "Engineer", Status: "active"}
	agents := map[string]agentProfile{
		strings.Repeat("1", 32): {ID: strings.Repeat("1", 32), Name: "Broad engineer", Provider: "codex-cli", Status: "active",
			PersonaID: persona, PersonaSnapshot: active, Tools: []string{"code.write", "code.search", "git.read", "tests.run"}},
		strings.Repeat("2", 32): {ID: strings.Repeat("2", 32), Name: "Focused engineer", Provider: "claude-code", Status: "active",
			PersonaID: persona, PersonaSnapshot: active, Tools: []string{"code.write", "git.read"}},
		strings.Repeat("3", 32): {ID: strings.Repeat("3", 32), Name: "Reader", Provider: "claude-code", Status: "active",
			PersonaID: persona, PersonaSnapshot: active, Tools: []string{"git.read"}},
	}
	definition := workflow{Nodes: []workflowNode{
		{ID: "start", Type: "trigger", Data: workflowNodeData{Label: "Start"}},
		{ID: "build", Type: "agent-task", Data: workflowNodeData{Label: "Build", PersonaID: persona}},
		{ID: "integrate", Type: "integrate", Data: workflowNodeData{Label: "Integrate"}},
		{ID: "final", Type: "code-reviewer", Data: workflowNodeData{Label: "Final review", AgentID: strings.Repeat("3",
			32)}},
	}, Edges: []workflowEdge{{ID: "a", Source: "start", Target: "build"}, {ID: "b", Source: "build",
		Target: "integrate"},
		{ID: "c", Source: "integrate", Target: "final"}}}
	proposal, problems := compileWorkflow(definition, agents)
	if len(problems) != 0 {
		t.Fatalf("compile problems: %v", problems)
	}
	build := proposal.Units[0]
	// The reader cannot write code, so two profiles are eligible; the one with fewer tools is chosen and explained.
	if build.AgentID != strings.Repeat("2", 32) || !strings.Contains(build.AssignmentReason, "2 eligible profiles") ||
		!strings.Contains(build.AssignmentReason, "Focused engineer") {
		t.Fatalf("resolved unit = %#v", build)
	}
	delete(agents, strings.Repeat("1", 32))
	if proposal, _ = compileWorkflow(definition, agents); proposal.Units[0].AssignmentReason != "" {
		t.Fatalf("a single eligible profile was explained: %q", proposal.Units[0].AssignmentReason)
	}
}
