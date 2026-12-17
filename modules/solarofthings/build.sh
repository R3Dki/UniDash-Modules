#!/bin/sh
# Builds the program into bin/ for each machine run picks it for. Needs Rust (cargo). linux-amd64 always; linux-arm64
# and linux-arm (Raspberry Pis) when cargo-zigbuild (with zig) or cross is installed, or their rustup targets and
# linkers are: rustup target add aarch64-unknown-linux-gnu armv7-unknown-linux-gnueabihf.
set -e
cd "$(dirname "$0")/collector"
mkdir -p ../bin
build() { # target, name
	if command -v cargo-zigbuild >/dev/null; then cargo zigbuild --release --target "$1"
	elif command -v cross >/dev/null; then cross build --release --target "$1"
	else cargo build --release --target "$1"; fi
	cp "target/$1/release/solarofthings" "../bin/$2"
}
build x86_64-unknown-linux-gnu linux-amd64
for t in "aarch64-unknown-linux-gnu linux-arm64" "armv7-unknown-linux-gnueabihf linux-arm"; do
	set -- $t
	if command -v cargo-zigbuild >/dev/null || command -v cross >/dev/null || rustup target list --installed | grep -qx "$1"; then
		build "$1" "$2"
	else
		echo "skipping $2: no cross build tools (see the top of build.sh)" >&2
	fi
done
