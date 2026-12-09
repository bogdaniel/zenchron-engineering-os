package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// maxMandatoryContextSize bounds the context a unit must receive whole (#819). Above it the run is not given less: its
// claim fails with contextOverflowReason so an operator splits the work or re-plans.
const maxMandatoryContextSize = 160 << 10

// maxCachedKnowledgePacks bounds the compiled knowledge sections kept for reuse.
const maxCachedKnowledgePacks = 256

// contextOverflowReason is the termination reason of an attempt whose mandatory context exceeded the bound.
const contextOverflowReason = "context_overflow"

// contextSection is one named part of a unit's ContextPack: where it comes from, at which revision, and why the run
// receives it. Mandatory sections are never shortened; optional ones are left out whole when over budget.
type contextSection struct {
	name, source, revision, reason string
	mandatory                      bool
	text                           string
}

// contextPackRecord identifies the pack an attempt received: Digest addresses its compiled content, and Reused says its
// knowledge sections were served from a pack compiled for identical inputs instead of being compiled again.
// MandatoryBytes is the size of its mandatory sections, which the claim adds to the task prompt for the limit.
type contextPackRecord struct {
	Digest         string
	Reused         bool
	MandatoryBytes int
}

// compileContextPack joins sections in order. Optional sections share maxEngineeringContextSize and are dropped whole,
// with a note naming them; a manifest lists every included section with its provenance and reason.
func compileContextPack(sections []contextSection, contract string) (string, string, int, error) {
	mandatory := 0
	for _, section := range sections {
		if section.mandatory {
			mandatory += len(section.text)
		}
	}
	if err := checkMandatoryContext(mandatory); err != nil {
		return "", "", 0, err
	}
	var text, manifest strings.Builder
	var dropped []string
	optional := 0
	for _, section := range sections {
		if section.text == "" {
			continue
		}
		if !section.mandatory && optional+len(section.text) > maxEngineeringContextSize {
			dropped = append(dropped, section.name)
			continue
		}
		if !section.mandatory {
			optional += len(section.text)
		}
		text.WriteString(section.text)
		fmt.Fprintf(&manifest, "- %s: %s at %s; %s\n", section.name, section.source, section.revision, section.reason)
	}
	if len(dropped) > 0 {
		fmt.Fprintf(&text, "\n[left out whole to stay within %d bytes of optional context: %s]\n",
			maxEngineeringContextSize, strings.Join(dropped, ", "))
	}
	sum := sha256.Sum256([]byte(text.String()))
	digest := hex.EncodeToString(sum[:])
	return text.String() + "\nContext pack " + digest[:12] + " (task data):\n" + manifest.String() + contract, digest, mandatory, nil
}

// checkMandatoryContext refuses mandatory context over maxMandatoryContextSize: the run must not get less.
func checkMandatoryContext(bytes int) error {
	if bytes <= maxMandatoryContextSize {
		return nil
	}
	return fmt.Errorf("the mandatory context of this run is %d bytes, over the %d-byte limit; split the "+
		"responsibility or re-plan instead of running it with requirements, obligations or findings left out",
		bytes, maxMandatoryContextSize)
}

// knowledgeSections returns the optional engineering-knowledge sections of a unit's pack. They are content-addressed
// by every input they are compiled from (product, repository, title, files, base commit, repository-model revision,
// verification setup and the finished work of the repository), so a later claim with the same inputs reuses them,
// and a change to any input compiles them again. The caller holds store.mu.
func (store *workGraphStore) knowledgeSections(graph *workGraph, productID, title string, files []string) ([]contextSection, bool) {
	var model *repositoryModel
	models := 0
	if linked, exists := store.objectives.products.get(productID); exists {
		model, models = linked.latestModel(graph.Repository), len(linked.RepositoryModels)
	}
	modelRevision, modelIdentity := "none", ""
	if model != nil {
		modelRevision = model.Commit
		modelIdentity = fmt.Sprintf("%s %s %s %s", model.RunID, model.Status, model.Provenance, model.CreatedAt)
	}
	verification := ""
	if project, online := store.runs.registry.onlineProject(graph.ProjectID); online {
		verification = project.Verification
	}
	finished := slices.Clone(store.archivedByRepository[graph.Repository])
	// ponytail: lists every live graph per claim, as earlierFindings already does; index finished ids if this grows.
	for _, other := range store.graphs {
		if other.Repository == graph.Repository && finishedGraph(other.Status) {
			finished = append(finished, other.ID)
		}
	}
	slices.Sort(finished)
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", []any{graph.ID, productID, graph.Repository, title, files, graph.BaseCommit,
		modelRevision, modelIdentity, models, verification, finished}))
	key := hex.EncodeToString(sum[:])
	if cached, exists := store.knowledgePacks[key]; exists {
		return cached, true
	}
	findings := store.earlierFindings(graph, productID, files)
	sections := []contextSection{
		{name: "earlier findings", source: "finished work graphs of the product", revision: fmt.Sprintf("%d finished graphs", len(finished)),
			reason: "risk on the files this responsibility touches", text: findings},
		{name: "decision documents", source: "repository model", revision: shortCommit(modelRevision),
			reason: "architecture decisions whose names match the title", text: decisionDocuments(model, title, graph.BaseCommit)},
		{name: "verification", source: "worker project and repository model", revision: shortCommit(modelRevision),
			reason: "the checks the candidate will face", text: store.verificationContext(graph.ProjectID, model)},
	}
	if strings.Contains(findings, "may be missing") {
		return sections, false // incomplete history is read again by the next claim
	}
	if store.knowledgePacks == nil || len(store.knowledgePacks) >= maxCachedKnowledgePacks {
		// ponytail: clears the whole cache at its bound; evict least recently used if reuse drops measurably.
		store.knowledgePacks = map[string][]contextSection{}
	}
	store.knowledgePacks[key] = sections
	return sections, false
}
