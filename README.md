# Server Bridge

Self-hosted remote access for Linux endpoints.

Server Bridge provides browser-based access to Linux workstations, desktops,
servers, and small single-board computers through one web dashboard. It does
not require inbound ports on managed machines: each endpoint agent opens an
outbound WebSocket connection to the Server Bridge server.

## Features

- Browser-based remote desktop through WebRTC (H.264/VP9/VP8) with automatic noVNC fallback and TURN relay support.
- WebRTC DataChannel input, clipboard, adaptive quality, reconnect, and live connection stats.
- Interactive terminal through an agent-side PTY.
- Remote file browser with upload, download, folder creation, and deletion.
- On-demand CPU, memory, swap, temperature, disk, and uptime metrics.
- Device enrollment with single-use tokens that expire after 24 hours.
- Personal devices and shared device groups.
- Role-based access control for administrators, device owners, and group members.
- Device rename, deletion, and personal/group ownership changes.
- User administration: create users, create administrators, reset passwords, and delete accounts.
- Light and dark themes.
- Fullscreen keyboard capture for remote desktop sessions where the browser supports Keyboard Lock.
- Self-hosted installer and prebuilt Linux endpoint binaries.
- Automatic agent update from the server's published binary checksum; enrollment config stays intact.

## Architecture

```text
                         HTTPS / WSS
Browser ───────────────────────────────► Server Bridge server
  │                                           │
  │ WebRTC media/input (P2P or TURN)          │ auth, RBAC, relay, Postgres
  │ terminal, files, metrics                  │ signaling only
  └───────────────────────────────────────────┘
                          outbound WSS
                             │
                             ▼
                    Linux endpoint agent
                    WebRTC, VNC, PTY, filesystem, metrics
```

The server stores users, devices, ownership, sessions, groups, and audit
records in PostgreSQL. Each endpoint keeps one outbound WebSocket connection
to the server and multiplexes VNC, terminal, file, and metrics streams over
that connection using yamux. WebRTC signaling uses the same authenticated
yamux tunnel, while video, input, and clipboard data channel traffic go
directly between browser and agent (or through coturn when direct ICE fails).
The server does not carry WebRTC media.

The server checks authorization when every stream is opened. A user can access
a device when one of these rules matches:

```text
administrator                         → allowed
device.owner_user == user             → allowed
device.owner_group contains user      → allowed
otherwise                             → denied
```

Device management requires administrator access, personal ownership, or
ownership of the device's group. Regular group members can use shared devices
but cannot rename or delete them.

## Requirements

### Server

- Linux host or VPS.
- Docker and Docker Compose.
- PostgreSQL 16 is provided by the Compose deployment.
- A hostname and reverse proxy for production HTTPS/WSS access.

The included Compose setup binds the application to `127.0.0.1:8082`. Put a
TLS-capable reverse proxy such as Caddy or nginx in front of it and enable
WebSocket proxying (including `/api/devices/{id}/webrtc` signaling). Disable
proxy buffering and WebSocket compression; VNC framebuffer data is already
encoded. Keep HTTP keepalive enabled. The endpoint
`GET /api/devices/{id}/latency` reports server-to-agent RTT; measure
browser-to-server separately with browser DevTools or a WebSocket ping.

### WebRTC and TURN

Desktop sessions use WebRTC by default and automatically fall back to VNC when
ICE, the capability handshake, or media capture fails. Older agents without the
WebRTC capability handshake also fall back to VNC.

The Compose deployment includes coturn. Set these values in `deploy/.env`:

```dotenv
STUN_URL=stun:bridge.example.com:3478
TURN_URL=turn:bridge.example.com:3478?transport=udp,turn:bridge.example.com:3478?transport=tcp,turns:bridge.example.com:443?transport=tcp
TURN_EXTERNAL_IP=203.0.113.10
TURN_REALM=bridge.example.com
TURN_SHARED_SECRET=use-a-long-random-secret
TURN_TTL=600
WEBRTC_FORCE_TURN=false
WEBRTC_FORCE_VNC=false
```

`TURN_URL` and `STUN_URL` accept comma-separated URLs. The server mints
short-lived HMAC credentials per browser/agent session from
`TURN_SHARED_SECRET`; the shared secret never reaches the browser. Without a
shared secret TURN is not advertised, and `WEBRTC_FORCE_TURN=true` requires
both `TURN_URL` and `TURN_SHARED_SECRET` (the server refuses to start otherwise).

coturn uses host networking, so open these ports on the server firewall and
make sure nothing else occupies them:

- `3478/udp` and `3478/tcp` — TURN/STUN.
- `443/tcp` — TURN over TLS. Place `fullchain.pem` and `privkey.pem` in
  `deploy/turn/certs/` (see the README there).
- `49160-49200/udp` — TURN relay port range.

Verify forced relay with `WEBRTC_FORCE_TURN=true docker compose up -d app`, then
check that the desktop status bar shows an ICE candidate pair with `relay`.
Revert to `false` for normal direct-or-relay operation.

`WEBRTC_FORCE_VNC=true` is a runtime debugging switch: `/api/client-config`
tells the frontend to connect with VNC first and skip WebRTC. It does not
require a server rebuild.

Clipboard sync from device to host happens only on an explicit **Copy** action
or Ctrl/Cmd+C in the remote session, never from text selection. New agents use
the WebRTC DataChannel with the HTTP clipboard endpoint as fallback; input and
clipboard contents are never logged.

### Linux endpoint

- Linux.
- Outbound HTTPS/WSS access to the Server Bridge server.
- Root access for the installer.
- Debian-based distribution for the one-shot installer.
- A supported desktop stack when remote desktop is required:
  - Wayland with `labwc`, `wayfire`, or `weston`.
  - X11 with Xorg.
  - A desktop session and LightDM for the dummy-display mode.

The agent itself supports `amd64`, `arm64`, and `armv7` Linux builds. The
endpoint may be a desktop computer, workstation, server with a graphical
session, virtual machine, or ARM device.

## Deploy the server

Copy the example environment file and set production credentials:

```bash
cd deploy
cp .env.example .env
```

Edit `deploy/.env`:

```dotenv
POSTGRES_PASSWORD=use-a-long-database-password
ADMIN_USERNAME=admin
ADMIN_PASSWORD=use-a-long-admin-password
ALLOW_REGISTRATION=false
MAX_UPLOAD_MB=75
APP_VERSION=v0.7.1
# ICE/TURN values from the WebRTC and TURN section below.
STUN_URL=stun:bridge.example.com:3478
TURN_URL=turn:bridge.example.com:3478?transport=udp,turn:bridge.example.com:3478?transport=tcp,turns:bridge.example.com:443?transport=tcp
TURN_EXTERNAL_IP=203.0.113.10
TURN_REALM=bridge.example.com
TURN_SHARED_SECRET=use-a-long-random-secret
```

Start the server and database:

```bash
docker compose up -d --build
```

The database schema is created and updated automatically when the server starts.
The first administrator is created only when the database has no users and
`ADMIN_USERNAME` and `ADMIN_PASSWORD` are set.

Open the public HTTPS URL after configuring the reverse proxy. Public
registration is disabled by default; administrators create accounts from the
**Users** page.

## Enroll an endpoint

1. Sign in to the dashboard.
2. Select **Add device**.
3. Choose an endpoint desktop mode.
4. Run the generated command on the Linux endpoint.

The self-hosted installer downloads its script and endpoint binary from the
same Server Bridge deployment:

```bash
curl -fsSL https://bridge.example.com/install.sh | \
  sudo bash -s -- \
    --server https://bridge.example.com \
    --token <JOIN_TOKEN>
```

The enrollment token is single-use and expires after 24 hours. After enrollment,
the endpoint agent is installed as a systemd service and reconnects
automatically after restarts.

To enroll a device directly into a group, create the join token from that
group's page. An already-enrolled personal device can also be moved into a
group from the dashboard without enrolling it again.

### Installer modes

The default mode is `auto`. It detects a running desktop during installation.
Use an explicit mode when endpoint hardware or desktop startup behavior needs
more control.

| Mode | Behavior |
|---|---|
| `auto` | Selects Wayland, X11, or no desktop based on the running endpoint. |
| `wayland` | Installs and configures `wayvnc` on `127.0.0.1:5900` for `labwc`, `wayfire`, or `weston`. |
| `x11` | Installs `x11vnc`, discovers the active Xorg display and auth file, then runs as the Xorg session owner. The service is wanted by `graphical.target`. |
| `hybrid` | Uses the real GPU for X11, forces a 16:9 mode through `xrandr`, and falls back to an isolated Xvfb desktop when no usable Xorg session is available. |
| `dummy` | Installs a virtual 1920×1080 X11 display with `xserver-xorg-video-dummy`; LightDM autologin is configured when available. |
| `none` | Installs only the agent. Terminal, files, and metrics remain available; remote desktop is skipped. |

Example:

```bash
curl -fsSL https://bridge.example.com/install.sh | \
  sudo bash -s -- \
    --server https://bridge.example.com \
    --token <JOIN_TOKEN> \
    --mode x11
```

The installer accepts these additional options:

```text
--mode auto|hybrid|wayland|x11|dummy|none
--binary PATH       use a local server-bridge binary
--dry-run           preview changes without modifying the endpoint
--uninstall         remove services, files, and packages added by the installer
```

All VNC services bind to loopback. The endpoint agent is the only process that
connects to them. For headless physical-GPU setups, the hybrid display helper
uses `HDMI-A-2` as a disconnected-output fallback when needed. Some systems
may require this kernel parameter:

```text
video=HDMI-A-1:1920x1080@60e
```

Re-running the installer with an existing
`/etc/server-bridge/agent.json` keeps the enrollment and refreshes the agent,
VNC configuration, and systemd links. The installer uses `systemctl reenable`
for the X11 VNC unit so obsolete target symlinks are removed.

## Endpoint configuration

The agent stores its enrollment configuration at:

```text
/etc/server-bridge/agent.json
```

The file is created with mode `0600`. On connect the agent compares its binary hash with the server's `/download/SHA256SUMS` and atomically replaces itself when a newer build is published, then execs the new binary. Enrollment config is never modified. The agent can also be run manually:

```bash
server-bridge agent \
  --config /etc/server-bridge/agent.json \
  --vnc-addr 127.0.0.1:5900 \
  --shell /bin/bash \
  --shell-user <linux-user> \
  --file-root /
```

Available agent flags:

| Flag | Default | Description |
|---|---|---|
| `--config` | `/etc/server-bridge/agent.json` | Agent configuration path. |
| `--server` | saved config | Server URL during enrollment. |
| `--token` | empty | Enroll using a dashboard join token. |
| `--name` | hostname | Endpoint display name during enrollment. |
| `--vnc-addr` | `127.0.0.1:5900` | Local VNC address. |
| `--shell` | `/bin/bash` | Login shell for terminal sessions. |
| `--shell-user` | enrolling user or agent user | Linux account for terminal sessions. |
| `--file-root` | `/` | Filesystem root exposed to the file browser. |

The installer remembers the user who ran it through `SUDO_USER`, so terminal
sessions normally run as that user instead of root.

### Native capture helper

For H.264 sessions on `amd64` and `arm64`, the agent embeds a Rust helper that
captures Wayland via `zwlr_screencopy_manager_v1` with DMA-BUF (SHM fallback)
or X11 via MIT-SHM, encodes with `libx264`, and streams framed H.264 directly
over a local socket. Wayland capture runs in its own thread with an overlapped
encoder pipeline. The agent sends normalized pointer positions to the helper
over the same IPC socket, and the helper masks the previous/current cursor
rectangles when comparing frames. This keeps pointer-only movement from
triggering encodes even though Wayfire `wlr-screencopy` can still embed the
software cursor with `overlay_cursor=0`; the browser draws the cursor locally.
Non-cursor changes still encode normally. This removes the
`wf-recorder`/`ffmpeg` process, pipe, and
UDP relay from the normal path. Identical frames are skipped, idle capture drops to 10 fps, and a keyframe
is sent only for the first frame, browser PLI/FIR requests, GOP boundaries, or
when content resumes after a long idle gap. Set `WEBRTC_CAPTURE_STATS=1` in the
agent service environment to log CPU, capture, conversion, and encode timings to
the journal every 5 seconds.

The helper is on by default. Set `WEBRTC_CAPTURE_HELPER=0` (or `false`, `off`,
`no`, `legacy`) and restart the agent to use the legacy path as a kill switch:

```bash
sudo systemctl edit server-bridge-agent.service
# Add under [Service]:
# Environment=WEBRTC_CAPTURE_HELPER=0
sudo systemctl restart server-bridge-agent
``` The
agent logs why it fell back and uses the legacy `wf-recorder`/`ffmpeg` path when
the helper is missing, cannot load `libx264`, lacks the compositor protocol or
X11 SHM, or exits before its first frame. VP8/VP9 and `armv7` always use the
legacy path. The helper is packaged inside the agent binary and updated by the
existing hash-verified self-update; enrollment config stays untouched.

## Dashboard

- **Devices** shows online state, last-seen time, hardware metrics, ownership,
  and device management actions.
- **Remote desktop** provides scaling, quality, clipboard copy/paste, and
  fullscreen controls.
- **Terminal** opens a login shell on the endpoint.
- **Files** provides a path-jailed file browser.
- **Groups** controls shared device access and group membership.
- **Users** is available to administrators for account management.
- **Theme** switches between light and dark mode and persists in the browser.

During remote desktop fullscreen, supported browsers can use the Keyboard Lock
API to send keys such as Meta/Win, Alt+Tab, Alt+F4, Ctrl+W, F11, and Escape to
the remote session instead of acting locally. Browser limitations still apply:
OS-level combinations such as `Ctrl+Alt+Delete` and `Win+L` cannot be blocked by
web applications.

## Configuration

Server environment variables:

| Variable | Default | Description |
|---|---|---|
| `ADDR` | `:8080` | HTTP listen address. Docker sets this to `:8082`. |
| `DATABASE_URL` | local PostgreSQL DSN | PostgreSQL connection string. |
| `WEB_DIR` | `web/dist` | Built frontend directory. |
| `SECURE_COOKIES` | `true` | Set to `false` only for local plain HTTP. |
| `ALLOW_REGISTRATION` | `false` | Enables public self-registration. Keep disabled for private deployments. |
| `ADMIN_USERNAME` | empty | Initial administrator username. Used only when no users exist. |
| `ADMIN_PASSWORD` | empty | Initial administrator password; minimum 8 characters. |
| `MAX_UPLOAD_MB` | `75` | Maximum size of one file upload. Set to `0` to disable the application limit. |
| `APP_VERSION` | `v0.7.5` | Version text shown in the web UI. Change `APP_VERSION` in `deploy/.env`, then run `docker compose up -d` to apply without rebuilding. |
| `STUN_URL` | empty | Comma-separated STUN/STUNS URLs supplied to WebRTC peers. |
| `TURN_URL` | empty | Comma-separated TURN/TURNS URLs supplied to WebRTC peers. |
| `TURN_SHARED_SECRET` | empty | coturn `static-auth-secret`; used to mint short-lived per-session TURN credentials. Never sent to browsers. |
| `TURN_TTL` | `600` | TURN credential lifetime in seconds; minimum `60`. |
| `WEBRTC_FORCE_TURN` | `false` | Force `iceTransportPolicy: relay` for testing. Requires `TURN_URL` and `TURN_SHARED_SECRET`. |
| `WEBRTC_FORCE_VNC` | `false` | Runtime kill switch: connect desktop sessions over VNC only. |

## Build and develop

Requirements: Go 1.26+ and Node.js 22+.

Build the backend and agent:

```bash
go build -o bin/server-bridge ./cmd/server-bridge
```

Build the frontend:

```bash
cd web
npm install
npm run build
```

Build the native capture helpers before endpoint binaries (the Docker stage
builds both `amd64` and `arm64` on Debian bookworm):

```bash
docker buildx build --target capture-helper \
  --file deploy/server.Dockerfile \
  --output type=local,dest=internal/agent/helper .
```

Build endpoint binaries:

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  go build -o bin/server-bridge-linux-amd64 ./cmd/server-bridge

GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -o bin/server-bridge-linux-arm64 ./cmd/server-bridge

GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 \
  go build -o bin/server-bridge-linux-armv7 ./cmd/server-bridge
```

Run the test suite:

```bash
go test ./...
bash tests/install_test.sh
```

Run the server locally with PostgreSQL:

```bash
export DATABASE_URL='postgres://server-bridge:server-bridge@localhost:5432/server-bridge?sslmode=disable'
export SECURE_COOKIES=false
go run ./cmd/server-bridge server
```

Run the frontend development server in another terminal:

```bash
cd web
npm run dev
```

Vite serves the frontend locally and proxies `/api` and `/agent` to the local
server.

## DNS troubleshooting

The agent uses Go's resolver and also checks the systemd-resolved stub when
available. If enrollment fails with a DNS timeout, verify resolution from the
endpoint:

```bash
getent ahostsv4 bridge.example.com
```

As a temporary workaround, pin the server address in `/etc/hosts` and restart
the agent:

```bash
echo "<IP> bridge.example.com" | sudo tee -a /etc/hosts
sudo systemctl restart server-bridge-agent
```

## Security notes

- Endpoint agents make outbound connections; VNC is bound to loopback.
- WebRTC signaling uses short-lived, single-use session tickets bound to the authenticated user and device.
- WebRTC media, input, and clipboard travel peer-to-peer or through authenticated coturn; the server only relays signaling.
- TURN shared secret stays on the server; browsers receive only short-lived HMAC credentials. Do not run coturn as an open relay.
- Input and clipboard contents are never logged.
- Device secrets are stored as hashes on the server.
- Passwords use Argon2id.
- Sessions use HTTP-only cookies; keep `SECURE_COOKIES=true` behind TLS.
- Authorization is checked for every VNC, WebRTC signaling, terminal, file, and metrics stream.
- Stream access and device actions are recorded in `audit_log` where implemented.
- Keep the server behind HTTPS and do not expose PostgreSQL publicly.
- Keep `ALLOW_REGISTRATION=false` unless open registration is intentional.

## Project status and scope

Server Bridge currently targets Linux endpoints and a Linux/Docker server. It
supports Wayland and X11 remote desktop paths, but desktop behavior depends on
the endpoint's display manager, session, GPU, and available VNC server.

See [docs/ROADMAP.md](docs/ROADMAP.md) for planned hardening, authentication,
terminal resize, packaging, and release work.

## License

AGPL-3.0. See [LICENSE](LICENSE).
