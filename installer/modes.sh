setup_wayland() {
	log "configuring wayvnc on 127.0.0.1:5900"
	prepare_vnc_mode
	if have raspi-config; then
		run raspi-config nonint do_vnc 0 || warn "raspi-config do_vnc failed; continuing"
	fi
	have wayvnc || { apt_get wayvnc; state_add "pkg wayvnc"; }
	have wl-copy || { apt_get wl-clipboard; state_add "pkg wl-clipboard"; }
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
	have xset || { apt_get x11-xserver-utils; state_add "pkg x11-xserver-utils"; }
	have xclip || { apt_get xclip; state_add "pkg xclip"; }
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
            if [ -n "$auth" ]; then
                env DISPLAY="$display" XAUTHORITY="$auth" xset s off -dpms s noblank >/dev/null 2>&1 || true
            else
                env DISPLAY="$display" xset s off -dpms s noblank >/dev/null 2>&1 || true
            fi
            if [ "$(id -u)" = 0 ] && [ "$owner" != root ] && [ -n "$owner" ]; then
                exec runuser -u "$owner" -- /usr/bin/x11vnc "$@" \
                    -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0 -nodpms -nonap
            fi
            exec /usr/bin/x11vnc "$@" -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0 -nodpms -nonap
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
	have xclip || { apt_get xclip; state_add "pkg xclip"; }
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
            if [ -n "$auth" ]; then
                env DISPLAY="$display" XAUTHORITY="$auth" xset s off -dpms s noblank >/dev/null 2>&1 || true
            else
                env DISPLAY="$display" xset s off -dpms s noblank >/dev/null 2>&1 || true
            fi
            if [ "$owner" != root ]; then
                exec runuser -u "$owner" -- /usr/bin/x11vnc "$@" \
                    -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0 -nodpms -nonap
            fi
            exec /usr/bin/x11vnc "$@" -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0 -nodpms -nonap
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
env DISPLAY=:99 XAUTHORITY="$auth" xset s off -dpms s noblank >/dev/null 2>&1 || true
exec runuser -u "$owner" -- env HOME="$home" USER="$owner" LOGNAME="$owner" \
    XDG_RUNTIME_DIR="$runtime" XAUTHORITY="$auth" DISPLAY=:99 \
    /usr/bin/x11vnc -display :99 -auth "$auth" \
    -no6 -localhost -rfbport 5900 -nopw -forever -shared -repeat -wait 5 -defer 0 -nodpms -nonap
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

