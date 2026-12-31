# Phase 03 — Service Manager Control & Policy

**Status:** Implemented
**Dependency:** phase02
**Tujuan:** menambah kontrol lifecycle service, enable/disable, dan informasi
policy/dependency dengan konfirmasi yang aman.

## Scope

- Action terstruktur (bukan shell):
  - `POST /api/devices/{id}/services/{unit}/action`
  - body: `{ "action": "start|stop|restart|enable|disable" }`
  - opsional: `{ "action": "reset-failed" }`.
- Agent memanggil method D-Bus systemd yang sesuai, mengembalikan job result dan
  status terbaru; timeout dan error dari systemd diteruskan apa adanya.
- Detail unit menampilkan:
  - restart policy effectif (`Restart=`, `RestartSec=`);
  - dependency: `Requires`, `Wants`, `After`, `Before` (read-only);
  - fragment path dan drop-in path;
  - tombol Start / Stop / Restart / Enable / Disable sesuai state.
- Edit restart policy belum lewat editor bebas. Phase ini hanya menampilkan
  nilai dan menyediakan perubahan terbatas lewat drop-in terdaftar setelah
  review keamanan terpisah.
- UI meminta konfirmasi untuk stop/restart/disable; tombol berstatus pending
  selama request berjalan dan menampilkan error di dekat tombol.
- Tambah audit log aksi: `service.start`, `service.stop`, `service.restart`,
  `service.enable`, `service.disable`.

## Keamanan

- Hanya user dengan `can_manage` yang boleh melakukan action; user dengan akses
  view hanya boleh membaca.
- Tolak action pada unit terlarang atau unit yang sedang dalam transisi bila
  perlu; minimalkan race dengan membaca state terbaru setelah action.
- Rate limit per device/session, misalnya 10 action/menit.
- Tidak ada endpoint untuk menjalankan command arbitrary atau menulis file unit
  bebas.

## Acceptance Criteria

- Start/stop/restart/enable/disable bekerja pada unit uji dan status UI ikut
  berubah setelah refresh.
- Action gagal menampilkan error systemd yang bisa dipahami.
- Semua action tercatat di audit log dengan user, device, unit, dan hasil.
- Request ganda cepat tidak membuat UI stuck atau double-submit.

## Test Plan

- Unit test mapping action → D-Bus method dan validasi permission.
- Integration test dengan fake systemd service atau VM uji.
- Manual test stop/start pada service disposable (mis. `cups`/service tes).
