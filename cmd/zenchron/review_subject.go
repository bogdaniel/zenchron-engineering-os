package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// subjectMode says how a pull request came to exist: published by a Zenchron run, or opened outside Zenchron.
type subjectMode string

const (
	subjectModeDelivery   subjectMode = "delivery"
	subjectModeStandalone subjectMode = "standalone"
)

// maxSubjectTargetSize bounds the target branch name a subject records.
const maxSubjectTargetSize = 255

// reviewSubject is what the host observed on GitHub for one exact pull-request revision (#1013). Every commit is a full
// lowercase SHA read from GitHub by explicit SHA; Base is the target's tip when the subject was observed. The repository
// and pull-request number belong to the observation that holds the subject. The host records facts only: whether a
// subject is current, or whether RunHead differing from Head matters, is Chronwarden's decision (#1038).
type reviewSubject struct {
	Target     string      `json:"target"`
	Mode       subjectMode `json:"mode"`
	RunID      string      `json:"run_id,omitempty"`
	RunHead    string      `json:"run_head,omitempty"`
	Head       string      `json:"head"`
	Base       string      `json:"base"`
	MergeBase  string      `json:"merge_base"`
	Tree       string      `json:"tree"`
	ObservedAt time.Time   `json:"observed_at"`
}

func (subject reviewSubject) valid() bool {
	if subject == (reviewSubject{}) {
		return true
	}
	if !validSubjectTarget(subject.Target) || !fullGitSHA(subject.Head) || !fullGitSHA(subject.Base) ||
		!fullGitSHA(subject.MergeBase) || !fullGitSHA(subject.Tree) || subject.ObservedAt.IsZero() {
		return false
	}
	switch subject.Mode {
	case subjectModeStandalone:
		return subject.RunID == "" && subject.RunHead == ""
	case subjectModeDelivery:
		return validHexID(subject.RunID) && fullGitSHA(subject.RunHead)
	default:
		return false
	}
}

func validSubjectTarget(ref string) bool {
	return ref != "" && len(ref) <= maxSubjectTargetSize && !strings.Contains(ref, "..") &&
		!strings.ContainsFunc(ref, func(character rune) bool { return character < 0x20 || character == 0x7f })
}

// branchTip reads the commit a target branch points at.
func (client gitHubClient) branchTip(ctx context.Context, owner, repository, ref string) (string, error) {
	if !validSubjectTarget(ref) {
		return "", errors.New("pull request target is invalid")
	}
	var branch struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := client.getEscapedPath(ctx, "/repos/"+owner+"/"+repository+"/branches/"+url.PathEscape(ref), nil, &branch); err != nil {
		return "", fmt.Errorf("read target %s: %w", ref, err)
	}
	if !fullGitSHA(branch.Commit.SHA) {
		return "", fmt.Errorf("GitHub returned no full commit for target %s", ref)
	}
	return branch.Commit.SHA, nil
}

// pullRequestSubject resolves the subject of a pull request's head against the target tip base. A producer makes it a
// delivery subject; it must be the run that published the pull request, never one guessed from the branch name.
func (client gitHubClient) pullRequestSubject(
	ctx context.Context, owner, repository string, pull gitHubPullRequest, base string, producer *agentRun,
) (reviewSubject, error) {
	switch {
	case pull.Number < 1:
		return reviewSubject{}, errors.New("pull request number is missing")
	case pull.Base.Repo.ID < 1:
		return reviewSubject{}, errors.New("pull request base repository ID is missing")
	case !validSubjectTarget(pull.Base.Ref):
		return reviewSubject{}, errors.New("pull request target is invalid")
	case !fullGitSHA(pull.Head.SHA):
		return reviewSubject{}, errors.New("pull request head is not a full lowercase commit SHA")
	case !fullGitSHA(base):
		return reviewSubject{}, errors.New("target base is not a full lowercase commit SHA")
	}
	subject := reviewSubject{Target: pull.Base.Ref, Mode: subjectModeStandalone, Head: pull.Head.SHA, Base: base}
	if producer != nil {
		if !validHexID(producer.ID) {
			return reviewSubject{}, errors.New("producing run ID is invalid")
		}
		if !fullGitSHA(producer.CommitSHA) {
			return reviewSubject{}, fmt.Errorf("producing run %s has no full commit SHA", producer.ID)
		}
		subject.Mode, subject.RunID, subject.RunHead = subjectModeDelivery, producer.ID, producer.CommitSHA
	}
	path := "/repos/" + owner + "/" + repository
	var commit struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := client.get(ctx, path+"/git/commits/"+subject.Head, nil, &commit); err != nil {
		return reviewSubject{}, fmt.Errorf("read head commit: %w", err)
	}
	if commit.SHA != subject.Head || !fullGitSHA(commit.Tree.SHA) {
		return reviewSubject{}, errors.New("GitHub returned no full tree for the exact head")
	}
	var comparison struct {
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	// per_page=1 keeps the commit list out of the response. GitHub still lists up to 300 changed files on the first
	// page, so a very large comparison can exceed maxGitHubResponseSize; that fails this pull request only.
	query := url.Values{"per_page": {"1"}}
	if err := client.get(ctx, path+"/compare/"+base+"..."+subject.Head, query, &comparison); err != nil {
		return reviewSubject{}, fmt.Errorf("read merge base: %w", err)
	}
	if !fullGitSHA(comparison.MergeBase.SHA) {
		return reviewSubject{}, errors.New("GitHub returned no full merge base")
	}
	subject.Tree, subject.MergeBase, subject.ObservedAt = commit.Tree.SHA, comparison.MergeBase.SHA, time.Now().UTC()
	return subject, nil
}
