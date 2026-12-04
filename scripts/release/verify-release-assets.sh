#!/bin/sh
set -eu

VERSION="${1:?version is required}"
COMMIT="${2:?commit is required}"
TAG="${3:?tag is required}"
DIST="${4:-dist}"

fail() {
  echo "release verification failed: $*" >&2
  exit 1
}

verify_checksum() {
  file="$1"
  checksum_file="${file}.sha256"
  [ -f "$file" ] || fail "missing asset $file"
  [ -f "$checksum_file" ] || fail "missing checksum $checksum_file"
  expected="$(awk 'NR == 1 { print $1 }' "$checksum_file")"
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$file" | awk '{ print $1 }')"
  else
    actual="$(shasum -a 256 "$file" | awk '{ print $1 }')"
  fi
  [ "$actual" = "$expected" ] || fail "checksum mismatch for $file"
}

verify_binary() {
  binary="$1"
  expected_arch="$2"
  [ -x "$binary" ] || fail "missing executable $binary"
  python3 - "$binary" "$expected_arch" <<'PY' || fail "$binary architecture mismatch"
import struct
import sys

path, expected = sys.argv[1:]
with open(path, "rb") as handle:
    header = handle.read(20)
if len(header) < 20 or header[:4] != b"\x7fELF":
    raise SystemExit(f"{path} is not an ELF binary")
byte_order = "<" if header[5] == 1 else ">" if header[5] == 2 else None
if byte_order is None:
    raise SystemExit(f"{path} has an unknown ELF byte order")
machine = struct.unpack(byte_order + "H", header[18:20])[0]
machines = {"amd64": 62, "arm64": 183}
if machine != machines[expected]:
    raise SystemExit(f"{path} e_machine={machine}, want {machines[expected]} ({expected})")
PY
  metadata="$(go version -m "$binary" 2>&1)" || fail "cannot inspect $binary"
  printf '%s\n' "$metadata" | grep -F "vcs.revision=$COMMIT" >/dev/null || fail "$binary revision is not $COMMIT"
  printf '%s\n' "$metadata" | grep -F "vcs.modified=false" >/dev/null || fail "$binary has vcs.modified=true or missing vcs metadata"
  provenance="$("$binary" version --json 2>&1)" || fail "cannot execute $binary to inspect embedded provenance (configure binfmt/QEMU for cross-architecture assets)"
  python3 -c '
import json, sys
payload = json.loads(sys.argv[1])
expected = {
    "version": sys.argv[2],
    "commit": sys.argv[3],
    "tag": sys.argv[4],
    "tag_commit": sys.argv[3],
    "source_commit": sys.argv[3],
    "dirty": "false",
}
for key, value in expected.items():
    if payload.get(key) != value:
        raise SystemExit(f"{key}={payload.get(key)!r}, want {value!r}")
' "$provenance" "$VERSION" "$COMMIT" "$TAG" || fail "$binary embedded provenance mismatch"
}

for asset in \
  "$DIST/msf-lite-linux-amd64.tar.gz" \
  "$DIST/msf-lite-linux-arm64.tar.gz" \
  "$DIST/unraid/msf-lite-$VERSION-x86_64-1.txz" \
  "$DIST/unraid/msf-lite.plg"; do
  verify_checksum "$asset"
done

manifest="$DIST/unraid/msf-lite.plg"
package="$DIST/unraid/msf-lite-$VERSION-x86_64-1.txz"
if command -v sha256sum >/dev/null 2>&1; then
  package_digest="$(sha256sum "$package" | awk '{ print $1 }')"
else
  package_digest="$(shasum -a 256 "$package" | awk '{ print $1 }')"
fi
grep -F "<!ENTITY version \"$VERSION\">" "$manifest" >/dev/null || fail "Unraid manifest version mismatch"
grep -F "<!ENTITY releaseTag \"$TAG\">" "$manifest" >/dev/null || fail "Unraid manifest release tag mismatch"
grep -F "<!ENTITY packageSHA256 \"$package_digest\">" "$manifest" >/dev/null || fail "Unraid manifest package digest mismatch"
grep -F 'pluginURL="https://github.com/&githubRepo;/releases/latest/download/msf-lite.plg"' "$manifest" >/dev/null || fail "Unraid manifest update URL is not the latest stable release"
grep -F "### msf-lite $VERSION" "$manifest" >/dev/null || fail "Unraid manifest changelog heading mismatch"
if grep -q '__[A-Z][A-Z_]*__' "$manifest"; then
  fail "Unraid manifest contains an unresolved template placeholder"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

mkdir -p "$tmp/linux-amd64" "$tmp/linux-arm64" "$tmp/unraid"
tar -xzf "$DIST/msf-lite-linux-amd64.tar.gz" -C "$tmp/linux-amd64"
tar -xzf "$DIST/msf-lite-linux-arm64.tar.gz" -C "$tmp/linux-arm64"
tar -xJf "$DIST/unraid/msf-lite-$VERSION-x86_64-1.txz" -C "$tmp/unraid"

verify_binary "$tmp/linux-amd64/msf-lite-$VERSION-linux-amd64/msf" amd64
verify_binary "$tmp/linux-arm64/msf-lite-$VERSION-linux-arm64/msf" arm64
verify_binary "$tmp/unraid/usr/local/emhttp/plugins/msf/bin/msf" amd64

echo "release assets verified for $TAG ($COMMIT)"
