package main

import (
	"context"
	"slices"
	"strings"
)

const runtimeActorIgnored = "ignored: Zenchron's own GitHub identity is never feedback"

// ownPublicationIgnored answers the echo of a change request Zenchron published under any identity (#68 D1).
const ownPublicationIgnored = "ignored: Zenchron published this review"

// runtimeActors are the GitHub accounts Zenchron's own App identities act as. Their reviews and comments are never
// human feedback or human approval, whatever author_association GitHub reports (#68, #198, #232). A personal token's
// owner is a person and is not listed.
type runtimeActors struct {
	logins []string
	// incomplete means a configured App's login could not be read; every App bot account then counts as runtime.
	incomplete bool
}

func (actors runtimeActors) includes(login string) bool {
	if slices.ContainsFunc(actors.logins, func(known string) bool { return strings.EqualFold(known, login) }) {
		return true
	}
	return actors.incomplete && strings.HasSuffix(strings.ToLower(login), "[bot]")
}

// humanFeedbackAuthor reports whether a review or comment may be treated as trusted human feedback: GitHub says the
// author belongs to the repository, and the author is not one of Zenchron's own identities.
func (actors runtimeActors) humanFeedbackAuthor(login, association string) bool {
	return trustedGitHubAuthor(association) && !actors.includes(login)
}

// runtimeActors reads every configured App identity's actor login through the cached identity read.
func (registry *workerRegistry) runtimeActors(ctx context.Context) runtimeActors {
	var actors runtimeActors
	for _, role := range gitHubRoles {
		client := registry.gitHubFor(role)
		if client.token != "" || client.appAuth == nil {
			continue
		}
		identity, err := client.appAuth.identity(ctx, client)
		if err != nil {
			actors.incomplete = true
			continue
		}
		actors.logins = append(actors.logins, identity.actorLogin())
	}
	return actors
}
