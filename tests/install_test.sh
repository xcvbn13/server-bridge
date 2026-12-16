#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

bash -n "$root/install.sh"
for module in common detect binary packages modes agent; do
    cmp "$root/installer/$module.sh" "$root/internal/server/installer/$module.sh"
done
sed -n '/^setup_hybrid()/,/^# setup_dummy gives/p' "$root/installer/modes.sh" |
    sed -n '/<<.WRAPPER.$/,/^WRAPPER$/p' | sed '1d;$d' >"$tmp/hybrid.sh"
bash -n "$tmp/hybrid.sh"
grep -Fq '/usr/bin/Xvfb :99 -screen 0 1920x1080x24' "$tmp/hybrid.sh"
grep -Fq '/usr/bin/x-session-manager' "$tmp/hybrid.sh"
grep -Fq -- '-no6 -localhost -rfbport 5900' "$tmp/hybrid.sh"
if grep -Fq -- '-noblank' "$root/installer/modes.sh"; then
    echo "x11vnc does not support -noblank" >&2
    exit 1
fi
grep -Fq 'setup_uinput' "$root/install.sh"
grep -Fq '/etc/modules-load.d/server-bridge-uinput.conf' "$root/installer/packages.sh"
sed -n '/^setup_dummy_output()/,/^XORG$/p' "$root/installer/modes.sh" |
    sed -n '/<<.XORG.$/,/^XORG$/p' | sed '1d;$d' >"$tmp/dummy.conf"
grep -Fxq '        Modes "1920x1080" "1280x720"' "$tmp/dummy.conf"
grep -Fxq '        Virtual 1920 1080' "$tmp/dummy.conf"
if grep -Fq 'Virtual 1920x1080' "$tmp/dummy.conf"; then
    echo "dummy config contains invalid Virtual syntax" >&2
    exit 1
fi
sed -n '/^setup_hybrid()/,/^# setup_dummy gives/p' "$root/installer/modes.sh" >"$tmp/hybrid-install.sh"
if grep -Fq 'setup_dummy_output' "$tmp/hybrid-install.sh"; then
    echo "hybrid must not install the dummy Xorg driver" >&2
    exit 1
fi
grep -Fq 'rm -f /etc/X11/xorg.conf.d/10-server-bridge-dummy.conf' "$tmp/hybrid-install.sh"
sed -n '/<<.DISPLAY_SCRIPT.$/,/^DISPLAY_SCRIPT$/p' "$tmp/hybrid-install.sh" | sed '1d;$d' >"$tmp/force-display.sh"
sh -n "$tmp/force-display.sh"
grep -Fq 'set_mode "1920x1080" 173.00' "$tmp/force-display.sh"
grep -Fq 'set_mode "1280x720" 74.50' "$tmp/force-display.sh"
grep -Fq 'video=HDMI-A-1:1920x1080@60e' "$tmp/force-display.sh"
grep -Fq '$1 == "HDMI-A-2"' "$tmp/force-display.sh"
sed -n '/server-bridge-x11vnc.service <<.UNIT.$/,/^UNIT$/p' "$root/installer/modes.sh" >"$tmp/x11vnc.unit"
grep -Fqx 'After=display-manager.service' "$tmp/x11vnc.unit"
grep -Fqx 'WantedBy=graphical.target' "$tmp/x11vnc.unit"
grep -Fq 'systemctl reenable server-bridge-x11vnc.service' "$root/installer/modes.sh"
cat >"$tmp/xrandr" <<'MOCK'
#!/bin/sh
if [ "${1:-}" = --query ]; then
    printf '%s\n' 'eDP-1 connected 1366x768+0+0' 'HDMI-A-1 connected primary 1024x768+0+0'
    exit 0
fi
printf '%s\n' "$*" >>"$MOCK_LOG"
MOCK
chmod +x "$tmp/xrandr"
sed "s|/usr/bin/xrandr|$tmp/xrandr|g" "$tmp/force-display.sh" >"$tmp/force-display-test.sh"
MOCK_LOG="$tmp/xrandr.log" sh "$tmp/force-display-test.sh"
grep -Fqx -- '--output HDMI-A-1 --mode 1920x1080 --primary' "$tmp/xrandr.log"
if grep -Fq '/usr/bin/wayvnc' "$tmp/hybrid.sh"; then
    echo "hybrid still contains the old Wayland backend selector" >&2
    exit 1
fi
if grep -Fq '\\n' "$tmp/hybrid.sh"; then
    echo "hybrid wrapper contains a literal escaped newline" >&2
    exit 1
fi

output=$(SUDO_USER=nobody "$root/install.sh" --dry-run --mode hybrid --server https://example.com --token test 2>&1)
grep -Fq 'write /etc/server-bridge/desktop-user (nobody)' <<<"$output"
grep -Fq 'write /usr/local/libexec/server-bridge-vnc' <<<"$output"
grep -Fq 'write /etc/systemd/system/server-bridge-vnc.service' <<<"$output"
grep -Fq 'enable server-bridge-vnc.service' <<<"$output"
grep -Fq 'restart server-bridge-vnc.service' <<<"$output"

if "$root/install.sh" --dry-run --mode invalid --server https://example.com --token test >/dev/null 2>&1; then
    echo "invalid mode was accepted" >&2
    exit 1
fi
