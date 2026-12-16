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
	# The unit carries desktop capture mode and terminal user, so re-running
	# installer fixes devices enrolled before this existed.
	terminal_user="${SUDO_USER:-}"
	[ "$terminal_user" = root ] && terminal_user=""
	exec_args="--config /etc/server-bridge/agent.json --capture-mode $MODE"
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
