package main

import (
	"net/http"
	"slices"
	"sort"
	"strings"
)

// productMember is a verified identity the access policy grants access to some of a product's repositories (#560).
// It is a reference only: repository access never grants plan approval, publication, merge or acceptance, which keep
// their own exact-subject authorization checks.
type productMember struct {
	Login string `json:"login"`
	// Repositories are the product repositories this identity may access, limited to those the caller may see.
	Repositories []string `json:"repositories"`
	// Administrator marks a policy administrator, who may access every repository.
	Administrator bool `json:"administrator"`
}

type productTeam struct {
	// Available is false when no access policy exists (an unauthenticated local workspace): no identity is verified.
	Available bool            `json:"available"`
	Reason    string          `json:"reason,omitempty"`
	Members   []productMember `json:"members"`
	Note      string          `json:"note"`
}

const teamAuthorityNote = "Repository access is not approval, publication, merge or acceptance authority; those are checked for each exact action."

// team lists the identities the current access policy grants access to the product's repositories. The policy is read
// on every request, so a revoked grant disappears at once. Only repositories the caller may see are disclosed.
func (store *productStore) team(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	item, exists := store.get(strings.ToLower(r.PathValue("id")))
	if !exists || !item.visible(access) {
		http.NotFound(w, r)
		return
	}
	if !access.enforced || access.policy == nil {
		writeJSON(w, http.StatusOK, productTeam{Members: []productMember{}, Note: teamAuthorityNote,
			Reason: "This workspace has no access policy, so no operator identity is verified."})
		return
	}
	if len(item.AccessRepositories) == 0 {
		writeJSON(w, http.StatusOK, productTeam{Members: []productMember{}, Note: teamAuthorityNote,
			Reason: "This product's repositories were not recorded under the access policy, so no identity can be associated with it."})
		return
	}
	var repositories []string
	for _, repository := range item.AccessRepositories {
		if access.allows(repository) && !slices.Contains(repositories, repository) {
			repositories = append(repositories, repository)
		}
	}
	sort.Strings(repositories)
	members := []productMember{}
	for login, granted := range access.policy.Users {
		var shared []string
		for _, repository := range repositories {
			if slices.ContainsFunc(granted, func(grant string) bool { return sameRepository(grant, repository) }) {
				shared = append(shared, repository)
			}
		}
		if len(shared) > 0 {
			members = append(members, productMember{Login: strings.ToLower(login), Repositories: shared})
		}
	}
	for _, admin := range access.policy.Admins {
		members = append(members, productMember{Login: strings.ToLower(admin), Repositories: repositories, Administrator: true})
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Login < members[j].Login })
	writeJSON(w, http.StatusOK, productTeam{Available: true, Members: members, Note: teamAuthorityNote})
}
