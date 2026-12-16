# --- install the binary -----------------------------------------------------
case "$(uname -m)" in
aarch64 | arm64) ARCH=arm64 ;;
armv7l) ARCH=armv7 ;;
x86_64) ARCH=amd64 ;;
*) die "unsupported architecture: $(uname -m)" ;;
esac

SRC=""
if [ -n "$BINARY" ]; then
	SRC="$BINARY"
elif [ -x ./server-bridge ]; then
	SRC=./server-bridge
elif [ -x "$(dirname "$0")/server-bridge" ]; then
	SRC="$(dirname "$0")/server-bridge"
else
	SRC="$(mktemp)"
	log "downloading server-bridge ($ARCH)"
	run curl -fsSL "$RELEASE_BASE/server-bridge-linux-$ARCH" -o "$SRC"
fi
[ "$DRY" = 1 ] || [ -f "$SRC" ] || die "binary not found: $SRC"
log "installing server-bridge to /usr/local/bin"
# `install` fails when source and destination are the same file (previous run
# already put the binary there).
[ "$SRC" -ef /usr/local/bin/server-bridge ] || run install -m 0755 "$SRC" /usr/local/bin/server-bridge
