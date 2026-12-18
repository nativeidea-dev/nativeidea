#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
asset_dir=internal/remoteserver/bundle/assets
mkdir -p "$asset_dir"
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT HUP INT TERM

for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64; do
	goos=${target%/*}
	goarch=${target#*/}
	CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build \
		-trimpath -ldflags='-s -w' \
		-o "$tmp_dir/nativeidea-server" \
		./cmd/nativeidea-server
	gzip -n -c "$tmp_dir/nativeidea-server" > "$asset_dir/nativeidea-server-$goos-$goarch.gz"
	rm -f "$asset_dir/nativeidea-server-$goos-$goarch"
done
