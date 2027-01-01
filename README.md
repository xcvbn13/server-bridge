# Server Bridge

<p align="center">
  <img src="docs/assets/hero.svg" alt="Animated overview: Browser connects to the Server Bridge server, which signals a Linux endpoint over an outbound tunnel; WebRTC media and input flow directly or through TURN." width="100%">
</p>

<p align="center">
  <img src="docs/assets/badges.svg" alt="Stack: Go 1.26, React and TypeScript, WebRTC, Rust capture helper, PostgreSQL, Docker Compose, AGPL-3.0, self-hosted Linux" width="100%">
</p>

**Server Bridge** gives you browser-based access to Linux workstations, desktops,
servers, and small single-board computers through one self-hosted dashboard.
Managed machines never need inbound ports: each endpoint agent dials out to the
server, and the browser connects through the authenticated tunnel.

> **The core idea:** the server authorizes access and relays signaling. Live
> video, input, and clipboard travel directly between the browser and the
> endpoint agent, or through coturn when a direct ICE path is not available.

## Contents

- [Why Server Bridge?](#why-server-bridge)
- [A session, step by step](#a-session-step-by-step)
- [Architecture](#architecture)
- [What you get](#what-you-get)
- [Requirements](#requirements)
- [Quick start](#quick-start)
  - [1. Deploy the server](#1-deploy-the-server)
  - [2. Configure WebRTC and TURN](#2-configure-webrtc-and-turn)
  - [3. Enroll an endpoint](#3-enroll-an-endpoint)
- [Native capture helper](#native-capture-helper)
- [Endpoint configuration](#endpoint-configuration)
- [Dashboard](#dashboard)
- [Configuration reference](#configuration-reference)
- [Build and develop](#build-and-develop)
- [DNS troubleshooting](#dns-troubleshooting)
- [Security notes](#security-notes)
- [Project status and scope](#project-status-and-scope)
- [License](#license)

## Why Server Bridge?

| Outbound-only endpoints | Browser-native control | Self-hosted by design |
|---|---|---|
| Each Linux endpoint opens one outbound WebSocket to the server. No port forwarding, VPN, or public listener on the managed machine. | Remote desktop uses WebRTC with H.264/VP9/VP8, noVNC fallback, TURN relay, DataChannel input, clipboard sync, scaling, quality controls, and live stats. | Users, devices, groups, permissions, sessions, and audit records live in your PostgreSQL database. The deployment ships with Docker Compose and self-hosted Linux binaries. |

The agent also carries an interactive terminal, path-jailed file browser, and
on-demand hardware metrics over the same outbound connection. Enrollment tokens
are single-use and expire after 24 hours. Agents update themselves from the
server's published binary checksum while keeping their enrollment config
intact.

## A session, step by step

<p align="center">
  <img src="docs/assets/session-flow.svg" alt="Animated four-step session flow: browser opens a session, server authorizes and signals through the agent tunnel, browser and agent negotiate WebRTC, then video, input, clipboard, terminal, and files run without server media." width="100%">
</p>

1. **Open the dashboard.** The browser signs in and requests a device session
   over HTTPS/WSS.
2. **Authorize and signal.** The server checks ownership and group access,
   opens a stream through the agent's outbound yamux tunnel, and relays SDP/ICE
   signaling.
3. **Connect peers.** Browser and agent negotiate WebRTC ICE candidates. Media
   uses a direct path when possible, or coturn TURN relay when direct ICE
   fails.
4. **Work live.** Video, input, and clipboard use WebRTC; terminal, files, and
   metrics use multiplexed streams over the agent tunnel. The server does not
   carry WebRTC media.

Desktop sessions automatically fall back to VNC when ICE, the capability
handshake, or media capture fails. Older agents without the WebRTC capability
handshake also use VNC fallback.

## Architecture

```mermaid
flowchart LR
    B["Browser"]
    S["Server Bridge server"]
    P[("PostgreSQL")]
    A["Linux endpoint agent"]
    D["Wayland / X11 desktop"]
    T["PTY terminal · files · metrics"]
    C["coturn TURN relay"]

    B -->|"HTTPS / WSS"| S
    S --- P
    S <-->|"signaling over outbound WSS + yamux"| A
    A --> D
    A --> T
    B <-->|"WebRTC media · input · clipboard (P2P)"| A
    B -.->|"TURN when direct ICE fails"| C
    C -.-> A
```

The server stores users, devices, ownership, sessions, groups, and audit
records in PostgreSQL. Each endpoint keeps one outbound WebSocket connection
to the server and multiplexes VNC, terminal, file, and metrics streams over
that connection using yamux. WebRTC signaling uses the same authenticated
yamux tunnel, while video, input, and clipboard data channel traffic go
directly between browser and agent — or through coturn when direct ICE fails.
The server does not carry WebRTC media.

Authorization is checked when every stream is opened. A user can access a
device when one of these rules matches:

```text
administrator                         → allowed
device.owner_user == user             → allowed
device.owner_group contains user      → allowed
otherwise                             → denied
```

Device management requires administrator access, personal ownership, or
ownership of the device's group. Regular group members can use shared devices
but cannot rename or delete them.

The device latency endpoint `GET /api/devices/{id}/latency` reports
server-to-agent RTT. Measure browser-to-server latency separately with browser
DevTools or a WebSocket ping.

## What you get

| Area | Capabilities |
|---|---|
| **Remote desktop** | WebRTC streaming with H.264/VP9/VP8, automatic noVNC fallback, TURN relay support, DataChannel input, clipboard copy/paste, adaptive quality, reconnect handling, live connection stats, scaling controls, captured remote cursor, and fullscreen keyboard capture where Keyboard Lock is supported. |
| **Terminal and files** | Interactive terminal through an agent-side PTY. Remote file browser with upload, download, folder creation, and deletion, jailed to the configured file root. |
| **Observability** | On-demand CPU, memory, swap, temperature, disk, and uptime metrics for each device. |
| **Access control** | Single-use device enrollment tokens that expire after 24 hours; personal devices and shared device groups; role-based access for administrators, device owners, and group members; device rename, deletion, and ownership changes; user administration for creating users and administrators, resetting passwords, and deleting accounts. |
| **Fleet lifecycle** | Device overview with online state and last-seen time; self-hosted installer and prebuilt Linux endpoint binaries; automatic agent updates from the server's published checksum while enrollment config stays intact. |
| **Interface** | Light and dark themes persisted in the browser; desktop controls for scaling, quality, clipboard, and fullscreen. |

Fullscreen keyboard capture allows supported browsers to send Meta/Win,
Alt+Tab, Alt+F4, Ctrl+W, F11, and Escape to the remote session instead of
acting locally. OS-level combinations such as `Ctrl+Alt+Delete` and `Win+L`
cannot be blocked by web applications.

## Requirements

### Server

- Linux host or VPS.
- Docker and Docker Compose.
- PostgreSQL 16 is provided by the Compose deployment.
- A hostname and reverse proxy for production HTTPS/WSS access.

The included Compose setup binds the application to `127.0.0.1:8082`. Put a
TLS-capable reverse proxy such as Caddy or nginx in front of it and enable
WebSocket proxying, including `/api/devices/{id}/webrtc` signaling. Disable
proxy buffering and WebSocket compression; VNC framebuffer data is already
encoded. Keep HTTP keepalive enabled.

### Linux endpoint

- Linux with outbound HTTPS/WSS access to the Server Bridge server.
- Root access for the installer.
- Debian-based distribution for the one-shot installer.
- A supported desktop stack when remote desktop is required:
  - Wayland with `labwc`, `wayfire`, or `weston`.
  - X11 with Xorg.
  - A desktop session and LightDM for the dummy-display mode.

The agent supports `amd64`, `arm64`, and `armv7` Linux builds. An endpoint can
be a desktop computer, workstation, server with a graphical session, virtual
machine, or ARM device.

## Quick start

### 1. Deploy the server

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
APP_VERSION=v0.7.5-2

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

The database schema is created and updated automatically when the server
starts. The first administrator is created only when the database has no users
and `ADMIN_USERNAME` and `ADMIN_PASSWORD` are set.

Open the public HTTPS URL after configuring the reverse proxy. Public
registration is disabled by default; administrators create accounts from the
**Users** page.

### 2. Configure WebRTC and TURN

Desktop sessions use WebRTC by default and fall back to VNC automatically when
ICE, the capability handshake, or media capture fails. The Compose deployment
includes coturn. Set these values in `deploy/.env`:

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
both `TURN_URL` and `TURN_SHARED_SECRET` — the server refuses to start
otherwise.

coturn uses host networking, so open these ports on the server firewall and
make sure nothing else occupies them:

- `3478/udp` and `3478/tcp` — TURN/STUN.
- `443/tcp` — TURN over TLS. Place `fullchain.pem` and `privkey.pem` in
  `deploy/turn/certs/` (see the README there).
- `49160-49200/udp` — TURN relay port range.

Verify forced relay with `WEBRTC_FORCE_TURN=true docker compose up -d app`,
then check that the desktop status bar shows an ICE candidate pair with
`relay`. Revert to `false` for normal direct-or-relay operation.

`WEBRTC_FORCE_VNC=true` is a runtime debugging switch: `/api/client-config`
tells the frontend to connect with VNC first and skip WebRTC. It does not
require a server rebuild.

Clipboard sync from device to host happens only on an explicit **Copy** action
or Ctrl/Cmd+C in the remote session, never from text selection. New agents use
the WebRTC DataChannel with the HTTP clipboard endpoint as fallback; input and
clipboard contents are never logged.

### 3. Enroll an endpoint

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

The enrollment token is single-use and expires after 24 hours. After
enrollment, the endpoint agent is installed as a systemd service and
reconnects automatically after restarts.

To enroll a device directly into a group, create the join token from that
group's page. An already-enrolled personal device can also be moved into a
group from the dashboard without enrolling it again.

#### Installer modes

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

Example with an explicit mode:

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
uses `HDMI-A-2` as a disconnected-output fallback when needed. Some systems may
require this kernel parameter:

```text
video=HDMI-A-1:1920x1080@60e
```

Re-running the installer with an existing `/etc/server-bridge/agent.json`
keeps the enrollment and refreshes the agent, VNC configuration, and systemd
links. The installer uses `systemctl reenable` for the X11 VNC unit so obsolete
target symlinks are removed.

## Native capture helper

<p align="center">
  <img src="docs/assets/capture-pipeline.svg" alt="Animated capture pipeline: Wayland or X11 frames enter the Rust capture helper, are diffed, encoded with x264 when content changes, and sent as RTP to the browser, which hides its local cursor over the captured cursor." width="100%">
</p>

For H.264 sessions on `amd64` and `arm64`, the agent embeds a Rust helper that
captures Wayland via `zwlr_screencopy_manager_v1` with DMA-BUF (SHM fallback)
or X11 via MIT-SHM, encodes with `libx264`, and streams framed H.264 directly
over a local socket. Wayland capture runs in its own thread with an overlapped
encoder pipeline.

Capture frames include the remote cursor: Wayland requests cursor overlay with
`capture_output(1, ...)`, and X11 overlays the cursor with XFixes. The browser
hides its local cursor over the WebRTC video (`cursor: none`), so only the
cursor captured in the frame is visible. Frame diff compares the full frame,
including cursor pixels; pointer-only movement therefore triggers an encode.
No cursor scrubber or cursor-position masking is used. `overlay_cursor=0` is
not reliable on Wayfire outputs without a hardware cursor plane such as
`NOOP-1`, which still embed the software cursor in every captured frame.

The helper removes the `wf-recorder`/`ffmpeg` process, pipe, and UDP relay from
the normal path. Identical frames are skipped, idle capture drops to 10 fps,
and a keyframe is sent only for the first frame, browser PLI/FIR requests, GOP
boundaries, or when content resumes after a long idle gap.

x264 uses explicit low-memory settings (`ref=1`, no B-frames or lookahead) and
reuses packet buffers between frames. The two-slot DMA-BUF pipeline is kept for
1080p60 headroom: one-slot DMA-BUF or SHM saved about 8 MB RSS in testing but
reduced active throughput, so neither is the default.

Damage-region optimization is deferred. Wayfire and xdg-desktop-portal-wlr
expose `copy_with_damage` and wlr-screencopy v3 damage events, but the current
x264 path still encodes full frames; partial tile or delta updates need a new
codec/transport pipeline. Pointer-only movement currently triggers a full frame
encode because the captured cursor is part of the frame.

Set `WEBRTC_CAPTURE_STATS=1` in the agent service environment to log CPU,
capture, conversion, and encode timings to the journal every 5 seconds. The
memory and damage-region audit is documented in
[development-phase/phase12.md](development-phase/phase12.md).

The helper is on by default. Set `WEBRTC_CAPTURE_HELPER=0` (or `false`, `off`,
`no`, `legacy`) and restart the agent to use the legacy path as a kill switch:

```bash
sudo systemctl edit server-bridge-agent.service
# Add under [Service]:
# Environment=WEBRTC_CAPTURE_HELPER=0
sudo systemctl restart server-bridge-agent
```

The agent logs why it fell back and uses the legacy `wf-recorder`/`ffmpeg` path
when the helper is missing, cannot load `libx264`, lacks the compositor
protocol or X11 SHM, or exits before its first frame. VP8/VP9 and `armv7`
always use the legacy path. The helper is packaged inside the agent binary and
updated by the existing hash-verified self-update; enrollment config stays
untouched.

## Endpoint configuration

The agent stores its enrollment configuration at:

```text
/etc/server-bridge/agent.json
```

The file is created with mode `0600`. On connect the agent compares its binary
hash with the server's `/download/SHA256SUMS` and atomically replaces itself
when a newer build is published, then execs the new binary. Enrollment config
is never modified. The agent can also be run manually:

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

## Configuration reference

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
| `APP_VERSION` | `v0.7.5-2` | Version text shown in the web UI. Change `APP_VERSION` in `deploy/.env`, then run `docker compose up -d` to apply without rebuilding. |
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
