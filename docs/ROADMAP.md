# Roadmap

Decisions are locked here so implementation never needs to stop and ask.
Status: **v0.1 core complete** — the whole flow works end to end.

## Done

- **P1 Foundation** — Go server + agent, Postgres schema, register/login
  (argon2), join tokens, enroll, presence, device list.
- **P2 Remote desktop** — noVNC ↔ loopback `wayvnc`/`x11vnc`, per-stream authz.
- **P3 Groups + RBAC** — create groups, add/remove members by email, group-scoped
  join tokens, one `allowed()` rule (admin / owner-user / group member).
- **P4 Terminal** — browser xterm.js ↔ server relay ↔ agent PTY login shell.
- **P5 Files** — list, download, upload, mkdir, delete over the tunnel with a
  path jail, no external filebrowser dependency.
- **P6 Installer driver** — `install.sh` auto-detects Wayland/X11, configures a
  loopback-only VNC server, enrolls, installs systemd units.

## Network optimization

- WebSocket relay disables per-message compression for already-encoded VNC data.
- Agent yamux keepalive stays enabled on both sides.
- `GET /api/devices/{id}/latency` measures server-to-agent RTT.
- Deployment remains relay-first. WebRTC direct media/input path is deferred until signaling, authorization, ICE policy, and relay fallback are specified.

## Next, in order

1. **Device management** — rename, delete, rotate secret/re-enroll. API + UI.
2. **Terminal resize** — control frame for xterm cols/rows → PTY `TIOCSWINSZ`;
   configurable shell user.
3. **Hardening** — rate-limit auth, WebSocket `Origin` allow-list, per-device
   concurrent-session cap, audit log viewer.
4. **Auth** — TOTP, OIDC, lock registration after first admin.
5. **Multi-user on device** — map server users to Pi users (per-user shell), or
   per-user `authorized_keys`. Today a group shares the agent's PTY shell.
6. **Release pipeline** — tag `v*` → GitHub release with
   `server-bridge-linux-{amd64,arm64,armv7}` (workflow present), checksums.
7. **Packaging** — systemd sandboxing for the agent, optional `.deb`.
8. **Tests in CI** — `go test ./...`, `web build`, `install.sh --dry-run`.

## Non-goals

- WebRTC / TURN. VNC over the agent tunnel is enough.
- Storing user private keys on the server.
- Non-Linux agents.

## Locked decisions

| Area | Choice |
|---|---|
| Language | Go, single binary `server-bridge` with `server`/`agent` subcommands |
| Web | React + Vite + TypeScript |
| Server DB | Postgres |
| Agent storage | JSON config `/etc/server-bridge/agent.json` (0600) |
| Transport | one outbound WSS + yamux multiplex |
| Desktop | noVNC ↔ `wayvnc` (Wayland) / `x11vnc` (X11), loopback only |
| Terminal | agent-side PTY shell, not sshd |
| Files | JSON-over-yamux protocol, path-jailed |
| License | AGPL-3.0 |
