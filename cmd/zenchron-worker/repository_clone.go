package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

const (
	// cloneTimeout bounds one clone of a newly created repository, which holds at most an initial commit.
	cloneTimeout = 2 * time.Minute
	// cloneStagingPrefix names the exclusive staging folders clones are made in; discovery ignores them.
	cloneStagingPrefix = ".zenchron-clone-"
)

var (
	cloneOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	// The same name rule the control plane applies when creating the repository.
	cloneNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// cloner runs clone commands one at a time in the background so heartbeats continue while a clone runs.
type cloner struct {
	root     string
	workerID string
	config   *workerConfig
	// receipts holds one file per published clone until a heartbeat delivers its result, so a successful clone
	// is still reported after a worker restart.
	receipts string
	mu       sync.Mutex
	queue    []workerapi.CloneCommand
	results  []workerapi.CloneResult
	running  bool
	done     sync.WaitGroup
}

// enqueue accepts the commands of one heartbeat reply; the control plane sends each command once.
func (c *cloner) enqueue(ctx context.Context, commands []workerapi.CloneCommand) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queue = append(c.queue, commands...)
	if c.running || len(c.queue) == 0 {
		return
	}
	c.running = true
	c.done.Add(1)
	go c.drain(ctx)
}

func (c *cloner) drain(ctx context.Context) {
	defer c.done.Done()
	for {
		c.mu.Lock()
		if len(c.queue) == 0 || ctx.Err() != nil {
			c.running = false
			c.mu.Unlock()
			return
		}
		command := c.queue[0]
		c.queue = c.queue[1:]
		c.mu.Unlock()
		result := cloneRepository(ctx, c.root, c.workerID, command, c.config)
		if result.Error == "" {
			if err := c.saveReceipt(command, result); err != nil {
				log.Printf("could not save clone receipt; the result is reported only while this worker runs: %v", err)
			}
		}
		c.mu.Lock()
		c.results = append(c.results, result)
		c.mu.Unlock()
	}
}

// takeResults returns up to MaxCloneResults finished clones for the next heartbeat.
func (c *cloner) takeResults() []workerapi.CloneResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := min(len(c.results), workerapi.MaxCloneResults)
	taken := c.results[:count:count]
	c.results = c.results[count:]
	return taken
}

// returnResults puts results back when the heartbeat carrying them failed.
func (c *cloner) returnResults(results []workerapi.CloneResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.results = append(results, c.results...)
}

// delivered removes the receipts of results a heartbeat delivered.
func (c *cloner) delivered(results []workerapi.CloneResult) {
	for _, result := range results {
		if result.Error != "" {
			continue
		}
		if err := os.Remove(c.receiptPath(result)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("could not remove delivered clone receipt: %v", err)
		}
	}
}

type cloneReceipt struct {
	Command workerapi.CloneCommand `json:"command"`
	Result  workerapi.CloneResult  `json:"result"`
}

func (c *cloner) receiptPath(result workerapi.CloneResult) string {
	return filepath.Join(c.receipts, result.RequestID+"-"+result.AttemptID+".json")
}

func (c *cloner) saveReceipt(command workerapi.CloneCommand, result workerapi.CloneResult) error {
	if err := os.MkdirAll(c.receipts, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(cloneReceipt{Command: command, Result: result})
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(c.receipts, ".receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), c.receiptPath(result))
}

// loadReceipts queues the results of clones published before a restart. A receipt is replayed only while its
// folder is still the checkout that clone published: the same project, origin, and commit.
func (c *cloner) loadReceipts() {
	paths, err := filepath.Glob(filepath.Join(c.receipts, "*.json"))
	if err != nil {
		log.Printf("could not list clone receipts: %v", err)
		return
	}
	for _, path := range paths {
		var receipt cloneReceipt
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &receipt)
		}
		if err != nil || !validID(receipt.Result.RequestID) || !validID(receipt.Result.AttemptID) ||
			c.receiptPath(receipt.Result) != path || !validCloneName(receipt.Command.Name) {
			log.Printf("ignoring invalid clone receipt %s", path)
			continue
		}
		project := projectAt(filepath.Join(c.root, receipt.Command.Name), c.workerID)
		if project.ID != receipt.Result.ProjectID || project.Head != receipt.Result.Head ||
			!strings.EqualFold(project.Remote, "github.com/"+receipt.Command.Owner+"/"+receipt.Command.Name) {
			log.Printf("clone receipt %s no longer matches its checkout; not replaying it", path)
			continue
		}
		c.results = append(c.results, receipt.Result)
	}
}

// wait joins the running clone; the caller cancels its context first.
func (c *cloner) wait() { c.done.Wait() }

// cloneRepository clones a repository the owner created for a new product into <root>/<name> with this worker's
// own Git credentials. It refuses repositories worker.json does not list, never touches or adopts an existing
// folder, and keeps the clone only when its origin is exactly the requested repository.
func cloneRepository(ctx context.Context, root, workerID string, command workerapi.CloneCommand, config *workerConfig) workerapi.CloneResult {
	result := workerapi.CloneResult{RequestID: command.RequestID, AttemptID: command.AttemptID}
	fail := func(message string) workerapi.CloneResult {
		result.Error = fitRunError(message)
		return result
	}
	if !validID(command.RequestID) || !validID(command.AttemptID) || !validCloneName(command.Name) ||
		!cloneOwnerPattern.MatchString(command.Owner) {
		return fail("the clone command is invalid")
	}
	remote := "github.com/" + command.Owner + "/" + command.Name
	// A new clone needs the worker's own account or an explicit operator grant, even on a worker without worker.json.
	if !config.grants(remote) {
		return fail(fmt.Sprintf("this worker clones only repositories of its own GitHub account or listed in worker.json, "+
			"and %s is neither; sign the worker's Git in to the owning account or list it in worker.json", remote))
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return fail("the projects folder could not be resolved")
	}
	if info, err := os.Stat(absoluteRoot); err != nil || !info.IsDir() || isGitCheckout(absoluteRoot) {
		return fail("the projects folder is not a folder of checkouts")
	}
	target := filepath.Join(absoluteRoot, command.Name)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Sprintf("the projects folder already has %s; nothing was overwritten or adopted", command.Name))
	}
	// The staging folder is created exclusively with a random name, so only this attempt ever owns or removes it.
	staging, err := os.MkdirTemp(absoluteRoot, cloneStagingPrefix)
	if err != nil {
		return fail("a staging folder could not be created")
	}
	defer func() {
		// The staging folder is this attempt's own; after publishing it is empty.
		if err := os.RemoveAll(staging); err != nil {
			log.Printf("could not remove clone staging folder %s: %v", staging, err)
		}
	}()
	cloneCtx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	clone := gitCommand(cloneCtx, "clone", "--quiet", "--", "https://"+remote+".git", staging)
	clone.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if output, err := clone.CombinedOutput(); err != nil {
		return fail("git clone failed: " + lastLine(string(output)))
	}
	head := gitHead(staging)
	if !strings.EqualFold(gitRemote(staging), remote) || head == "" {
		return fail("the clone's origin is not the created repository or it has no initial commit")
	}
	// #540 creates products on an initial main branch; any other default branch is refused, not registered.
	remoteMain, err := gitOutput(cloneCtx, "-C", staging, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main^{commit}")
	if currentBranch(staging) != "main" || err != nil || strings.TrimSpace(remoteMain) != head {
		return fail("the created repository's initial branch is not main; nothing was published")
	}
	// Publish without replacing: claim the name with an exclusive mkdir, which fails if anything is already there,
	// then move the clone's entries into the folder this attempt now owns.
	if err := os.Mkdir(target, 0o755); err != nil {
		return fail(fmt.Sprintf("the projects folder already has %s; nothing was overwritten or adopted", command.Name))
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		_ = os.Remove(target) // Still the empty folder this attempt created.
		return fail("the clone could not be read for publishing")
	}
	for _, entry := range entries {
		if err := os.Rename(filepath.Join(staging, entry.Name()), filepath.Join(target, entry.Name())); err != nil {
			// Never delete a half-published folder: report it for the owner to inspect.
			return fail(fmt.Sprintf("the clone was only partly moved into %s; inspect that folder", command.Name))
		}
	}
	if gitHead(target) != head {
		return fail(fmt.Sprintf("the published checkout in %s is not the cloned commit; inspect that folder", command.Name))
	}
	result.ProjectID, result.Head = projectAt(target, workerID).ID, head
	return result
}

func validCloneName(name string) bool {
	return cloneNamePattern.MatchString(name) && name != "." && name != ".." &&
		!strings.HasSuffix(strings.ToLower(name), ".git") && !strings.HasPrefix(name, cloneStagingPrefix)
}

func lastLine(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
