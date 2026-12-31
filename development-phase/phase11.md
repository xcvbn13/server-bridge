# Phase 11 — Linux Process Manager

**Status:** Implemented
**Dependency:** phase02 management RPC
**Tujuan:** menampilkan proses Linux dan resource usage di tab Overview, dengan
sort CPU/RAM, process tree, user, dan kill process.

## Scope

- Agent RPC `processes.list` membaca `/proc` tanpa shell: PID, PPID, name, user,
  command, CPU%, RAM, state, threads. CPU memakai delta antar-request; sample
  pertama menunggu 100ms.
- Agent RPC `processes.kill` menerima PID > 1 dan signal `TERM`/`KILL`, menolak
  PID 1 dan PID agent sendiri.
- Server endpoint `GET /api/devices/{id}/processes` (akses baca perangkat) dan
  `POST /api/devices/{id}/processes/{pid}/kill` (`can_manage`, rate limit,
  audit `process.kill`).
- UI `ProcessManager` di Overview di bawah Device overview: daftar proses,
  search, sort CPU/RAM, tampilan Flat/Tree, kolom user, RAM, CPU, command,
  tombol Kill dengan konfirmasi, auto-refresh 3 detik, status offline/loading/
  error, dan layout responsif.

## Test Plan

- Unit test parser `/proc/[pid]/stat`, UID, command, signal allowlist, dan
  penolakan PID/signal tidak aman.
- Unit test rate limit dan validasi PID server.
- `go test ./...`, `go vet ./...`, dan build web (`npm run build`).
- Verifikasi live di perangkat online + browser.
