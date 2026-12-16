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
	warn "no running desktop found — skipping desktop capture and VNC setup."
	warn "Headless X11 box without a monitor? Re-run with: --mode dummy"
	warn "To share the screen, boot to Desktop (raspi-config → System Options → Boot → Desktop Autologin),"
	warn "reboot, then re-run this installer. The agent will still be installed."
fi
