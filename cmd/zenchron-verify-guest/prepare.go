//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// prepareScript runs in the official Ubuntu root (/dev/vda, read-only squashfs) and writes the base image to
// /dev/vdc from it and the Go and Node.js tarballs, which arrive inside a tar archive on /dev/vdb. Nothing is
// downloaded.
const prepareScript = `set -eu
mkfs.ext4 -q -F -L zenchron-verify /dev/vdc
mount /dev/vdc /mnt
tar -C / --one-file-system -cf - . | tar -C /mnt -xpf -
tar -xOf /dev/vdb "$GO" | tar -C /mnt/usr/local -xzf -
tar -xOf /dev/vdb "$NODE" | tar -C /mnt/usr/local -xJf -
mv /mnt/usr/local/node-v*-linux-arm64 /mnt/usr/local/node
mount -t proc proc /mnt/proc
mount --bind /dev /mnt/dev
chroot /mnt useradd --uid 1000 --user-group --create-home --shell /bin/bash verify
mkdir -p /mnt/work
chroot /mnt /usr/local/go/bin/go version
chroot /mnt /usr/local/node/bin/node --version
umount /mnt/dev /mnt/proc
umount /mnt
`

func prepare(encoder *json.Encoder) error {
	const source = "/src"
	if err := os.MkdirAll(source, 0o755); err != nil {
		return err
	}
	if err := syscall.Mount("/dev/vda", source, "squashfs", syscall.MS_RDONLY, ""); err != nil {
		return fmt.Errorf("mount the Ubuntu root: %w", err)
	}
	for _, mount := range []struct{ source, target, kind string }{
		{"devtmpfs", "/dev", "devtmpfs"}, {"proc", "/proc", "proc"}, {"tmpfs", "/tmp", "tmpfs"},
	} {
		if err := syscall.Mount(mount.source, source+mount.target, mount.kind, 0, ""); err != nil {
			return fmt.Errorf("mount %s in the Ubuntu root: %w", mount.target, err)
		}
	}
	output := &tail{}
	command := exec.Command("/bin/sh", "-c", prepareScript)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8"}
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return err
	}
	for _, field := range strings.Fields(string(cmdline)) {
		if name, found := strings.CutPrefix(field, "zenchron.go="); found {
			command.Env = append(command.Env, "GO="+name)
		}
		if name, found := strings.CutPrefix(field, "zenchron.node="); found {
			command.Env = append(command.Env, "NODE="+name)
		}
		if seconds, found := strings.CutPrefix(field, "zenchron.time="); found {
			if err := setClock(seconds); err != nil {
				return err
			}
		}
	}
	command.Dir = "/"
	command.SysProcAttr = &syscall.SysProcAttr{Chroot: source}
	command.Stdout, command.Stderr = output, output
	err = command.Run()
	exit := 0
	if err != nil {
		exit = 1
	}
	return encoder.Encode(result{Exit: exit, Output: output.String(), Done: err == nil})
}

// setClock sets the guest clock from the host's, given in Unix seconds: the guest has no clock of its own the
// tools can trust, and files would otherwise be dated in the future.
func setClock(seconds string) error {
	value, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil {
		return fmt.Errorf("parse the clock: %w", err)
	}
	clock := syscall.NsecToTimeval(time.Unix(value, 0).UnixNano())
	return syscall.Settimeofday(&clock)
}
