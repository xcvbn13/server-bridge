# Phase 09 — Native Capture Helper Performance

**Status:** Implemented (Pi 5 live CPU benchmark pending deploy verification)
**Dependency:** native capture helper
**Tujuan:** menurunkan pemakaian CPU `capture-helper` di Raspberry Pi 5 tanpa
mengubah default 1080p60 dan tetap menyediakan fallback legacy.

## Scope

- Idle throttle: setelah 4 frame identik, capture turun ke 10 fps; frame identik
  tidak dikonversi atau di-encode. Perubahan berikutnya langsung kembali ke fps
  target.
- Hapus re-encode IDR keepalive tiap 1 detik. Keyframe hanya untuk frame pertama,
  permintaan PLI/FIR, GOP boundary, atau konten yang berubah setelah jeda >=2
  detik.
- Konversi BGRA/RGBA langsung ke plane gambar `x264_picture_t` untuk menghapus
  satu salinan YUV per frame.
- Jumlah thread x264 mengikuti jumlah core, dibatasi 4.
- Stats opsional `WEBRTC_CAPTURE_STATS=1`: `cpu_pct`, `capture_fps`,
  `encode_fps`, `capture_ms`, `convert_ms`, `encode_ms` tiap 5 detik ke stderr.
- Kill switch lama `WEBRTC_CAPTURE_HELPER=0|false|off|no|legacy` tetap berlaku.

## Acceptance Criteria

- Default helper tetap 1080p, 60 fps, scale 100, quality 9.
- Frame identik tidak menghasilkan encode berulang.
- Permintaan keyframe saat layar diam tetap menghasilkan IDR.
- `cargo test` dan `go test ./...` lulus.
- Di Pi 5, `WEBRTC_CAPTURE_STATS=1` dipakai untuk membandingkan CPU idle dan
  aktif sebelum/sesudah; target idle <5% dan aktif turun minimal 30% pada
  setting yang sama.

## Test Plan

- Unit test Rust: parsing argumen `--idle-fps`, konversi langsung ke plane
  berstride, encode keyframe, pembacaan CPU proses.
- Unit test Go: argumen helper mempertahankan 60 fps/scale 100, idle fps
  dibatasi 10, request keyframe IPC.
- Build release amd64/arm64 lewat `deploy/server.Dockerfile`.
- Verifikasi live di Pi 5 dengan `WEBRTC_CAPTURE_STATS=1` pada layar diam dan
  desktop aktif/video.

## Rollback

Set `WEBRTC_CAPTURE_HELPER=0` pada `server-bridge-agent.service`, lalu restart
agent untuk kembali ke jalur legacy `wf-recorder`/`ffmpeg`.
