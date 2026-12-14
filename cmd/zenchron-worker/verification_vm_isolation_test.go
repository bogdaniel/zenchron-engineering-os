package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bogdaniel/zenchron-engineering-os/internal/workerapi"
)

// vmProbeTest runs inside the guest as a verification command. %[1]d is a port the host already listens on at
// 127.0.0.1 and ::1, %[2]q a host LAN address with a listener, and %[3]q the run's identity, which only this run's
// candidate holds. Two guests run it at once on the same port: each must reach only its own server.
const vmProbeTest = `package probe

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

const hostPort, hostLAN, identity = "%[1]d", %[2]q, %[3]q

func TestProbe(t *testing.T) {
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Name != "lo" {
		t.Errorf("interfaces = %%v, %%v; want only lo", interfaces, err)
	}
	var servers []*http.Server
	for _, host := range []string{"127.0.0.1", "::1"} {
		address := net.JoinHostPort(host, hostPort)
		listener, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatalf("listen on %%s, which the host and the other guest also use: %%v", address, err)
		}
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, identity) })}
		go server.Serve(listener)
		servers = append(servers, server)
	}
	// Both guests hold the port at the same time before either checks its answer.
	time.Sleep(3 * time.Second)
	for _, host := range []string{"127.0.0.1", "::1"} {
		response, err := http.Get("http://" + net.JoinHostPort(host, hostPort))
		if err != nil {
			t.Fatalf("own server on %%s: %%v", host, err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if string(body) != identity {
			t.Errorf("%%s:%%s answered %%q, want this run's %%q", host, hostPort, body, identity)
		}
	}
	for _, server := range servers {
		server.Close()
	}
	for _, address := range []string{hostLAN, "1.1.1.1:443", "[2606:4700:4700::1111]:443", "8.8.8.8:53"} {
		if connection, err := net.DialTimeout("tcp", address, 2*time.Second); err == nil {
			connection.Close()
			t.Errorf("reached %%s", address)
		}
	}
	if addresses, err := net.LookupHost("example.com"); err == nil {
		t.Errorf("resolved example.com to %%v", addresses)
	}
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "SSH_AUTH_SOCK=") || strings.Contains(entry, "/Users/") {
			t.Errorf("host environment leaked: %%s", entry)
		}
	}
	for _, path := range []string{"/Users", "/dev/vda", "/dev/vdb", "/dev/hvc0", "/dev/hvc1", "/var/run/docker.sock"} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%%s exists in the guest", path)
		}
	}
	// #868: the guest's .git is the candidate's alone: no remotes, hooks or other branches, and not writable.
	if config, err := os.ReadFile(".git/config"); err != nil || strings.Contains(string(config), "[remote") {
		t.Errorf(".git/config = %%q, %%v; want the default configuration without remotes", config, err)
	}
	if branches, err := os.ReadDir(".git/refs/heads"); err != nil || len(branches) != 1 || branches[0].Name() != "candidate" {
		t.Errorf(".git branches = %%v, %%v; want only candidate", branches, err)
	}
	if _, err := os.Lstat(".git/hooks"); err == nil {
		t.Error(".git/hooks exists in the guest")
	}
	if err := os.WriteFile(".git/written", nil, 0o600); err == nil {
		t.Error("the candidate's .git is writable in the guest")
	}
	mounts, _ := os.ReadFile("/proc/mounts")
	for _, kind := range []string{"virtiofs", " 9p ", "nfs", "fuse", "cifs", "smb"} {
		if strings.Contains(string(mounts), kind) {
			t.Errorf("a host share is mounted (%%s):\n%%s", kind, mounts)
		}
	}
	partitions, _ := os.ReadFile("/proc/partitions")
	for _, line := range strings.Split(string(partitions), "\n")[1:] {
		if fields := strings.Fields(line); len(fields) == 4 && fields[3] != "vda" && fields[3] != "vdb" {
			t.Errorf("unexpected disk %%s", fields[3])
		}
	}
	if os.Getuid() != 1000 || os.Getenv("HOME") != "/home/verify" {
		t.Errorf("uid %%d, HOME %%s", os.Getuid(), os.Getenv("HOME"))
	}
	if content, err := os.ReadFile("candidate.txt"); err != nil || string(content) != "committed "+identity+"\n" {
		t.Errorf("candidate.txt = %%q, %%v; want the committed candidate", content, err)
	}
	if runtime.NumCPU() != 2 {
		t.Errorf("NumCPU = %%d, want 2", runtime.NumCPU())
	}
	meminfo, _ := os.ReadFile("/proc/meminfo")
	var totalKiB int
	if _, err := fmt.Sscanf(string(meminfo), "MemTotal: %%d kB", &totalKiB); err != nil || totalKiB > 2<<20 {
		t.Errorf("MemTotal %%d KiB, %%v; want at most the configured 2 GiB", totalKiB, err)
	}
}
`

// vmDiskProbeTest is the guest's disk bound; it builds only on Linux, so the host control run skips it.
const vmDiskProbeTest = `package probe

import (
	"os"
	"syscall"
	"testing"
)

func TestDiskIsBounded(t *testing.T) {
	var info syscall.Statfs_t
	if err := syscall.Statfs("/tmp", &info); err != nil || info.Blocks*uint64(info.Bsize) > 4<<30 {
		t.Errorf("disk is %d bytes, %v; want at most 4 GiB", info.Blocks*uint64(info.Bsize), err)
	}
	file, err := os.Create("/tmp/fill")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove("/tmp/fill")
	defer file.Close()
	if err := syscall.Fallocate(int(file.Fd()), 0, 0, 8<<30); err != syscall.ENOSPC {
		t.Errorf("allocating 8 GiB on the run disk = %v, want ENOSPC", err)
	}
}
`

// hostListener accepts on address and counts connections until the test ends.
func hostListener(t *testing.T, network, address string) (net.Listener, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen(network, address)
	if err != nil {
		t.Fatal(err)
	}
	return listener, countConnections(t, listener)
}

func countConnections(t *testing.T, listener net.Listener) *atomic.Int32 {
	t.Helper()
	t.Cleanup(func() { listener.Close() })
	accepted := &atomic.Int32{}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			connection.Close()
		}
	}()
	return accepted
}

// hostLoopbackListeners listens on one port on both 127.0.0.1 and ::1. The port is free on IPv4 when chosen, but
// another process may hold the same number on ::1, so a taken pair is released and another tried.
func hostLoopbackListeners(t *testing.T) (int, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	for attempt := 0; attempt < 20; attempt++ {
		ipv4, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ipv4.Addr().(*net.TCPAddr).Port
		ipv6, err := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", port))
		if err != nil {
			ipv4.Close()
			continue
		}
		return port, countConnections(t, ipv4), countConnections(t, ipv6)
	}
	t.Fatal("no port was free on both 127.0.0.1 and ::1")
	return 0, nil, nil
}

// hostLANAddress is a non-loopback IPv4 address of this Mac, which the guest must not reach.
func hostLANAddress(t *testing.T) string {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && !network.IP.IsLoopback() && !network.IP.IsLinkLocalUnicast() {
			return network.IP.String()
		}
	}
	t.Skip("this Mac has no LAN IPv4 address")
	return ""
}

// treeDigest hashes every file name, mode and content under root.
func treeDigest(t *testing.T, root string) string {
	t.Helper()
	digest := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(digest, "%s %v\n", path, info.Mode())
		if entry.Type().IsRegular() {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			digest.Write(content)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func TestVerificationVMIsolatesConcurrentRunsFromTheHostAndEachOther(t *testing.T) {
	requireVerificationVM(t)
	port, loopbackAccepted, loopback6Accepted := hostLoopbackListeners(t)
	lan, lanAccepted := hostListener(t, "tcp", net.JoinHostPort(hostLANAddress(t), "0"))
	runs := map[string]*vmFixture{}
	gitDigests := map[string]string{}
	for identity, runID := range map[string]string{"run-a": verificationRunID, "run-b": verificationOtherRunID} {
		fixture := newVMFixture(t, runID, map[string]string{
			"go.mod": "module probe\n\ngo 1.22\n", "candidate.txt": "committed " + identity + "\n",
			"probe_test.go": fmt.Sprintf(vmProbeTest, port, lan.Addr().String(), identity), "disk_linux_test.go": vmDiskProbeTest})
		// The worktree holds an uncommitted change; verification must see the commit, not this.
		if err := os.WriteFile(filepath.Join(fixture.checkout, "candidate.txt"), []byte("uncommitted\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runs[identity] = fixture
		gitDigests[identity] = treeDigest(t, filepath.Join(fixture.checkout, ".git"))
	}
	var group sync.WaitGroup
	statuses, errs := map[string]string{}, map[string]error{}
	var mutex sync.Mutex
	started := time.Now()
	for identity, fixture := range runs {
		group.Add(1)
		go func() {
			defer group.Done()
			status, err := fixture.verify(context.Background(), 5*time.Minute, []string{"go", "test", "-count=1", "-v", "."})
			mutex.Lock()
			statuses[identity], errs[identity] = status, err
			mutex.Unlock()
		}()
	}
	group.Wait()
	t.Logf("two concurrent guests verified in %s", time.Since(started))
	for identity, fixture := range runs {
		if errs[identity] != nil || statuses[identity] != workerapi.VerificationPassed {
			t.Errorf("%s: verification = %q, %v:\n%s", identity, statuses[identity], errs[identity], strings.Join(fixture.events, "\n"))
		}
		if digest := treeDigest(t, filepath.Join(fixture.checkout, ".git")); digest != gitDigests[identity] {
			t.Errorf("%s: the trusted Git directory changed", identity)
		}
		fixture.requireGuestGone(t)
	}
	// The same probe on the host fails: there the port is taken and the network is the host's.
	control := exec.Command("go", "test", "-count=1", ".")
	control.Dir = runs["run-a"].checkout
	if output, err := control.CombinedOutput(); err == nil || !strings.Contains(string(output), "which the host and the other guest also use") {
		t.Fatalf("the probe passed on the host, so it proves nothing: %v\n%s", err, output)
	}
	if loopbackAccepted.Load()+loopback6Accepted.Load()+lanAccepted.Load() != 0 {
		t.Fatalf("a guest reached the host: loopback %d, ::1 %d, LAN %d", loopbackAccepted.Load(), loopback6Accepted.Load(), lanAccepted.Load())
	}
}
