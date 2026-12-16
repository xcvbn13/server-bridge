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
