# Roadmap

Decisions are locked here so implementation never needs to stop and ask.
Status: **v0.5.3 Phase 2 capture stability** — WebRTC primary with VNC fallback, TURN relay, hash-verified agent self-update, and stabilized Pi capture.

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
- **P7 WebRTC transport** — WebRTC primary desktop transport with automatic VNC
  fallback; server-relayed signaling over the yamux tunnel with single-use
  session tickets; SDP/candidate validation and signaling rate limits;
  capability handshake with old-agent fallback; ICE/TURN with coturn REST
  credentials and force-TURN testing; H.264/VP9/VP8 capture, quality/FPS/scale
  controls, adaptive bitrate, reconnect/ICE restart, and live stats; reliable
  input and unordered pointer DataChannels; clipboard over the DataChannel with
  HTTP fallback and explicit Copy-only device-to-host sync.
- **P8 Agent auto-update** — agents compare their running binary hash against
  the server's embedded `SHA256SUMS` after connecting, download the matching
  architecture binary, verify it, atomically replace `/usr/local/bin/server-bridge`,
  and exec the new binary without touching enrollment config.
- **P9 Capture performance** — wall-clock RTP timestamps across capture restarts,
  no capture restarts on backlog/feedback, paced keyframe bursts, larger NACK
  buffer, four x264 threads, and browser jitter-buffer/clipboard tuning.
- **P10 Native capture helper** — Rust helper embedded in `amd64`/`arm64`
  agents captures Wayland (`wlr-screencopy`) or X11 (MIT-SHM), converts BGRA to
  I420, encodes H.264 with `libx264`, and streams framed Annex-B over an inherited
  socket with no capture queue. Legacy `wf-recorder`/`ffmpeg` stays as the
  fallback; the helper is enabled by default and `WEBRTC_CAPTURE_HELPER=0`
  disables it.

## Network optimization

- WebSocket relay disables per-message compression for already-encoded VNC data.
- Agent yamux keepalive stays enabled on both sides.
- `GET /api/devices/{id}/latency` measures server-to-agent RTT.
- WebRTC is the primary desktop transport; media, input, and clipboard stay
  peer-to-peer or relay through coturn. The server remains media-free and only
  relays WebRTC signaling over the authenticated yamux stream.
- VNC over the agent tunnel is the automatic fallback when WebRTC fails, when
  the agent lacks the capability handshake, or when `WEBRTC_FORCE_VNC=true`.

## Next, in order

1. **Native capture rollout** — measure latency/CPU on Wayland and X11 devices,
   then decide whether to enable the helper by default; keep the legacy fallback.
2. **Device management** — rename, delete, rotate secret/re-enroll. API + UI.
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

- Storing user private keys on the server.
- Non-Linux agents.

## Locked decisions

| Area | Choice |
|---|---|
| Language | Go, single binary `server-bridge` with `server`/`agent` subcommands |
| Web | React + Vite + TypeScript |
| Server DB | Postgres |
| Agent storage | JSON config `/etc/server-bridge/agent.json` (0600) |
| Transport | one outbound WSS + yamux multiplex; WebRTC signaling over yamux, media P2P/TURN |
| Desktop | WebRTC primary; noVNC fallback to `wayvnc` (Wayland) / `x11vnc` (X11), loopback only |
| Terminal | agent-side PTY shell, not sshd |
| Files | JSON-over-yamux protocol, path-jailed |
| License | AGPL-3.0 |
