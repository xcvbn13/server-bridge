# Phase 08 — Log Explorer Live Streaming & Hardening

**Status:** Implemented (capability handshake flags deferred; UI detects availability via endpoint errors)
**Dependency:** phase07
**Tujuan:** menambah live log streaming via WebSocket dan menyelesaikan
hardening/rollout seluruh modul manajemen.

## Scope

## Live Streaming

- WebSocket endpoint:
  `GET /api/devices/{id}/logs/stream?source=...&level=...&q=...`
  (upgrade WebSocket setelah auth/authorize).
- Agent menjalankan journal follow / Docker logs follow / `tail -f` terkontrol
  untuk Nginx, lalu mengirim JSON Lines ke server.
- Server meneruskan event ke browser dan menangani:
  - heartbeat/ping dan timeout;
  - batas backpressure: ring buffer per sesi, drop/beri sinyal jika browser
    lambat;
  - reconnect otomatis dengan cursor timestamp terakhir;
  - stop stream saat user menutup tab/sesi atau device disconnect.
- UI: tombol Start/Stop live, indikator connected/reconnecting, auto-scroll
  dengan opsi pause, batas buffer di browser.

## Hardening & Rollout

- Review keseluruhan endpoint manajemen:
  - authz per endpoint (`authorizeDevice` + `can_manage` untuk mutasi);
  - audit log untuk semua operasi mutasi dan pembukaan stream;
  - rate limit action dan pembatasan ukuran response/body;
  - CSRF/origin check konsisten dengan endpoint WebSocket yang ada;
  - timeout dan cancellation context server→agent.
- Tambah capability flag di agent handshake untuk menandai modul yang tersedia
  (systemd/docker/logs) agar UI tidak menebak.
- Feature flag opsional (`WEBRTC/ MANAGEMENT_MODULES` atau env server) untuk
  rollout bertahap; default tetap aman.
- Dokumentasi operator: permission, socket Docker, systemd D-Bus, path log,
  troubleshooting dan kill switch.

## Acceptance Criteria

- Live log streaming berjalan stabil minimal 10 menit tanpa pertumbuhan memory
  liar di agent/server/browser.
- Menutup tab menghentikan proses follow di agent.
- Semua operasi mutasi ditolak untuk user tanpa `can_manage`.
- Test keamanan dasar (path traversal, unit injection, akses device lain,
  response terlalu besar) lulus.
- Rollback/kill switch terdokumentasi dan tidak memengaruhi desktop/terminal.

## Test Plan

- Soak test streaming dengan log sintetis berkecepatan tinggi.
- Test reconnect setelah koneksi putus dan device offline.
- Audit test: aksi mutasi tercatat lengkap.
- Manual end-to-end di Pi/Debian/X11 device dengan systemd, Docker, dan Nginx.
