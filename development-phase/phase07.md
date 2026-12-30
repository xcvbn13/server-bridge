# Phase 07 — Log Explorer Core

**Status:** Implemented
**Dependency:** phase02 (RPC/log foundation)
**Tujuan:** menyediakan pencarian log terpusat dari system, aplikasi, Docker,
dan Nginx di halaman detail device.

## Scope

- Sumber log:
  - `system` — journald seluruh system (filter unit opsional);
  - `app` — journal unit agent/aplikasi terdaftar (mis. `server-bridge-agent`);
  - `docker` — log container Docker (butuh phase04);
  - `nginx` — file log Nginx dari allowlist path (mis. `/var/log/nginx/*.log`).
- Endpoint:
  - `GET /api/devices/{id}/logs?source=...&level=...&q=...&since=...&until=...&limit=...&cursor=...`
  - Agent mengembalikan log terstruktur: timestamp, source, level, unit/container,
    message, metadata ringan.
- Normalisasi level: INFO, WARN, ERROR (mapping syslog priority/journal/Docker).
- Filter pencarian keyword server-side di agent; batasi waktu dan jumlah baris.
- UI Log Explorer:
  - tab/sumber log;
  - filter level (All/INFO/WARN/ERROR) dan input keyword;
  - pilihan rentang waktu/tail;
  - daftar log dengan timestamp, level badge, source, message;
  - copy baris, refresh, dan pagination/load older tanpa freeze.

## Keamanan

- Path log Nginx hanya dari allowlist direktori dan validasi `filepath.Clean`;
  tolak symlink/escape path.
- Batasi `limit` maksimum (mis. 1000 baris) dan ukuran payload per request.
- Redact secret umum sebelum mengirim log ke browser? Minimal jangan menampilkan
  environment; untuk log aplikasi tetap tampilkan apa adanya dengan catatan.
- Akses baca mengikuti `authorizeDevice`; audit `open:logs`.
- Hindari mengirim perintah shell mentah ke agent; semua query terstruktur.

## Acceptance Criteria

- Filter source, level, keyword, dan waktu bekerja konsisten.
- Hasil kosong dan error sumber log ditampilkan jelas.
- Request besar dibatasi dan tidak membuat agent/server OOM.
- Log Nginx path traversal ditolak oleh test.

## Test Plan

- Unit test parser/normalizer journal, Docker log, Nginx text.
- Integration test endpoint dengan fake stream dan fixture log.
- Manual di device dengan journald, Docker, dan Nginx.
