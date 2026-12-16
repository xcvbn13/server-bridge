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
