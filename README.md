# Server Bridge

Self-hosted remote access for Linux machines — Raspberry Pi, servers, desktops.
Own your devices, skip the account limits of a hosted service. One small agent
on each machine dials **out** to your server — no port forwarding, no public host.

The web app gives you browser-based remote desktop (noVNC), terminal, file
browser and live device metrics per device, with one RBAC rule deciding who may
open a stream.

## Status

| Feature | State |
|---|---|
| Server + web app (Postgres) | working |
| Agent enroll + presence + metrics | working |
| Remote desktop (noVNC ↔ wayvnc/x11vnc) | working |
| Device management (rename/delete, personal ↔ group) | working |
| Groups + per-user / per-group RBAC | working |
| Users admin (create/delete/reset password) | working |
| Terminal (xterm.js ↔ agent PTY) | working |
| File transfer (list/download/upload/mkdir/delete) | working |
| Light/dark theme + fullscreen keyboard capture | working |
| One-shot installer (`install.sh`) | working, install tests + dry-run; needs real-Pi validation |

## How it works

```
Browser ──HTTPS/WSS──► Server (VPS) ◄──WSS outbound── Agent (Pi)
noVNC / xterm / files   auth + RBAC + relay             wayvnc/x11vnc, PTY, FS, metrics
```

The agent keeps one WebSocket to the server and multiplexes streams over it
(yamux). Stream kinds: `vnc`, `ssh`, `files`, `metrics`. For every stream open
the server re-checks access, then pipes bytes to the local service on the Pi.

Access rule (single function, `internal/server/store.go`):

```
admin                              → allowed
device.owner_user == user          → allowed
device.owner_group includes user   → allowed
otherwise                          → denied
```

Device management (rename/delete/move) requires admin, the personal owner, or
the owning group's owner.

## Quick start (server)

Requirements: a VPS with a domain pointing at it, Docker + Compose.

```bash
cd deploy
cp .env.example .env            # set POSTGRES_PASSWORD, ADMIN_USERNAME, ADMIN_PASSWORD
docker compose up -d --build
```

The container listens on `127.0.0.1:8082` by default (put Caddy/nginx in front
for TLS). Open `https://<your-domain>` and sign in with the seeded admin
account. Public registration is closed by default; admins create accounts from
**Users**. To bootstrap a fresh database, `ADMIN_USERNAME` + `ADMIN_PASSWORD`
are used only when no user exists yet. The schema is applied automatically on
server start.

## Web UI

- **Devices** — live online status + CPU/RAM/swap/temp/disk metrics; rename,
  delete, connect, and enroll new devices with a 24h single-use join token.
- **Remote desktop** — noVNC with scale/quality controls, clipboard copy/paste,
  and fullscreen. In fullscreen, Keys like Win/Meta, Alt+Tab, Alt+F4, Ctrl+W/T/N,
  F11/F12 and Escape are redirected to the remote via the Keyboard Lock API
  (Chrome/Edge) with a `preventDefault` fallback, so they don't act on the local
  machine. OS-only shortcuts (Win+L, Ctrl+Alt+Del) cannot be blocked by a browser.
- **Terminal** — xterm.js attached to an agent-side PTY login shell.
- **Files** — browse, download, upload, mkdir and delete inside the agent's
  `--file-root` jail (default `/`).
- **Groups** — create groups, add/remove members, enroll devices into a group or
  move an existing personal device into it, and move group devices back to
  personal.
- **Users** (admin) — create users/admins, reset passwords, delete accounts.
- **Theme** — light/dark toggle persisted in `localStorage`, defaults to
  `prefers-color-scheme`.

## Install on the Pi (one shot)

The installer detects the desktop, sets up a loopback-only VNC server, enrolls
the device and installs the agent as a systemd service. You only click
**Connect** in the dashboard afterwards.

In the web UI click **Add device** to get a join token, then on the Pi run the
command the dashboard shows (the server hosts its own installer and binaries —
no GitHub needed, the repo can stay private):

```bash
curl -fsSL https://<your-domain>/install.sh | \
  sudo bash -s -- --server https://<your-domain> --token <JOIN_TOKEN>
```

`/install.sh` is served from the web directory and `/download/server-bridge-linux-*`
from binaries embedded at Docker build time (`amd64`, `arm64`, `armv7` plus
`SHA256SUMS`), so the one-liner works against your own deployment. Set
`RELEASE_BASE` to override with GitHub releases.

The web terminal runs as the user that ran the installer (`$SUDO_USER`), not
root. Override at runtime with `--shell-user <name>`; omit it to keep the agent
user (root for the systemd unit). Other agent flags: `--config`, `--vnc-addr`
(default `127.0.0.1:5900`), `--shell` (default `/bin/bash`), `--file-root`
(default `/`).

Or from a checkout (reads a local `./server-bridge` binary if present):

```bash
sudo ./install.sh --server https://<your-domain> --token <JOIN_TOKEN>
```

What it does, per detected desktop (`--mode auto` default):

| Mode / Desktop | VNC setup |
|---|---|
| `wayland` (`labwc`/`wayfire`/`weston`) | enables `wayvnc`, sets `/etc/wayvnc/config` to `address=127.0.0.1`, `enable_auth=false`, restarts `wayvnc.service` |
| `x11` (`Xorg`) | installs `x11vnc`, resolves the live display/auth and runs as the Xorg owner; unit `server-bridge-x11vnc.service` starts at `graphical.target` |
| `hybrid` | uses the real GPU only (no dummy driver), forces 1920×1080 or 1280×720 through a LightDM/`xrandr` hook (prefers primary/connected output, falls back to disconnected `HDMI-A-2` or other external connector), and starts an isolated Xvfb desktop if Xorg is unavailable; fully headless GPUs may need kernel `video=HDMI-A-1:1920x1080@60e` |
| `dummy` | headless X11 without a monitor: installs `xserver-xorg-video-dummy`, configures a virtual 1920×1080 display (xorg.conf.d) and LightDM autologin when available, then sets up `x11vnc` |
| `none` (Lite/headless) | skips VNC, installs the agent only; warns how to boot to Desktop |

The VNC server always binds `127.0.0.1` only — the agent is the only thing that
talks to it. Useful flags: `--mode auto|hybrid|wayland|x11|dummy|none`,
`--binary PATH` to install a local build, `--dry-run` to preview, `--uninstall`
to remove what the installer added.

Re-running is safe: if `/etc/server-bridge/agent.json` exists, omit `--token` to
keep the enrollment and just refresh the service/VNC/config (including systemd
unit symlinks via `systemctl reenable`).

### Building the agent yourself

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bin/server-bridge ./cmd/server-bridge   # Pi 4/5 64-bit
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -o bin/server-bridge ./cmd/server-bridge  # 32-bit
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/server-bridge ./cmd/server-bridge     # x86_64
```

Release assets are expected at
`.../releases/latest/download/server-bridge-linux-{arm64,armv7,amd64}`.

### If enrollment fails with a DNS timeout

Go binaries use the pure-Go resolver (reads `/etc/resolv.conf`), which can query
a nameserver your ISP blocks (e.g. `8.8.8.8`) even though `curl` works through
`systemd-resolved`. The installer handles this by pinning the server IP in
`/etc/hosts`; the agent also falls back to `systemd-resolved`'s stub. To fix an
old install manually:

```bash
getent ahostsv4 bridge.example.com
echo "<IP> bridge.example.com" | sudo tee -a /etc/hosts
sudo systemctl restart server-bridge-agent   # or re-run the installer
```

## Build from source

Requirements: Go 1.26+ and Node 22+ for the web build.

```bash
# backend + agent
go build -o bin/server-bridge ./cmd/server-bridge

# web
cd web && npm install && npm run build   # outputs web/dist
```

Run tests:

```bash
go test ./...
bash tests/install_test.sh
```

Run the server locally (needs Postgres):

```bash
export DATABASE_URL='postgres://server-bridge:server-bridge@localhost:5432/server-bridge?sslmode=disable'
export SECURE_COOKIES=false          # only for plain-HTTP local dev
go run ./cmd/server-bridge server
cd web && npm run dev                # http://localhost:5173, proxies /api and /agent
```

## Configuration (server)

| Env | Default | Meaning |
|---|---|---|
| `ADDR` | `:8080` | listen address (Docker image sets `:8082`) |
| `DATABASE_URL` | local Postgres | Postgres DSN |
| `WEB_DIR` | `web/dist` | built web assets |
| `SECURE_COOKIES` | `true` | set `false` only for local HTTP |
| `ALLOW_REGISTRATION` | `false` | public self-registration; keep `false` |
| `ADMIN_USERNAME` | – | first admin, created only when `users` is empty |
| `ADMIN_PASSWORD` | – | password for the seeded admin (min 8 chars) |
| `MAX_UPLOAD_MB` | `75` | max size of one file upload in MB (`0` disables limit) |

Agent config lives at `/etc/server-bridge/agent.json` (mode `0600`): server URL,
device id, secret. VNC defaults to local `127.0.0.1:5900`; the VNC server must
bind loopback only.

## Security

- Agent makes **outbound** connections only; nothing on the Pi is exposed.
- Each device has its own secret (hashed at rest; rotate by re-enrolling).
- Every stream/file open and device/group action is authorized server-side;
  stream opens and file operations are written to `audit_log`.
- Passwords use argon2id; sessions use HTTP-only cookies (`SECURE_COOKIES=true`
  behind TLS).
- Wayvnc/x11vnc bind `127.0.0.1`; the agent dials loopback.
- TLS is terminated by Caddy (or another reverse proxy) with automatic certs.

## Roadmap

See [docs/ROADMAP.md](docs/ROADMAP.md) for the ordered plan and locked
decisions.

## License

AGPL-3.0. See [LICENSE](LICENSE).
