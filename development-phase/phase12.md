# Phase 12 — Desktop Capture Pointer Separation & Memory/Damage Audit

**Status:** Partial (software cursor exclusion implemented; damage tiles deferred)
**Dependency:** phase10 native Wayland DMA-BUF pipeline
**Tujuan:** menghilangkan lonjakan CPU saat pointer bergerak dan memeriksa
peluang penghematan RAM/damage region tanpa menurunkan target 1080p60.

## Scope

- Browser menampilkan cursor lokal di atas video desktop (`cursor: default`);
  helper X11 tidak lagi menggambar overlay cursor XFixes. Helper Wayland memakai
  `capture_output(0, ...)`, tetapi Wayfire 0.7.5 tetap menyertakan software
  cursor di frame. Agent mengirim posisi pointer ternormalisasi (`SBPO`) lewat
  IPC helper, termasuk posisi terakhir saat helper dimulai; helper menghapus
  piksel software cursor dengan buffer background bersih, posisi kursor
  terbaru, dan bentuk glyph kursor (diambil dari tema Xcursor lalu disesuaikan
  dari frame), sehingga perubahan kursor saja tidak memicu encode. Hanya
  piksel glyph kursor yang diganti atau di-inpaint lokal; konten yang berubah
  dekat atau di bawah pointer tetap memakai frame terkini. Perubahan konten di
  luar area kursor tetap encode normal.
- x264 dibuat eksplisit low-memory: `ref=1`, tanpa B-frame/lookahead, dan buffer
  paket H.264 dipakai ulang antar-frame.
- Audit damage region dan memory dilakukan terhadap Wayfire, wlr-screencopy v3,
  xdg-desktop-portal-wlr, DMA-BUF dua slot, SHM, dan DMA-BUF satu slot.

## Hasil Benchmark Pi 5

Wayland 1920x1080, `fps=60`, `idle-fps=10`, `threads=2`, `bitrate=14500`,
`crf=16`:

- Sebelum: 650 gerakan pointer/10,9 detik membuat helper 156–200% CPU, RSS
  58,8–61 MB; probe frame mencatat 163 frame berubah karena kursor.
- Sesudah software cursor exclusion: 400 gerakan pointer/7 detik menurunkan
  frame video terkirim menjadi 18 frame/7 detik (idle 2 frame/5 detik); helper
  sekitar 17–29% CPU saat gerak, 9–10% saat idle, RSS 50,1 MB idle dan
  60,2 MB aktif. Lonjakan 150–200% CPU hilang; agent/wayfire hanya beberapa
  persen.
- Memory saat aktif 1080p tetap sekitar 60 MB: dua mapping DMA-BUF (~16 MB),
  dua buffer BGRA ping-pong (~16,6 MB), dan working set x264 (~9 MB).
- Uji DMA-BUF satu slot menghemat ~8 MB RSS (42 MB idle, 52 MB aktif) tetapi
  fps pola aktif cepat turun dari ~50 fps ke ~40 fps; ditolak agar target
  1080p60 tidak regresi.
- Uji fallback SHM juga menghemat ~8 MB tetapi throughput aktif lebih rendah
  pada beban animasi penuh; DMA-BUF dua slot tetap default.

## Damage Region

Wayfire/xdg-desktop-portal-wlr mendukung `copy_with_damage` dan event damage
wlr-screencopy v3. Namun encoder H.264 saat ini tetap encode frame penuh; update
tile/delta parsial membutuhkan pipeline codec/transport baru dan tidak
diaktifkan di phase ini. Idle skip dan cursor separation sudah menangani kasus
pointer-only tanpa encode.

## Test Plan

- Unit test Rust `cargo test --locked` (14 test).
- Build web `npm run build`.
- Verifikasi live WebRTC: gerak pointer banyak, cek CPU helper, RSS, fps, dan
  clipboard tetap berfungsi. Live test: 400 gerakan/7 detik, frame 18 vs 163
  sebelumnya, helper CPU 17–29%, RSS 60,2 MB; clipboard Ctrl+V/modal/Copy/Ctrl+C
  tetap lolos.

## Rollback

Set `WEBRTC_CAPTURE_HELPER=0` pada `server-bridge-agent.service`, lalu restart
agent untuk kembali ke jalur legacy `wf-recorder`/`ffmpeg`.
