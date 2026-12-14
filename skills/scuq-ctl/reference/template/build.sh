#!/usr/bin/env bash
# Checks, tests, and builds the ctl binary for linux/amd64 and
# linux/arm64. The result is dist/NAME-linux-ARCH and dist/SHA256SUMS,
# the files that the command update downloads.
#
# Usage: bash build.sh [VERSION]
set -euo pipefail
cd "$(dirname "$0")"

name=examplectl
version="${1:-dev}"

unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
	echo "gofmt: these files are not formatted:" "$unformatted" >&2
	exit 1
fi
go vet ./...
go test ./...

rm -rf dist
mkdir dist
for arch in amd64 arm64; do
	out="dist/${name}-linux-${arch}"
	# GOAMD64=v1: a binary for a newer level does not start on an older
	# processor, and the command update then cannot replace it.
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOAMD64=v1 \
		go build -trimpath -ldflags "-s -w -X main.version=${version}" -o "$out" "./cmd/${name}"
	if ! go version -m "$out" | grep -q 'CGO_ENABLED=0'; then
		echo "$out is not a static binary" >&2
		exit 1
	fi
done
(cd dist && sha256sum "${name}"-linux-* > SHA256SUMS)

native="dist/${name}-linux-$(go env GOARCH)"
if [ "$("$native" version)" != "$version" ]; then
	echo "$native version does not print $version" >&2
	exit 1
fi
echo "built ${name} ${version}:"
cat dist/SHA256SUMS
