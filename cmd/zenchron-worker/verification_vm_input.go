package main

import (
	"archive/tar"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// writeVMInput writes the guest's read-only input disk: the manifest, the candidate as `git archive` produces it with
// a minimal Git directory of the candidate commit alone (#868), and offline dependencies: a Go module cache downloaded on the host from the candidate's go.mod and go.sum, and
// the project's npm cache. Nothing else from the host is in it.
func writeVMInput(
	ctx context.Context, path, directory, gitDir string, vm *verificationVM, manifest vmManifest, workspace runWorkspace,
) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := tar.NewWriter(&cappedWriter{writer: file, remaining: vmInputLimit})
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if err := writeTarFile(writer, "manifest.json", encoded); err != nil {
		return err
	}
	candidateGit, err := candidateGitDirectory(ctx, directory, gitDir, manifest.Commit)
	if err != nil {
		return err
	}
	// Archive from the worker's own minimal Git directory, so the run's Git directory is never modified.
	if err := writeCandidateArchive(ctx, writer, candidateGit, manifest.Commit); err != nil {
		return fmt.Errorf("archive the candidate: %w", err)
	}
	if err := writeTarTree(writer, "candidate/.git", candidateGit); err != nil {
		return fmt.Errorf("pack the candidate's Git directory: %w", err)
	}
	if err := checkCandidateNodeEngines(ctx, gitDir, manifest.Commit, vm); err != nil {
		return err
	}
	modules, err := downloadGoModules(ctx, workspace, directory, gitDir, vm, manifest.Commit)
	if err != nil {
		return err
	}
	if modules != "" {
		if err := writeTarTree(writer, "gomodcache", modules); err != nil {
			return fmt.Errorf("pack the Go module cache: %w", err)
		}
	}
	if cache := npmCache(workspace.agentEnvironment); cache != "" {
		if err := writeTarTree(writer, "npm-cache", cache); err != nil {
			return fmt.Errorf("pack the npm cache: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return file.Close()
}

// cappedWriter fails once more than remaining bytes are written.
type cappedWriter struct {
	writer    io.Writer
	remaining int64
}

func (capped *cappedWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > capped.remaining {
		return 0, fmt.Errorf("%w: it exceeds %d MiB", errVMInputRejected, vmInputLimit>>20)
	}
	capped.remaining -= int64(len(data))
	return capped.writer.Write(data)
}

func writeTarFile(writer *tar.Writer, name string, content []byte) error {
	if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err := writer.Write(content)
	return err
}

// writeCandidateArchive copies `git archive` of the commit under candidate/. gitDir is the worker's own candidate Git
// directory, never the run's. Its temporary info/attributes, which wins over the tree's .gitattributes, turns off
// the repository's distribution rules, so export-ignore drops nothing and export-subst rewrites nothing (#972). No
// global or system configuration applies, so the host's autocrlf or filter commands do not change the files; the
// candidate's own text, eol and ident attributes still apply as in a checkout.
func writeCandidateArchive(ctx context.Context, writer *tar.Writer, gitDir, commit string) (err error) {
	info := filepath.Join(gitDir, "info")
	createdInfo := os.Mkdir(info, 0o700) == nil
	if createdInfo {
		// Removing the info/ it created leaves the guest's Git directory as candidateGitDirectory built it.
		defer func() { err = errors.Join(err, os.Remove(info)) }()
	}
	// O_EXCL: an attributes file this function did not write is never replaced or removed.
	attributes := filepath.Join(info, "attributes")
	override, err := os.OpenFile(attributes, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write the export attribute override: %w", err)
	}
	defer func() { err = errors.Join(err, os.Remove(attributes)) }()
	_, writeErr := override.WriteString("* -export-ignore -export-subst\n")
	if err := errors.Join(writeErr, override.Close()); err != nil {
		return err
	}
	archive := gitCommand(ctx, "--git-dir="+gitDir, "archive", "--format=tar", commit)
	archive.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	stdout, err := archive.StdoutPipe()
	if err != nil {
		return err
	}
	if err := archive.Start(); err != nil {
		return err
	}
	// Wait exactly once on every path; kill first on failure so git is not left blocked writing the pipe (#973).
	if err := copyCandidateEntries(writer, tar.NewReader(stdout)); err != nil {
		_ = archive.Process.Kill()
		_ = archive.Wait()
		return err
	}
	return archive.Wait()
}

func copyCandidateEntries(writer *tar.Writer, reader *tar.Reader) error {
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		header.Name = "candidate/" + header.Name
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if _, err := io.Copy(writer, reader); err != nil {
			return err
		}
	}
}

// writeTarTree adds a host directory under prefix: directories, regular files and symbolic links only.
func writeTarTree(writer *tar.Writer, prefix, root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		link := ""
		if entry.Type()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		} else if !entry.IsDir() && !entry.Type().IsRegular() {
			return nil
		}
		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(filepath.Join(prefix, relative))
		header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(writer, file)
		return err
	})
}

// downloadGoModules fills one module cache from every go.mod in the candidate (#870), each with its go.sum, read from
// Git rather than the worktree, and returns it; "" when the candidate has no go.mod. Modules under testdata, vendor
// and directories the go command ignores are skipped. The go.mod files are untrusted, so each download runs under the
// verification Seatbelt profile with a fixed environment: only the public module proxy, checksums always checked
// against the public checksum database, no VCS, no workspace file, no credentials (empty HOME, no netrc, no Git
// configuration, GOAUTH off) and none of the worker's Go settings. The session deadline bounds it, and the shared
// cache size is capped. A go directive newer than the image's Go is the environment's limit, so it is reported
// unavailable.
func downloadGoModules(
	ctx context.Context, workspace runWorkspace, directory, gitDir string, vm *verificationVM, commit string,
) (string, error) {
	listed, err := gitOutput(ctx, "--git-dir="+gitDir, "ls-tree", "-r", "--name-only", commit)
	if err != nil {
		return "", fmt.Errorf("list the candidate's Go module files: %w", err)
	}
	modules, files := goModuleFiles(strings.Split(listed, "\n"))
	if len(modules) == 0 {
		return "", nil
	}
	if len(modules) > maxVMGoModules {
		return "", fmt.Errorf("%w: the candidate has %d Go modules; at most %d are prepared", errVMInputRejected,
			len(modules), maxVMGoModules)
	}
	imageGo, err := os.ReadFile(filepath.Join(vm.Image, "go-version"))
	if err != nil {
		return "", fmt.Errorf("%w: %v", errVerificationVMUnavailable, err)
	}
	goBinary, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("find the host Go toolchain for the module download: %w", err)
	}
	hostGo, err := hostGoVersion(ctx, goBinary)
	if err != nil {
		return "", err
	}
	root := filepath.Join(directory, "gomod")
	for _, name := range files {
		content, err := gitOutput(ctx, "--git-dir="+gitDir, "show", commit+":"+name)
		if err != nil {
			return "", fmt.Errorf("read the candidate's %s: %w", name, err)
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			return "", err
		}
		if path.Base(name) != "go.mod" {
			continue
		}
		if err := checkGoMod(content, strings.TrimSpace(string(imageGo)), hostGo); err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
	}
	sandbox, err := isolatedVerificationPrefix(workspace)
	if err != nil {
		return "", fmt.Errorf("prepare the module download's sandbox: %w", err)
	}
	cache := filepath.Join(directory, "gomodcache")
	environment, err := goModuleDownloadEnvironment(directory, goBinary, cache)
	if err != nil {
		return "", err
	}
	for _, module := range modules {
		download := func(output *tailBuffer) error {
			command := workspace.owner.command(ctx, append(slices.Clone(sandbox), goBinary, "mod", "download"))
			command.Dir, command.Env, command.Stdout, command.Stderr = filepath.Join(root, filepath.FromSlash(module)),
				environment, output, output
			return runWithSizeCap(workspace.owner, command, cache, vmModuleCacheLimit)
		}
		if err := downloadWithOneRetry(ctx, download); err != nil {
			return "", fmt.Errorf("module %s: %w", cmp.Or(module, "."), err)
		}
	}
	if _, err := os.Stat(cache); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return cache, nil
}

// maxVMGoModules bounds the modules one candidate may have prepared. ponytail: a fixed count; derive it from the
// session deadline if repositories need more.
const maxVMGoModules = 32

// goModuleFiles returns the candidate's module directories ("" for the root) and the go.mod and go.sum files to read,
// skipping the trees the go command never builds: testdata, vendor, and names starting with "." or "_".
func goModuleFiles(paths []string) (modules, files []string) {
	for _, name := range paths {
		base := path.Base(name)
		// A crafted tree can list names such as a/../../go.mod; only local names are ever written under the session.
		if base != "go.mod" && base != "go.sum" || !filepath.IsLocal(name) || ignoredGoTree(path.Dir(name)) {
			continue
		}
		files = append(files, name)
		if base == "go.mod" {
			modules = append(modules, strings.TrimPrefix(path.Dir(name), "."))
		}
	}
	return modules, files
}

func ignoredGoTree(directory string) bool {
	for _, segment := range strings.Split(directory, "/") {
		if segment == "testdata" || segment == "vendor" || segment != "." && (strings.HasPrefix(segment, ".") ||
			strings.HasPrefix(segment, "_")) {
			return true
		}
	}
	return false
}

// downloadWithOneRetry runs one module download. #871: a proxy outage that recovers before the probe would otherwise
// blame the candidate, so a failure the probe cannot attribute is retried exactly once. The output stays no evidence:
// only the worker's own probe can make it the environment's failure, so a candidate cannot buy more than this retry.
func downloadWithOneRetry(ctx context.Context, download func(*tailBuffer) error) error {
	for attempt := 1; ; attempt++ {
		output := &tailBuffer{limit: verificationOutputTail}
		err := download(output)
		if err == nil {
			return nil
		}
		if errors.Is(err, errVMInputRejected) || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		if errors.Is(err, errModuleDownloadNotStarted) {
			return fmt.Errorf("download the candidate's Go modules: %v: %s", err, output.String())
		}
		if probeErr := probeModuleSources(ctx); probeErr != nil {
			return fmt.Errorf("download the candidate's Go modules: %v; %w: %s", err, probeErr, output.String())
		}
		if attempt == moduleDownloadAttempts {
			return fmt.Errorf("%w: %s", errVMInputRejected, output.String())
		}
	}
}

var errModuleDownloadNotStarted = errors.New("the module download did not start")

// moduleChecksumDatabase is the checksum database the download verifies against (GOSUMDB=sum.golang.org).
var moduleChecksumDatabase = "https://sum.golang.org/latest"

const (
	moduleSourceProbeTimeout = 15 * time.Second
	// moduleDownloadAttempts bounds the downloads of one preparation: the first and one retry (#871).
	moduleDownloadAttempts = 2
)

// moduleSourceClient probes the module sources with its own timeout, unaffected by changes to http.DefaultClient (#871).
var moduleSourceClient = &http.Client{Timeout: moduleSourceProbeTimeout}

// probeModuleSources asks the proxy and the checksum database for a fixed, candidate-independent URL. An error means
// the worker could not reach one of them: the environment's failure. Any answer below 500 means they are up.
func probeModuleSources(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, moduleSourceProbeTimeout)
	defer cancel()
	for _, url := range []string{strings.TrimSuffix(goModuleProxy, "/") + "/", moduleChecksumDatabase} {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		response, err := moduleSourceClient.Do(request)
		if err != nil {
			return fmt.Errorf("the module source %s is unreachable: %w", url, err)
		}
		response.Body.Close()
		if response.StatusCode >= http.StatusInternalServerError {
			return fmt.Errorf("the module source %s answered %s", url, response.Status)
		}
	}
	return nil
}

// goModVersionPattern is the syntax go.mod accepts for its go directive (golang.org/x/mod/modfile.GoVersionRE).
// go/version.IsValid is looser: it accepts toolchain suffixes such as 1.22-custom.
var goModVersionPattern = regexp.MustCompile(`^([1-9][0-9]*)\.(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*))?([a-z]+[0-9]+)?$`)

// checkGoMod rejects, before anything is downloaded, a go directive that is not a Go version and replace directives
// that point at local paths, which would make the download read host files. A valid directive newer than the image's
// Go or the worker's own go is the environment's limit and reported unavailable.
func checkGoMod(goMod, imageGo, hostGo string) error {
	required := goDirective(goMod)
	if required != "" && !goModVersionPattern.MatchString(required) {
		return fmt.Errorf("%w: go.mod's go directive %q is not a Go version", errVMInputRejected, required)
	}
	if required != "" && version.Compare("go"+required, imageGo) > 0 {
		return fmt.Errorf("%w: the candidate needs go %s and the image has %s", errVerificationVMUnavailable, required, imageGo)
	}
	// The host's go reads the go.mod to download modules; an older one refuses it, which is this machine's limit.
	if required != "" && version.Compare("go"+required, hostGo) > 0 {
		return fmt.Errorf("%w: the candidate needs go %s and the worker's go is %s", errVerificationVMUnavailable, required, hostGo)
	}
	inReplaceBlock := false
	for _, line := range strings.Split(goMod, "\n") {
		line, _, _ = strings.Cut(line, "//")
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
			continue
		case fields[0] == "replace" && len(fields) == 2 && fields[1] == "(":
			inReplaceBlock = true
			continue
		case inReplaceBlock && fields[0] == ")":
			inReplaceBlock = false
			continue
		case !inReplaceBlock && fields[0] != "replace":
			continue
		}
		_, target, found := strings.Cut(line, "=>")
		if targetFields := strings.Fields(target); found && len(targetFields) > 0 && localModulePath(targetFields[0]) {
			return fmt.Errorf("%w: go.mod replaces a module with the local path %q", errVMInputRejected, targetFields[0])
		}
	}
	return nil
}

// localModulePath follows Go's rule: a replacement is a directory when it is absolute or starts with ./ or ../.
func localModulePath(path string) bool {
	path = strings.Trim(path, "\"`")
	return filepath.IsAbs(path) || path == "." || path == ".." || strings.HasPrefix(path, "./") ||
		strings.HasPrefix(path, "../") || strings.HasPrefix(path, ".\\") || strings.HasPrefix(path, "..\\")
}

// hostGoVersion is the version of the worker's own go, which downloads the modules.
func hostGoVersion(ctx context.Context, goBinary string) (string, error) {
	command := exec.CommandContext(ctx, goBinary, "env", "GOVERSION")
	command.Env = []string{"PATH=" + filepath.Dir(goBinary) + ":/usr/bin:/bin", "HOME=/var/empty", "GOENV=off",
		"GOTOOLCHAIN=local", "GOWORK=off"}
	output, err := command.Output()
	hostGo := strings.TrimSpace(string(output))
	if err != nil || !strings.HasPrefix(hostGo, "go") {
		return "", fmt.Errorf("read the worker's go version: %v: %s", err, hostGo)
	}
	return hostGo, nil
}

// goModuleDownloadEnvironment is the whole environment of the host-side module download; nothing is inherited.
// HOME is /var/empty, which nobody can write: Go keeps only its configuration and telemetry there, and its telemetry
// child process would otherwise outlive the download and write into the run's directory after cleanup.
func goModuleDownloadEnvironment(directory, goBinary, cache string) ([]string, error) {
	temporary := filepath.Join(directory, "download-tmp")
	if err := os.Mkdir(temporary, 0o700); err != nil {
		return nil, err
	}
	return []string{
		"PATH=" + filepath.Dir(goBinary) + ":/usr/bin:/bin", "HOME=/var/empty", "TMPDIR=" + temporary,
		"GOMODCACHE=" + cache, "GOCACHE=" + filepath.Join(temporary, "gocache"), "GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off",
		"GOFLAGS=-mod=mod -modcacherw", "GOPROXY=" + goModuleProxy, "GOSUMDB=sum.golang.org",
		"GONOSUMDB=", "GONOSUMCHECK=", "GOPRIVATE=", "GONOPROXY=", "GOINSECURE=", "GOVCS=*:off",
		"GOAUTH=off", "NETRC=/dev/null", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	}, nil
}

// runWithSizeCap runs a process built by owner.command and stops it when directory grows past limit.
// ponytail: the size is polled every vmPollInterval, so the cache can overshoot the limit by one interval of download
// throughput, at most one module zip (the proxy's 500 MB module limit). Enforce it exactly with a size-limited volume
// (a fixed-size disk image mounted for the cache) if that ever matters.
func runWithSizeCap(owner *worktreeOwner, command *exec.Cmd, directory string, limit int64) error {
	sweep, err := owner.start(command)
	if err != nil {
		return fmt.Errorf("%w: %v", errModuleDownloadNotStarted, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	ticker := time.NewTicker(vmPollInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-exited:
			// Sweep first so nothing left in the group writes after the final measurement (#969).
			sweep()
			if directorySize(directory) > limit {
				return fmt.Errorf("%w: its Go modules exceed %d MiB", errVMInputRejected, limit>>20)
			}
			return err
		case <-ticker.C:
			if directorySize(directory) > limit {
				_ = command.Cancel()
				<-exited
				sweep()
				return fmt.Errorf("%w: its Go modules exceed %d MiB", errVMInputRejected, limit>>20)
			}
		}
	}
}

// directorySize is the total size of the regular files under root; unreadable entries count as nothing.
func directorySize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func goDirective(goMod string) string {
	for _, line := range strings.Split(goMod, "\n") {
		line, _, _ = strings.Cut(line, "//")
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "go" {
			return strings.Join(fields[1:], " ")
		}
	}
	return ""
}

// npmCache is the project's offline npm cache the worker prepared for the agent, if any.
func npmCache(agentEnvironment []string) string {
	for _, entry := range agentEnvironment {
		if cache, found := strings.CutPrefix(entry, "npm_config_cache="); found {
			return cache
		}
	}
	return ""
}
