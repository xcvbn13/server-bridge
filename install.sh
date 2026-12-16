#!/usr/bin/env bash
# Server Bridge one-shot installer for Raspberry Pi OS and other Debian-based Linux.
#
# Detects desktop mode, installs capture/VNC dependencies, enrolls device, and
# installs agent as systemd service. After this Pi only needs dashboard access.
#
# Usage:
#   sudo ./install.sh --server https://bridge.example.com --token <JOIN_TOKEN>
#   sudo ./install.sh --uninstall
#
# Options:
#   --server URL      dashboard URL
#   --token TOKEN     join token from dashboard
#   --mode MODE       auto (default) | hybrid | wayland | x11 | dummy | none
#   --uninstall       remove agent, services, packages, and files installer added
#   --binary PATH     use local server-bridge binary instead of downloading
#   --dry-run         print what would happen, change nothing
set -euo pipefail

SERVER="${BRIDGE_SERVER:-}"
TOKEN="${BRIDGE_TOKEN:-}"
MODE="auto"
BINARY=""
DRY=0
UNINSTALL=0
RELEASE_BASE="${RELEASE_BASE:-}"
CONFIG=/etc/server-bridge/agent.json
STATE=/etc/server-bridge/installed.txt
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
MODULE_DIR="$SCRIPT_DIR/installer"
MODULE_TMP=""

# Parse only server URL before loading modules. Needed when script arrives via
# `curl URL | sudo bash`, where local module files do not exist yet.
for arg in "$@"; do
	if [ "${prev_arg:-}" = --server ]; then SERVER="$arg"; fi
	prev_arg="$arg"
done

# `curl URL | sudo bash` has no installer directory. Fetch micro-files from
# same server before sourcing them; local execution keeps using repository files.
if [ ! -f "$MODULE_DIR/common.sh" ]; then
	INSTALL_BASE_URL="${INSTALL_BASE_URL:-$SERVER}"
	[ -n "$INSTALL_BASE_URL" ] || { echo "--server is required when installer is piped" >&2; exit 2; }
	MODULE_TMP=$(mktemp -d)
	trap 'rm -rf "$MODULE_TMP"' EXIT
	MODULE_DIR="$MODULE_TMP/installer"
	mkdir -p "$MODULE_DIR"
	curl -fsSL "${INSTALL_BASE_URL%/}/installer/common.sh" -o "$MODULE_DIR/common.sh"
fi

. "$MODULE_DIR/common.sh"

if [ -n "$MODULE_TMP" ]; then
	for module in detect binary packages modes agent; do
		curl -fsSL "${INSTALL_BASE_URL%/}/installer/$module.sh" -o "$MODULE_DIR/$module.sh"
	done
fi

if [ "$DRY" = 0 ] && [ "$(id -u)" -ne 0 ]; then
	die "run as root (sudo $0 ...)"
fi

if [ "$UNINSTALL" = 1 ]; then
	uninstall
	exit 0
fi

if [ ! -f "$CONFIG" ] && { [ -z "$SERVER" ] || [ -z "$TOKEN" ]; }; then
	die "--server and --token are required for first install"
fi

if [ -z "$RELEASE_BASE" ] && [ -n "$SERVER" ]; then
	RELEASE_BASE="${SERVER%/}/download"
elif [ -z "$RELEASE_BASE" ]; then
	RELEASE_BASE="https://github.com/xcvbn13/server-bridge/releases/latest/download"
fi

ensure_hosts
. "$MODULE_DIR/detect.sh"
. "$MODULE_DIR/binary.sh"
. "$MODULE_DIR/packages.sh"
. "$MODULE_DIR/modes.sh"

capture_packages
[ "$MODE" = none ] || setup_uinput
case "$MODE" in
hybrid) setup_hybrid ;;
wayland) setup_wayland ;;
x11) setup_x11 ;;
dummy) setup_dummy ;;
none) ;;
esac

. "$MODULE_DIR/agent.sh"
