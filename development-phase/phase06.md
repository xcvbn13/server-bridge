# Phase 06 — Docker Compose Management

**Status:** Implemented
**Dependency:** phase04, phase05
**Tujuan:** mengelola project Docker Compose dari browser.

## Scope

- Deteksi project Compose dari label container:
  - `com.docker.compose.project`
  - `com.docker.compose.service`
  - `com.docker.compose.project.working_dir`
  - `com.docker.compose.project.config_files`
- Endpoint server:
  - `GET /api/devices/{id}/docker/compose` — daftar project, service, status;
  - `GET /api/devices/{id}/docker/compose/{project}` — detail service dan file
    config path;
  - `POST /api/devices/{id}/docker/compose/{project}/action` —
    `up|down|restart|pull|start|stop`;
  - opsional `GET .../logs?service=...&tail=200`.
- Agent menjalankan `docker compose` pada working directory/config file yang
  terdeteksi, dengan argumen tetap dan tanpa shell (`exec.Command` arg list).
- UI:
  - daftar project + status agregat;
  - daftar service per project dengan state dan container;
  - aksi up/down/restart/pull dengan konfirmasi;
  - log per service (read-only di phase ini).
- Project yang tidak bisa diakses (path hilang/permission) ditampilkan dengan
  status error, bukan dianggap tidak ada.

## Keamanan

- Hanya project yang terdeteksi dari label Docker yang boleh dikelola; jangan
  menerima path config arbitrer dari browser.
- Validasi nama project/service dari Docker API; argumen diteruskan sebagai
  slice, tidak pernah lewat shell.
- `up`/`down`/`pull` dapat mengubah banyak container: wajib konfirmasi dan audit
  `docker.compose.action`.
- Batasi durasi command dan output yang dikembalikan; stream log dipisah dari
  response action.

## Acceptance Criteria

- Project Compose yang berjalan terdeteksi beserta service-nya.
- Restart/up/down bekerja pada project uji dan error ditampilkan.
- UI tidak menampilkan project tanpa izin akses.
- Semua aksi tercatat di audit log dengan project, action, dan hasil.

## Test Plan

- Integration test pada host/VM dengan Docker Compose dan project contoh.
- Manual test project dengan 2 service, volume, dan network.
- Test error path config hilang dan Docker daemon mati.
