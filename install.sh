#!/usr/bin/env bash
# Server Bridge one-shot installer for Raspberry Pi OS and other Debian-based Linux.
#
# Detects the desktop, configures a VNC server bound to loopback only,
# enrolls this device and installs the agent as a systemd service. After this
# the Pi just needs to reach the dashboard; no manual config.
#
# Usage:
#   sudo ./install.sh --server https://bridge.example.com --token <JOIN_TOKEN>
#   sudo ./install.sh --uninstall
#
# Options:
#   --server URL      dashboard URL
#   --token TOKEN     join token from the dashboard
#   --mode MODE       auto (default) | hybrid | wayland | x11 | dummy | none
#                     hybrid: force 16:9 on the real GPU with or without a
#                     monitor; fall back to an isolated virtual desktop if needed
#                     dummy: headless X11 box without a monitor — installs
#                     xserver-xorg-video-dummy, a 1920x1080 virtual display and
#                     lightdm autologin (needs a desktop installed)
#   --uninstall       remove the agent, services, apt packages and files this
#                     installer added, then exit
#   --binary PATH     use a local server-bridge binary instead of downloading
#   --dry-run         print what would happen, change nothing
set -euo pipefail

SERVER="${BRIDGE_SERVER:-}"
TOKEN="${BRIDGE_TOKEN:-}"
MODE="auto"
BINARY=""
DRY=0
UNINSTALL=0
RELEASE_BASE="${RELEASE_BASE:-}" # defaults to the --server itself (self-hosted)
CONFIG=/etc/server-bridge/agent.json
STATE=/etc/server-bridge/installed.txt

usage() {
	sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
	exit "${1:-2}"
}

while [ $# -gt 0 ]; do
	case "$1" in
	--server) SERVER="$2"; shift 2 ;;
	--token) TOKEN="$2"; shift 2 ;;
	--mode) MODE="$2"; shift 2 ;;
	--binary) BINARY="$2"; shift 2 ;;
	--uninstall) UNINSTALL=1; shift ;;
	--dry-run) DRY=1; shift ;;
	-h | --help) usage 0 ;;
	*) echo "unknown option: $1" >&2; usage ;;
	esac
done

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[!]\033[0m %s\n' "$*" >&2; }
die() { printf '\033[1;31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

# run executes, or just prints under --dry-run.
run() {
	if [ "$DRY" = 1 ]; then
		printf '+ '; printf '%q ' "$@"; printf '\n'
	else
		"$@"
	fi
}
have() { command -v "$1" >/dev/null 2>&1; }

# state_add records what this installer changes so --uninstall undoes exactly
# that (packages only when we installed them, files only when we wrote them).
state_add() {
	[ "$DRY" = 0 ] || return 0
	mkdir -p /etc/server-bridge
	chmod 700 /etc/server-bridge
	printf '%s\n' "$*" >>"$STATE"
}

# uninstall removes everything the installer added. Devices stay registered on
# the server; delete them in the dashboard if no longer wanted.
uninstall() {
	log "uninstalling server-bridge"
	local pkgs="" svcs=" server-bridge-agent.service" line
	if [ -f "$STATE" ]; then
		while IFS=' ' read -r line; do
			set -- $line
			[ -n "${1:-}" ] || continue
			case "$1" in
			pkg) pkgs="$pkgs $2" ;;
			svc) svcs="$svcs $2" ;;
			file) run rm -f "$2" ;;
			esac
		done <"$STATE"
	fi
	# Older installs have units but no state file.
	[ -f /etc/systemd/system/server-bridge-vnc.service ] && svcs="$svcs server-bridge-vnc.service"
	[ -f /etc/systemd/system/server-bridge-x11vnc.service ] && svcs="$svcs server-bridge-x11vnc.service"
	# Pre-rebrand installs.
	[ -f /etc/systemd/system/rpibridge-agent.service ] && svcs="$svcs rpibridge-agent.service"
	[ -f /etc/systemd/system/rpibridge-x11vnc.service ] && svcs="$svcs rpibridge-x11vnc.service"
	run systemctl disable --now $svcs 2>/dev/null || true
	if [ -n "$pkgs" ]; then
		log "purging packages installed by this installer:$pkgs"
		run env DEBIAN_FRONTEND=noninteractive apt-get purge -y $pkgs
		run env DEBIAN_FRONTEND=noninteractive apt-get autoremove -y --purge
	fi
	run rm -f /usr/local/bin/server-bridge
	run rm -rf /etc/server-bridge
	# Drop the hosts pin block: the marker line plus the ip line after it.
	# Covers both the current and the pre-rebrand marker.
	if grep -qE '^# (server-bridge|rpibridge):' /etc/hosts 2>/dev/null; then
		if [ "$DRY" = 1 ]; then
			echo "+ sed -i -E '/^# (server-bridge|rpibridge):/,+1d' /etc/hosts"
		else
			sed -i -E '/^# (server-bridge|rpibridge):/,+1d' /etc/hosts
		fi
	fi
	run systemctl daemon-reload
	log "done. Reboot (or restart your display manager) if the dummy display was in use."
}

# Go's pure-Go resolver reads /etc/resolv.conf directly and can hit a blocked
# nameserver even when curl works via systemd-resolved. Pinning the server IP in
# /etc/hosts makes both enroll and the agent resolve reliably.
ensure_hosts() {
	[ -n "$SERVER" ] || return 0
	local host ip
	host=$(printf '%s' "$SERVER" | sed -E 's#^[a-z]+://##; s#/.*$##; s#:[0-9]+$##')
	[ -n "$host" ] || return 0
	case "$host" in *[!0-9.]*) ;; *) return 0 ;; esac
	if grep -qE "[[:space:]]${host}([[:space:]]|$)" /etc/hosts 2>/dev/null; then
		return 0
	fi
	ip=$(getent ahostsv4 "$host" 2>/dev/null | awk 'NR==1{print $1}')
	if [ -z "$ip" ]; then
		warn "could not resolve $host; fix DNS on this Pi (e.g. use your router as nameserver)"
		return 0
	fi
	log "pinning $host -> $ip in /etc/hosts"
	if [ "$DRY" = 0 ]; then
		printf '\n# server-bridge: %s\n%s %s\n' "$host" "$ip" "$host" >>/etc/hosts
	fi
}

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

# Download binaries from the same server by default; override with RELEASE_BASE
# to use GitHub releases instead.
if [ -z "$RELEASE_BASE" ] && [ -n "$SERVER" ]; then
	RELEASE_BASE="${SERVER%/}/download"
elif [ -z "$RELEASE_BASE" ]; then
	RELEASE_BASE="https://github.com/xcvbn13/server-bridge/releases/latest/download"
fi

ensure_hosts

# --- detect the desktop -----------------------------------------------------
comp=0
x11=0
pgrep -x labwc >/dev/null 2>&1 && comp=1
pgrep -x wayfire >/dev/null 2>&1 && comp=1
pgrep -x weston >/dev/null 2>&1 && comp=1
pgrep -x Xorg >/dev/null 2>&1 && x11=1

if [ "$MODE" = auto ]; then
	if [ "$comp" = 1 ]; then
		MODE=wayland
	elif [ "$x11" = 1 ]; then
		MODE=x11
	else
		MODE=none
	fi
fi
case "$MODE" in
hybrid|wayland|x11|dummy|none) ;;
*) die "invalid --mode $MODE (use auto, hybrid, wayland, x11, dummy or none)" ;;
esac

log "mode: $MODE (wayland=$comp x11=$x11)"

if [ "$MODE" = none ]; then
	warn "no running desktop found — skipping VNC setup."
	warn "Headless X11 box without a monitor? Re-run with: --mode dummy"
	warn "To share the screen, boot to Desktop (raspi-config → System Options → Boot → Desktop Autologin),"
	warn "reboot, then re-run this installer. The agent will still be installed."
fi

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

# --- VNC server -------------------------------------------------------------
APT_DONE=0
apt_get() {
	if [ "$APT_DONE" = 0 ]; then
		run env DEBIAN_FRONTEND=noninteractive apt-get update -qq
		APT_DONE=1
	fi
	run env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "$@"
}

set_key() {
	local file=$1 key=$2 val=$3
	if [ "$DRY" = 1 ]; then
		echo "+ set $key=$val in $file"
		return
	fi
	touch "$file"
	if grep -qE "^[# ]*${key}=" "$file"; then
		sed -i -E "s|^[# ]*${key}=.*|${key}=${val}|" "$file"
	else
		printf '%s=%s\n' "$key" "$val" >>"$file"
	fi
}

# Stop every VNC backend before selecting one. Remove only units owned by this
# installer, so switching modes cannot leave an old server enabled or visible.
prepare_vnc_mode() {
	local keep=${1:-} unit
	for unit in server-bridge-vnc.service server-bridge-x11vnc.service rpibridge-x11vnc.service wayvnc.service vncserver-x11-serviced.service; do
		if [ "$DRY" = 1 ]; then
			run systemctl disable --now "$unit"
		else
			systemctl disable --now "$unit" 2>/dev/null || true
		fi
	done
	for unit in server-bridge-vnc.service server-bridge-x11vnc.service rpibridge-x11vnc.service; do
		[ "$unit" = "$keep" ] || run rm -f "/etc/systemd/system/$unit"
	done
	run systemctl daemon-reload
}

setup_wayland() {
	log "configuring wayvnc on 127.0.0.1:5900"
	prepare_vnc_mode
	if have raspi-config; then
		run raspi-config nonint do_vnc 0 || warn "raspi-config do_vnc failed; continuing"
	fi
	have wayvnc || { apt_get wayvnc; state_add "pkg wayvnc"; }
	run install -d -m 0755 /etc/wayvnc
	# loopback only; the agent authenticates the tunnel, so no VNC auth.
	set_key /etc/wayvnc/config address 127.0.0.1
	set_key /etc/wayvnc/config port 5900
	set_key /etc/wayvnc/config enable_auth false
	run systemctl reenable wayvnc.service
	state_add "svc wayvnc.service"
	run systemctl restart wayvnc.service
}

setup_x11() {
	log "installing x11vnc on 127.0.0.1:5900"
	prepare_vnc_mode server-bridge-x11vnc.service
	have x11vnc || { apt_get x11vnc; state_add "pkg x11vnc"; }
	local wrapper=/usr/local/libexec/server-bridge-x11vnc
	if [ "$DRY" = 1 ]; then
		echo "+ write $wrapper"
		echo "+ write /etc/systemd/system/server-bridge-x11vnc.service"
	else
		install -d -m 0755 "$(dirname "$wrapper")"
		cat >"$wrapper" <<'WRAPPER'
#!/usr/bin/env bash
set -eu

# GDM starts Xorg with -displayfd, so :0 and -auth guess are unreliable.
# Resolve both values from the live Xorg command line/socket at service start.
for _ in $(seq 1 30); do
    xorg_args=$(ps -eo args= | grep -E '/Xorg([[:space:]]|$)' | head -n 1 || true)
    if [ -n "$xorg_args" ]; then
        auth=$(printf '%s\n' "$xorg_args" | awk '{for (i=1; i<=NF; i++) if ($i == "-auth") print $(i+1)}')
        display=$(printf '%s\n' "$xorg_args" | awk '{for (i=1; i<=NF; i++) if ($i == "-display") print $(i+1)}')
        if [ -z "$display" ]; then
            socket=$(find /tmp/.X11-unix -maxdepth 1 -type s -name 'X[0-9]*' -printf '%f\n' 2>/dev/null | sort -V | tail -n 1 || true)
            [ -n "$socket" ] && display=":${socket#X}"
        fi
        if [ -n "$display" ]; then
            set -- -display "$display"
            [ -n "$auth" ] && set -- "$@" -auth "$auth" || set -- "$@" -auth guess
            # Modern GDM/lightdm runs Xorg rootless and rejects MIT-SHM from a
            # different UID. Resolve the session owner live instead of baking
            # SUDO_USER into the unit, which breaks after another user logs in.
            owner=$(ps -eo user:32,args= | grep -E '/Xorg([[:space:]]|$)' | head -n 1 | awk '{print $1}' || true)
            if [ "$(id -u)" = 0 ] && [ "$owner" != root ] && [ -n "$owner" ]; then
                exec runuser -u "$owner" -- /usr/bin/x11vnc "$@" \
                    -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0
            fi
            exec /usr/bin/x11vnc "$@" -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0
        fi
    fi
    sleep 1
done
printf '%s\n' "Xorg display/auth not found" >&2
exit 1
WRAPPER
		chmod 0755 "$wrapper"
		cat >/etc/systemd/system/server-bridge-x11vnc.service <<'UNIT'
[Unit]
Description=Server Bridge x11vnc
After=display-manager.service
Wants=display-manager.service

[Service]
ExecStart=/usr/local/libexec/server-bridge-x11vnc
Restart=always
RestartSec=3

[Install]
WantedBy=graphical.target
UNIT
	fi
	state_add "file $wrapper"
	state_add "file /etc/systemd/system/server-bridge-x11vnc.service"
	run systemctl daemon-reload
	run systemctl reenable server-bridge-x11vnc.service
	run systemctl restart server-bridge-x11vnc.service
	state_add "svc server-bridge-x11vnc.service"
}

# setup_dummy_output adds a 16:9 virtual output without disabling the physical
# GPU. Virtual must be two integers; without it the dummy driver uses 1024x768.
setup_dummy_output() {
	have Xorg || warn "Xorg not found — install a desktop first (e.g. cinnamon-core + lightdm)"
	if ! dpkg -s xserver-xorg-video-dummy >/dev/null 2>&1; then
		apt_get xserver-xorg-video-dummy
		state_add "pkg xserver-xorg-video-dummy"
	fi
	run install -d -m 0755 /etc/X11/xorg.conf.d
	if [ "$DRY" = 1 ]; then
		echo "+ write /etc/X11/xorg.conf.d/10-server-bridge-dummy.conf"
	else
		cat >/etc/X11/xorg.conf.d/10-server-bridge-dummy.conf <<'XORG'
Section "Device"
    Identifier "server-bridge-dummy"
    Driver "dummy"
    VideoRam 256000
EndSection

Section "Monitor"
    Identifier "server-bridge-mon"
    HorizSync 30-70
    VertRefresh 50-75
EndSection

Section "Screen"
    Identifier "server-bridge-scr"
    Device "server-bridge-dummy"
    Monitor "server-bridge-mon"
    DefaultDepth 24
    SubSection "Display"
        Depth 24
        Modes "1920x1080" "1280x720"
        Virtual 1920 1080
    EndSubSection
EndSection
XORG
	fi
	state_add "file /etc/X11/xorg.conf.d/10-server-bridge-dummy.conf"
}

# setup_hybrid forces a 16:9 mode on the real GPU output. If no Xorg is
# available, it starts an isolated 1920x1080 Xvfb desktop instead.
setup_hybrid() {
	log "installing monitor/headless hybrid remote desktop on 127.0.0.1:5900"
	prepare_vnc_mode server-bridge-vnc.service
	have x11vnc || { apt_get x11vnc; state_add "pkg x11vnc"; }
	have xrandr || { apt_get x11-xserver-utils; state_add "pkg x11-xserver-utils"; }
	# Dummy belongs to --mode dummy only; leaving it enabled makes Xorg ignore
	# the physical GPU even when a monitor is attached.
	run rm -f /etc/X11/xorg.conf.d/10-server-bridge-dummy.conf /etc/lightdm/lightdm.conf.d/50-server-bridge-autologin.conf
	warn "hybrid uses the real GPU; reboot or restart the display manager to clear any old dummy session"
	have Xvfb || { apt_get xvfb; state_add "pkg xvfb"; }
	have xauth || { apt_get xauth; state_add "pkg xauth"; }
	if ! have x-session-manager || ! have dbus-run-session; then
		[ "$DRY" = 1 ] || die "hybrid needs an X11 desktop session (x-session-manager and dbus-run-session)"
		warn "hybrid needs x-session-manager and dbus-run-session on the target"
	fi
	desktop_user="${SUDO_USER:-}"
	if { [ -z "$desktop_user" ] || [ "$desktop_user" = root ]; } && [ -f /etc/server-bridge/desktop-user ]; then
		desktop_user=$(cat /etc/server-bridge/desktop-user)
	fi
	case "$desktop_user" in
	''|root|*[!a-zA-Z0-9_.-]*) die "hybrid needs the non-root desktop user; run the installer with sudo from that account" ;;
	esac
	[ "$DRY" = 1 ] || id "$desktop_user" >/dev/null 2>&1 || die "desktop user not found: $desktop_user"
	run install -d -m 0700 /etc/server-bridge
	local wrapper=/usr/local/libexec/server-bridge-vnc
	local force=/usr/local/libexec/server-bridge-force-display
	local lightdm_hook=/etc/lightdm/lightdm.conf.d/60-server-bridge-force-display.conf
	if [ "$DRY" = 1 ]; then
		echo "+ write /etc/server-bridge/desktop-user ($desktop_user)"
		echo "+ write $force"
		if have lightdm; then echo "+ write $lightdm_hook"; fi
		echo "+ write $wrapper"
		echo "+ write /etc/systemd/system/server-bridge-vnc.service"
	else
		printf '%s\n' "$desktop_user" >/etc/server-bridge/desktop-user
		chmod 0600 /etc/server-bridge/desktop-user
		install -d -m 0755 "$(dirname "$wrapper")"
		cat >"$force" <<'DISPLAY_SCRIPT'
#!/bin/sh
query=$(/usr/bin/xrandr --query 2>/dev/null) || exit 0
output=${SERVER_BRIDGE_OUTPUT:-}
[ -n "$output" ] || output=$(printf '%s\n' "$query" | awk '/ connected primary/{print $1; exit}')
[ -n "$output" ] || output=$(printf '%s\n' "$query" | awk '/ connected/ && $1 ~ /^(HDMI|DP|DVI|VGA)/{print $1; exit}')
[ -n "$output" ] || output=$(printf '%s\n' "$query" | awk '/ connected/{print $1; exit}')
[ -n "$output" ] || output=$(printf '%s\n' "$query" | awk '/ disconnected/ && $1 == "HDMI-A-2"{print $1; exit}')
[ -n "$output" ] || output=$(printf '%s\n' "$query" | awk '/ disconnected/ && $1 ~ /^(HDMI|DP|DVI|VGA)/{print $1; exit}')
[ -n "$output" ] || exit 0

set_mode() {
    mode=$1
    shift
    /usr/bin/xrandr --newmode "$mode" "$@" 2>/dev/null || true
    /usr/bin/xrandr --addmode "$output" "$mode" 2>/dev/null || true
    /usr/bin/xrandr --output "$output" --mode "$mode" --primary
}
if set_mode "1920x1080" 173.00 1920 2048 2248 2576 1080 1083 1088 1120 -hsync +vsync; then
    printf '%s\n' "Forced $output to 1920x1080"
elif set_mode "1280x720" 74.50 1280 1390 1430 1650 720 725 730 750 +hsync +vsync; then
    printf '%s\n' "Forced $output to 1280x720"
else
    printf '%s\n' "Could not force $output; fully headless boot may require kernel parameter video=HDMI-A-1:1920x1080@60e" >&2
fi
exit 0
DISPLAY_SCRIPT
		chmod 0755 "$force"
		if have lightdm; then
			install -d -m 0755 /etc/lightdm/lightdm.conf.d
			cat >"$lightdm_hook" <<'LIGHTDM'
[Seat:*]
display-setup-script=/usr/local/libexec/server-bridge-force-display
LIGHTDM
		fi
		cat >"$wrapper" <<'WRAPPER'
#!/usr/bin/env bash
set -eu

# Prefer a real Xorg session. This also covers a monitor disconnected after
# boot: Xorg keeps its framebuffer and x11vnc can continue sharing it.
for _ in $(seq 1 15); do
    xorg_args=$(ps -eo args= | grep -E '/Xorg([[:space:]]|$)' | head -n 1 || true)
    if [ -n "$xorg_args" ]; then
        owner=$(ps -eo user:32,args= | grep -E '/Xorg([[:space:]]|$)' | head -n 1 | awk '{print $1}')
        auth=$(printf '%s\n' "$xorg_args" | awk '{for (i=1; i<=NF; i++) if ($i == "-auth") print $(i+1)}')
        display=$(printf '%s\n' "$xorg_args" | awk '{for (i=1; i<=NF; i++) if ($i == "-display") print $(i+1)}')
        if [ -z "$display" ]; then
            socket=$(find /tmp/.X11-unix -maxdepth 1 -type s -name 'X[0-9]*' -printf '%f\n' 2>/dev/null | sort -V | tail -n 1 || true)
            [ -n "$socket" ] && display=":${socket#X}"
        fi
        if [ -n "$owner" ] && [ -n "$display" ]; then
            if [ -n "$auth" ]; then
                DISPLAY="$display" XAUTHORITY="$auth" /usr/local/libexec/server-bridge-force-display || true
            else
                DISPLAY="$display" /usr/local/libexec/server-bridge-force-display || true
            fi
            set -- -display "$display"
            [ -n "$auth" ] && set -- "$@" -auth "$auth" || set -- "$@" -auth guess
            if [ "$owner" != root ]; then
                exec runuser -u "$owner" -- /usr/bin/x11vnc "$@" \
                    -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0
            fi
            exec /usr/bin/x11vnc "$@" -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0
        fi
    fi
    sleep 1
done

owner=$(cat /etc/server-bridge/desktop-user)
uid=$(id -u "$owner")
gid=$(id -g "$owner")
home=$(getent passwd "$owner" | cut -d: -f6)
runtime=/run/user/$uid
work=$runtime/server-bridge
auth=$work/Xauthority
install -d -m 0700 -o "$uid" -g "$gid" "$runtime" "$work"
rm -f "$auth"
install -m 0600 -o "$uid" -g "$gid" /dev/null "$auth"
runuser -u "$owner" -- env XAUTHORITY="$auth" /usr/bin/xauth add :99 MIT-MAGIC-COOKIE-1 "$(mcookie)"

# The service cgroup cleans up Xvfb and the desktop session before a restart.
# ponytail: fixed :99; use Xvfb -displayfd if conflicts with another X server occur.
runuser -u "$owner" -- env HOME="$home" USER="$owner" LOGNAME="$owner" \
    XDG_RUNTIME_DIR="$runtime" XAUTHORITY="$auth" DISPLAY=:99 \
    /usr/bin/Xvfb :99 -screen 0 1920x1080x24 -nolisten tcp -auth "$auth" &
for _ in $(seq 1 15); do
    [ -S /tmp/.X11-unix/X99 ] && break
    sleep 1
done
[ -S /tmp/.X11-unix/X99 ] || { printf '%s\n' "Xvfb did not create display :99" >&2; exit 1; }
runuser -u "$owner" -- env HOME="$home" USER="$owner" LOGNAME="$owner" \
    XDG_RUNTIME_DIR="$runtime" XAUTHORITY="$auth" DISPLAY=:99 \
    /usr/bin/dbus-run-session -- /usr/bin/x-session-manager &
exec runuser -u "$owner" -- env HOME="$home" USER="$owner" LOGNAME="$owner" \
    XDG_RUNTIME_DIR="$runtime" XAUTHORITY="$auth" DISPLAY=:99 \
    /usr/bin/x11vnc -display :99 -auth "$auth" \
    -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0
WRAPPER
		chmod 0755 "$wrapper"
		cat >/etc/systemd/system/server-bridge-vnc.service <<'UNIT'
[Unit]
Description=Server Bridge monitor/headless hybrid VNC
After=display-manager.service
Wants=display-manager.service

[Service]
ExecStart=/usr/local/libexec/server-bridge-vnc
Restart=always
RestartSec=3

[Install]
WantedBy=graphical.target
UNIT
	fi
	state_add "file /etc/server-bridge/desktop-user"
	state_add "file $force"
	if have lightdm; then state_add "file $lightdm_hook"; fi
	state_add "file $wrapper"
	state_add "file /etc/systemd/system/server-bridge-vnc.service"
	run systemctl daemon-reload
	run systemctl reenable server-bridge-vnc.service
	run systemctl restart server-bridge-vnc.service
	state_add "svc server-bridge-vnc.service"
}

# setup_dummy gives a headless X11 box a virtual 1920x1080 monitor so x11vnc has
# a real session to share — no dummy HDMI plug needed. Requires a desktop and
# lightdm (Mint's default DM); the config applies after a DM restart/reboot.
setup_dummy() {
	log "setting up a virtual 1920x1080 display (xorg-video-dummy)"
	prepare_vnc_mode server-bridge-x11vnc.service
	setup_dummy_output
	if [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ] && have lightdm; then
		run install -d -m 0755 /etc/lightdm/lightdm.conf.d
		if [ "$DRY" = 1 ]; then
			echo "+ write /etc/lightdm/lightdm.conf.d/50-server-bridge-autologin.conf"
		else
			cat >/etc/lightdm/lightdm.conf.d/50-server-bridge-autologin.conf <<'LIGHTDM'
[Seat:*]
autologin-user=SUDO_USER_NAME
autologin-user-timeout=0
LIGHTDM
			sed -i "s/SUDO_USER_NAME/$SUDO_USER/" /etc/lightdm/lightdm.conf.d/50-server-bridge-autologin.conf
		fi
		state_add "file /etc/lightdm/lightdm.conf.d/50-server-bridge-autologin.conf"
	else
		warn "no lightdm or no sudo user — configure display autologin yourself"
	fi
	warn "the dummy output replaces a real monitor; unplug-friendly but reboot (or: systemctl restart lightdm) to activate it"
	setup_x11
}

case "$MODE" in
hybrid) setup_hybrid ;;
wayland) setup_wayland ;;
x11) setup_x11 ;;
dummy) setup_dummy ;;
none) ;;
esac

# --- enroll + agent service -------------------------------------------------
if [ -n "$SERVER" ] && [ -n "$TOKEN" ]; then
	log "enrolling this device"
	run install -d -m 0700 /etc/server-bridge
	if [ "$DRY" = 1 ]; then
		run /usr/local/bin/server-bridge agent --server "$SERVER" --token "$TOKEN" --config "$CONFIG"
	else
		ok=0
		for i in 1 2 3; do
			if /usr/local/bin/server-bridge agent --server "$SERVER" --token "$TOKEN" --config "$CONFIG"; then
				ok=1
				break
			fi
			warn "enroll attempt $i failed; retrying in 3s"
			sleep 3
		done
		[ "$ok" = 1 ] || die "enrollment failed. Check that $SERVER is reachable from this Pi (DNS, firewall, proxy)."
	fi
else
	log "device already enrolled; keeping $CONFIG"
fi

if [ "$DRY" = 1 ]; then
	echo "+ write /etc/systemd/system/server-bridge-agent.service"
else
	# The unit (not just the enroll config) carries the terminal user so
	# re-running the installer fixes devices enrolled before this existed.
	terminal_user="${SUDO_USER:-}"
	[ "$terminal_user" = root ] && terminal_user=""
	exec_args="--config /etc/server-bridge/agent.json"
	[ -n "$terminal_user" ] && exec_args="$exec_args --shell-user $terminal_user"
	cat >/etc/systemd/system/server-bridge-agent.service <<UNIT
[Unit]
Description=Server Bridge agent
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/server-bridge agent $exec_args
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT
fi
state_add "file /etc/systemd/system/server-bridge-agent.service"
# Pre-rebrand installs: stop the old unit so two agents never run at once.
run systemctl disable --now rpibridge-agent.service 2>/dev/null || true
run systemctl daemon-reload
run systemctl reenable server-bridge-agent.service
state_add "svc server-bridge-agent.service"
run systemctl restart server-bridge-agent.service

if [ "$DRY" = 0 ] && [ "$MODE" != none ]; then
	case "$MODE" in
	wayland) vnc_unit=wayvnc.service ;;
	x11) vnc_unit=server-bridge-x11vnc.service ;;
	hybrid) vnc_unit=server-bridge-vnc.service ;;
	dummy) vnc_unit=server-bridge-x11vnc.service ;;
	esac
	if ss -tln 2>/dev/null | grep -q '127.0.0.1:5900'; then
		log "VNC listening on 127.0.0.1:5900 ($vnc_unit)"
	else
		warn "VNC not listening yet; check: systemctl status $vnc_unit"
	fi
fi

log "done. The device should appear online in the dashboard."
