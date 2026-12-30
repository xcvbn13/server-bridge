# --- capture and VNC dependencies -------------------------------------------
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

# WebRTC mouse/keyboard injection uses /dev/uinput, which works on both X11 and
# Wayland. Load it now and at boot so the agent does not depend on hotplug.
setup_uinput() {
	local conf=/etc/modules-load.d/server-bridge-uinput.conf
	if [ "$DRY" = 1 ]; then
		run modprobe uinput
		echo "+ write $conf"
		return
	fi
	modprobe uinput 2>/dev/null || warn "uinput module unavailable; WebRTC input will fall back to VNC"
	install -d -m 0755 /etc/modules-load.d
	printf '%s\n' uinput >"$conf"
	state_add "file $conf"
}

capture_packages() {
	local pkg
	local pkgs=(ffmpeg)
	case "$MODE" in
	wayland)
		pkgs+=(wf-recorder pipewire wireplumber xdg-desktop-portal)
		if pgrep -x gnome-shell >/dev/null 2>&1 || pgrep -x gnome-session >/dev/null 2>&1; then
			pkgs+=(xdg-desktop-portal-gnome)
		elif pgrep -x kwin_wayland >/dev/null 2>&1; then
			pkgs+=(xdg-desktop-portal-kde)
		else
			pkgs+=(xdg-desktop-portal-wlr)
		fi
		;;
	esac
	for pkg in "${pkgs[@]}"; do
		if ! dpkg -s "$pkg" >/dev/null 2>&1; then
			apt_get "$pkg"
			state_add "pkg $pkg"
		fi
	done
	if [ "$DRY" = 0 ] && ! ldconfig -p 2>/dev/null | grep -q 'libx264\.so'; then
		warn "libx264 runtime not found; native WebRTC capture will use legacy fallback"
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
