# Phase 04 — Docker Management Core (Container)

**Status:** Implemented
**Dependency:** phase02
**Tujuan:** mengelola container Docker dari halaman detail device.

## Scope

- Agent mendeteksi Docker Engine via Unix socket `/var/run/docker.sock` dan
  memakai Docker Engine HTTP API (langsung atau client Go resmi). Jika socket
  tidak ada/tidak bisa diakses, modul berstatus `unavailable`.
- Endpoint server:
  - `GET /api/devices/{id}/docker/overview` — versi, jumlah container/image,
    status daemon;
  - `GET /api/devices/{id}/docker/containers?all=1` — list container ringkas;
  - `GET /api/devices/{id}/docker/containers/{cid}` — inspect;
  - `GET /api/devices/{id}/docker/containers/{cid}/logs?tail=200&since=...` —
    stdout/stderr container;
  - `GET /api/devices/{id}/docker/containers/{cid}/stats` — snapshot CPU, memory,
    network, block I/O;
  - `POST /api/devices/{id}/docker/containers/{cid}/action` —
    `start|stop|restart|pause|unpause`.
- UI tab Docker:
  - list container dengan nama, image, state, status, port;
  - filter running/all dan search;
  - aksi lifecycle dengan konfirmasi untuk stop/restart;
  - panel inspect (image, command, mounts, env yang di-redact, network, restart
    policy, health);
  - panel logs dengan refresh/manual scroll;
  - resource usage per container (CPU%, memory used/limit, net I/O, block I/O).

## Keamanan

- Jangan pernah mengirim environment variable yang terlihat secret tanpa redact
  (key mengandung `PASS`, `TOKEN`, `SECRET`, `KEY`).
- Action container hanya `can_manage`; read untuk user dengan akses device.
- Validasi container ID/name; jangan biarkan path traversal di ID.
- Batasi ukuran log dan kecepatan polling stats.
- Audit: `docker.container.action`, `docker.inspect`, `docker.logs`.

## Acceptance Criteria

- Daftar container dan status tampil benar untuk host dengan banyak container.
- Start/stop/restart/pause/unpause bekerja dan state UI diperbarui.
- Inspect tidak membocorkan secret environment.
- Docker tidak terpasang → UI menampilkan penjelasan tanpa error global.
- Logs bisa dibuka dan dibatasi jumlah barisnya.

## Test Plan

- Unit test redaction env dan parser response Docker API.
- Integration test memakai Docker Engine di VM/CI dengan container dummy.
- Manual test pause/unpause dan inspect pada container disposable.
