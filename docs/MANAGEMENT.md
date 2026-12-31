# Management Modules (Services, Processes, Docker, Logs)

Modul manajemen berjalan lewat agent RPC terstruktur di atas tunnel yamux yang
sudah ada. Browser tidak pernah terhubung langsung ke Docker socket, systemd,
atau filesystem host. Semua endpoint wajib login dan memeriksa akses perangkat.

## Permission

- Read (daftar/detail/log/stat): user yang punya akses ke perangkat
  (`authorizeDevice`).
- Mutasi (service action, process kill, Docker action/create/remove, Compose
  action): hanya device owner, group owner, atau admin (`can_manage`).
- Semua akses dan mutasi dicatat di audit log (`open:services`,
  `open:processes`, `open:docker`, `open:logs`, `docker.*`, `service.*`,
  `process.kill`).

## Agent requirements

- **Service Manager**: agent host butuh `systemctl` dan `journalctl` dengan akses
  yang cukup (biasanya root/service manager). Unit name divalidasi allowlist
  sebelum dipakai sebagai argumen `exec.Command`; tidak ada shell.
- **Process Manager**: agent membaca `/proc` langsung (tanpa shell). Data:
  PID, PPID, name, user, command, CPU%, RAM, state, threads. CPU adalah rata-rata
  sejak request sebelumnya; request pertama mengambil sample singkat 100ms.
  Kill hanya menerima PID > 1 dan signal allowlist `TERM`/`KILL`; agent menolak
  membunuh dirinya sendiri. Jika agent bukan root, proses milik user lain bisa
  mengembalikan `permission denied`.
- **Docker**: butuh akses ke `/var/run/docker.sock` atau `DOCKER_HOST` yang
  di-set untuk service agent. Mendukung Unix socket (`unix:///path`) dan TCP
  (`http://host:port`). Timeout command dan batas ukuran response diterapkan.
- **Compose**: membutuhkan plugin `docker compose` dan working directory project
  yang dapat diakses. Project/service hanya berasal dari label container
  (`com.docker.compose.*`); browser tidak bisa memasok path config.
- **Log Explorer**: system/app membaca journald; Docker membaca log container
  (maksimal 20 container per query/live stream); Nginx hanya membaca file
  `*.log` reguler di `/var/log/nginx` dan menolak symlink/path traversal.
- Versi Linux `amd64`/`arm64` adalah target utama. Jika tool tidak tersedia,
  modul mengembalikan error yang ditampilkan di UI tanpa mengganggu
  desktop/terminal/files.

## Process Manager endpoints

- `GET /api/devices/{id}/processes` — daftar proses (`processes`), butuh akses
  baca ke perangkat.
- `POST /api/devices/{id}/processes/{pid}/kill` — body
  `{"signal":"TERM"}` atau `{"signal":"KILL"}`; butuh `can_manage`, dibatasi
  rate limit, dan dicatat sebagai `process.kill`.

## Live log stream

- WebSocket: `GET /api/devices/{id}/logs/stream?source=system|app|docker|nginx&level=all|info|warn|error&q=...&cursor=<rfc3339>`.
- Browser reconnect otomatis setelah 3 detik memakai timestamp terakhir.
- Menutup tab/stream menutup yamux stream dan menghentikan proses follow di
  agent (`journalctl -f`, `tail -F`, atau HTTP follow Docker).
- Buffer browser dibatasi 1000 entry.

## Kill switch / rollout

Set di environment server:

```
MANAGEMENT_MODULES=false
```

Nilai `0`, `false`, `off`, `no`, `disabled` menonaktifkan seluruh endpoint
manajemen (Services, Processes, Docker, Compose, Logs, live stream) dan mengembalikan
HTTP 503. Desktop WebRTC/VNC, terminal, files, auth, dan perangkat tetap
berjalan normal. Default: aktif. Restart container server setelah mengubah env.

## Troubleshooting

- `docker unavailable`: cek `DOCKER_HOST` dan izin service agent ke socket.
- `permission denied` saat service action: cek user/permission agent terhadap
  systemd/journald.
- `permission denied` saat process kill: agent butuh izin yang cukup terhadap
  proses target (biasanya berjalan sebagai root).
- `nginx` kosong: pastikan file log ada di `/var/log/nginx` dan bukan symlink.
- `stream tidak mengalir`: cek koneksi WebSocket/proxy dan status device online;
  `journalctl -f -n 20 -o json` harus berjalan di host agent.
- `management modules disabled`: kill switch `MANAGEMENT_MODULES` sedang aktif.
