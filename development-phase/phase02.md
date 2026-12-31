# Phase 02 — Agent Management RPC & Service Manager Read

**Status:** Implemented
**Dependency:** phase01
**Tujuan:** membuat fondasi RPC manajemen dan kemampuan baca systemd service.

## Scope

## Agent RPC

- Tambahkan stream kind baru, misalnya `manage`, dengan JSON Lines:
  - request: `{ "id": "...", "op": "services.list", "args": {...} }`
  - response: `{ "id": "...", "ok": true, "data": ... }` atau `{ "ok": false, "error": "..." }`.
- Satu stream dapat melayani beberapa request berurutan; timeout per request
  dan batas ukuran response.
- Implementasi agent membaca systemd lewat D-Bus (`org.freedesktop.systemd1`)
  atau `systemctl` dengan argumen tetap. Utamakan D-Bus untuk menghindari parsing
  output shell.
- Server menambahkan helper proxy `/api/devices/{id}/services...` yang memanggil
  `authorizeDevice` lalu membuka stream `manage`.

## Service Manager Read

- `GET /api/devices/{id}/services` — daftar unit systemd:
  `name`, `load_state`, `active_state`, `sub_state`, `description`, `enabled`.
- `GET /api/devices/{id}/services/{unit}` — status detail:
  `ActiveState`, `SubState`, `UnitFileState`, `MainPID`, `ExecMainStartTimestamp`,
  `FragmentPath`, `MemoryCurrent`, `CPUUsageNSec`.
- `GET /api/devices/{id}/services/{unit}/logs?lines=200&since=...` — journal unit
  dalam format teks/JSON terstruktur.

## UI

- Di halaman detail, tambahkan section/tab Service Manager.
- Tampilkan tabel unit dengan filter/search, status badge, tombol refresh.
- Klik unit membuka panel detail + preview log journal.
- Jika systemd tidak tersedia (container/non-systemd), tampilkan state
  `unavailable` dengan alasan dari agent.

## Keamanan

- Semua endpoint wajib login dan lolos `authorizeDevice`.
- Validasi nama unit dengan pola allowlist `^[A-Za-z0-9@._:-]+$`.
- Batasi jumlah baris log dan ukuran response; redact environment/secret.
- Audit pembacaan status/log dengan `open:services` atau event per aksi.

## Acceptance Criteria

- Daftar unit muncul di detail device dalam < 2 detik untuk host dengan ~100 unit.
- Detail unit menampilkan state dan log terbaru.
- Device offline mengembalikan error jelas dan UI tidak freeze.
- Tidak ada shell injection pada nama unit atau parameter log.

## Test Plan

- Unit test parser D-Bus/systemd dan validasi nama unit.
- Integration test server↔agent dengan fake stream.
- Manual di Debian/Pi (systemd) dan environment tanpa systemd.
