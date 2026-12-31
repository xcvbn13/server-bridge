# Phase 10 — Wayland DMA-BUF Capture Pipeline

**Status:** Implemented
**Dependency:** phase09 native capture helper
**Tujuan:** mencapai 1080p60 stabil di Raspberry Pi 5 dengan CPU dan RAM ramah,
tanpa menurunkan kualitas atau menghapus fallback lama.

## Scope

- Capture dan encode dipisah ke thread berbeda dengan dua buffer ping-pong dan
  backpressure satu frame, sehingga capture dan encode saling tumpang tindih.
- Pacing loop diperbaiki: saat tertinggal, jadwal berikutnya dimulai dari waktu
  selesai kerja, bukan menambah interval penuh.
- Wayland memakai DMA-BUF dari DRM dumb buffer (`zwp_linux_dmabuf_v1`) dengan
  dua slot buffer. SHM tetap menjadi fallback jika DMA-BUF atau sync_file tidak
  didukung.
- Frame DMA-BUF dibaca satu frame di belakang dan ditunggu lewat sync_file
  (`DMA_BUF_IOCTL_EXPORT_SYNC_FILE`), menghilangkan strip atas hitam akibat GPU
  belum selesai menulis.
- Deteksi frame identik memakai sampel baris tiap 16 baris lalu fallback
  perbandingan penuh; hasil tetap exact.
- Di Wayland 60 fps, sleep pacing dinonaktifkan karena screencopy mengikuti
  commit compositor. Request copy frame berikut dikirim sebelum encode.
- Resource DMA-BUF di-reuse lintas frame dan dibersihkan saat drop/error.

## Acceptance Criteria

- Default helper tetap 1920x1080, 60 fps, scale 100.
- Di Pi 5 dengan animasi 60 fps, pipeline mencapai ~60 fps dengan capture,
  convert, dan encode terukur.
- Frame fullscreen pattern DMA-BUF benar tanpa baris hitam.
- Fallback SHM tetap tersedia dan benar.
- `cargo test --locked`, `go test ./...`, `go vet ./...`, dan
  `bash tests/install_test.sh` lulus.

## Test Plan

- Unit test Rust `frames_differ` untuk baris tersampel dan tidak tersampel.
- Benchmark helper di Pi 5 dengan draw probe fullscreen 1080p60.
- Probe piksel fullscreen pattern untuk verifikasi DMA-BUF dan SHM.
- Verifikasi live WebRTC setelah deploy.

## Rollback

Set `WEBRTC_CAPTURE_HELPER=0` pada `server-bridge-agent.service`, lalu restart
agent untuk kembali ke jalur legacy `wf-recorder`/`ffmpeg`.
