# Server Bridge

Self-hosted remote access for Linux endpoints.

Server Bridge provides browser-based access to Linux workstations, desktops,
servers, and small single-board computers through one web dashboard. It does
not require inbound ports on managed machines: each endpoint agent opens an
outbound WebSocket connection to the Server Bridge server.

## Features

- Browser-based remote desktop through noVNC.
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

## Architecture

```text
                         HTTPS / WSS
Browser ───────────────────────────────► Server Bridge server
  │                                           │
  │ noVNC, terminal, files, metrics           │ auth, RBAC, relay, Postgres
  │                                           │
  └───────────────────────────────────────────┘
                          outbound WSS
                             │
                             ▼
                    Linux endpoint agent
                    VNC, PTY, filesystem, metrics
```

The server stores users, devices, ownership, sessions, groups, and audit
records in PostgreSQL. Each endpoint keeps one outbound WebSocket connection
to the server and multiplexes VNC, terminal, file, and metrics streams over
that connection using yamux.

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
WebSocket proxying. Disable proxy buffering and WebSocket compression; VNC
framebuffer data is already encoded. Keep HTTP keepalive enabled. The endpoint
`GET /api/devices/{id}/latency` reports server-to-agent RTT; measure
browser-to-server separately with browser DevTools or a WebSocket ping.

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

The file is created with mode `0600`. The agent can also be run manually:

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
| `APP_VERSION` | `v0.3.0-11 [show app version from ENV]` | Version text shown in the web UI. Change `APP_VERSION` in `deploy/.env`, then run `docker compose up -d` to apply without rebuilding. |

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
- Device secrets are stored as hashes on the server.
- Passwords use Argon2id.
- Sessions use HTTP-only cookies; keep `SECURE_COOKIES=true` behind TLS.
- Authorization is checked for every VNC, terminal, file, and metrics stream.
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
