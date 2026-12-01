#!/bin/sh
# Builds the collector into bin/ for each machine run picks it for: linux-amd64, linux-arm64, and linux-arm for
# ARMv6 and up (older Raspberry Pis too). Needs Go.
set -e
cd "$(dirname "$0")/collector"
for arch in amd64 arm64 arm; do
	GOOS=linux GOARCH=$arch GOARM=6 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w" -o "../bin/linux-$arch" .
done
