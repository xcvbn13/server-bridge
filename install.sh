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

. "$SCRIPT_DIR/installer/common.sh"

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
. "$SCRIPT_DIR/installer/detect.sh"
. "$SCRIPT_DIR/installer/binary.sh"
. "$SCRIPT_DIR/installer/packages.sh"
. "$SCRIPT_DIR/installer/modes.sh"

capture_packages
case "$MODE" in
hybrid) setup_hybrid ;;
wayland) setup_wayland ;;
x11) setup_x11 ;;
dummy) setup_dummy ;;
none) ;;
esac

. "$SCRIPT_DIR/installer/agent.sh"
