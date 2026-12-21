#!/bin/sh
# Do not send the checkout, the NAS contents or any credentials to the builder.
set -eu
cd "$(dirname "$0")/../.."
image=${1:-orbit-nas:local}
arch=${2:-$(go env GOARCH)}
case "$arch" in arm64|amd64) ;; *) echo "expected amd64 or arm64" >&2; exit 2;; esac
context=$(mktemp -d)
trap 'rm -f "$context/localgit" "$context/Dockerfile" "$context/orbit-nas"; rmdir "$context"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -mod=readonly -trimpath -buildvcs=false -o "$context/localgit" .
cp deploy/nas/Dockerfile deploy/nas/orbit-nas "$context/"
docker build --platform "linux/$arch" -t "$image" "$context"
