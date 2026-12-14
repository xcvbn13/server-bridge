#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

bash -n "$root/install.sh"
sed -n '/^setup_hybrid()/,/^WRAPPER$/p' "$root/install.sh" |
    sed -n '/<<.WRAPPER.$/,/^WRAPPER$/p' | sed '1d;$d' >"$tmp/hybrid.sh"
bash -n "$tmp/hybrid.sh"
grep -Fq '/usr/bin/Xvfb :99 -screen 0 1920x1080x24' "$tmp/hybrid.sh"
grep -Fq '/usr/bin/x-session-manager' "$tmp/hybrid.sh"
grep -Fq -- '-no6 -localhost -rfbport 5900' "$tmp/hybrid.sh"
sed -n '/^setup_dummy_output()/,/^XORG$/p' "$root/install.sh" |
    sed -n '/<<.XORG.$/,/^XORG$/p' | sed '1d;$d' >"$tmp/dummy.conf"
grep -Fxq '        Modes "1920x1080" "1280x720"' "$tmp/dummy.conf"
grep -Fxq '        Virtual 1920 1080' "$tmp/dummy.conf"
if grep -Fq 'Virtual 1920x1080' "$tmp/dummy.conf"; then
    echo "dummy config contains invalid Virtual syntax" >&2
    exit 1
fi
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
