#!/bin/sh
# Builds the verification VM base image (docs/architecture/verification-vm.md) from pinned, checksummed official
# downloads: the Ubuntu 24.04 arm64 cloud kernel and root filesystem, Go and Node.js for linux-arm64. The image is
# assembled inside a vfkit guest with no network device (only disks and serial ports below); the result is read-only
# and versioned. An existing version is never rebuilt: change anything, including the guest init, and raise VERSION.
# Usage, from the repository root: scripts/build-verification-image.sh <images directory>
set -eu

VERSION=4
DISK_SIZE=4g
IMAGES=${1:?usage: scripts/build-verification-image.sh <images directory>}
DOWNLOADS=$IMAGES/downloads
IMAGE=$IMAGES/zenchron-verify-$VERSION
UBUNTU=https://cloud-images.ubuntu.com/releases/noble/release-20261017
KERNEL=ubuntu-24.04-server-cloudimg-arm64-vmlinuz-generic
ROOT=ubuntu-24.04-server-cloudimg-arm64.squashfs
GO_VERSION=go1.27.4
GO=$GO_VERSION.linux-arm64.tar.gz
NODE=node-v24.15.0-linux-arm64.tar.xz

VFKIT_VERSION=v0.6.4
if ! vfkit --version | grep -qx "vfkit version: $VFKIT_VERSION"; then
	echo "vfkit $VFKIT_VERSION is required, found: $(vfkit --version 2>&1)" >&2
	exit 1
fi
if [ -e "$IMAGE" ]; then
	echo "$IMAGE exists; images are immutable, raise VERSION for a new one" >&2
	exit 1
fi
mkdir -p "$DOWNLOADS"
fetch() {
	[ -f "$DOWNLOADS/$2" ] || curl -fsSL -o "$DOWNLOADS/$2" "$1"
}
fetch "$UBUNTU/unpacked/$KERNEL" "$KERNEL"
fetch "$UBUNTU/$ROOT" "$ROOT"
fetch "https://go.dev/dl/$GO" "$GO"
fetch "https://nodejs.org/dist/v24.15.0/$NODE" "$NODE"
(cd "$DOWNLOADS" && shasum -a 256 -c - <<EOF
353bab8eeaad9caf931dd85fd7a7bf8800d2669d759c0369ffaba7abc03a7aff  $KERNEL
04aa61036e4da8d35f23435ceaaa15de4e2cf313057a382818c8718b1e1e2b00  $ROOT
3392582988a273a87ab5043ee1b2c9c17a2c3c00580bf9326c47a2e0aaaeac92  $GO
f3d5a797b5d210ce8e2cb265544c8e482eaedcb8aa409a8b46da7e8595d0dda0  $NODE
EOF
)

BUILD=$IMAGE.building
command rm -rf "$BUILD"
mkdir -p "$BUILD/initrd"
gunzip -c "$DOWNLOADS/$KERNEL" > "$BUILD/Image"
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o "$BUILD/initrd/init" ./cmd/zenchron-verify-guest
(cd "$BUILD/initrd" && echo init | cpio -o -H newc > ../initrd.cpio)
command rm -rf "$BUILD/initrd"
# Virtualization.framework wants disks in whole 512-byte sectors; a tar archive of the two tarballs is one.
(cd "$DOWNLOADS" && tar --format ustar --no-mac-metadata -cf "$BUILD/toolchains.tar" "$GO" "$NODE")
mkfile -n "$DISK_SIZE" "$BUILD/root.img"
vfkit --cpus 2 --memory 2048 --kernel "$BUILD/Image" --initrd "$BUILD/initrd.cpio" \
	--kernel-cmdline "console=hvc0 quiet zenchron.mode=prepare zenchron.go=$GO zenchron.node=$NODE zenchron.time=$(date +%s)" \
	--device "virtio-blk,path=$DOWNLOADS/$ROOT,readonly" \
	--device "virtio-blk,path=$BUILD/toolchains.tar,readonly" \
	--device "virtio-blk,path=$BUILD/root.img" \
	--device "virtio-serial,logFilePath=$BUILD/console.log" \
	--device "virtio-serial,logFilePath=$BUILD/prepare.log"
if ! grep -q '"done":true' "$BUILD/prepare.log"; then
	cat "$BUILD/prepare.log" >&2
	exit 1
fi
echo "$GO_VERSION" > "$BUILD/go-version"
# The worker checks a candidate's engines.node against this (#870).
echo "${NODE#node-}" | cut -d- -f1 > "$BUILD/node-version"
{
	echo "zenchron-verify-$VERSION built $(date -u +%Y-%m-%dT%H:%M:%SZ) by $(vfkit --version)"
	echo "guest init built by $(go version)"
	echo "guest init from commit $(git rev-parse HEAD)$(git diff --quiet HEAD -- cmd/zenchron-verify-guest || echo ' with uncommitted changes')"
	echo "sources:"
	(cd "$DOWNLOADS" && shasum -a 256 "$KERNEL" "$ROOT" "$GO" "$NODE")
	echo "outputs:"
	(cd "$BUILD" && shasum -a 256 Image initrd.cpio root.img)
} > "$BUILD/provenance.txt"
command rm -f "$BUILD/console.log" "$BUILD/toolchains.tar"
chmod a-w "$BUILD"/*
mv "$BUILD" "$IMAGE"
cat "$IMAGE/provenance.txt"
