# Phase 01 — Device Detail Foundation & Navigasi

**Status:** Implemented
**Dependency:** none
**Tujuan:** memindahkan aksi destruktif dari kartu depan ke halaman detail dan
menyediakan rumah untuk modul manajemen berikutnya.

## Scope

- Hapus tombol Rename dan Delete dari kartu device di halaman Devices.
- Tambahkan link hover/focus `Detail` di kartu device; klik membuka
  `/devices/:id/details`.
- Halaman detail menampilkan:
  - nama, status online/offline, hostname, OS, last seen, device ID;
  - metrik CPU, RAM, Disk, Temp, swap, uptime saat online;
  - quick access Open desktop, Terminal, Files;
  - Rename dan Delete hanya untuk user dengan `can_manage`;
  - tiga kartu placeholder: Service Manager, Docker Management, Log Explorer.
- Pisahkan helper format device (`ago`, `bytes`, `usage`, `uptime`, `Stat`) ke
  `web/src/deviceFormat.tsx` agar dipakai ulang halaman detail.
- Halaman detail memakai `Layout` yang sama dengan halaman utama.

## Non-goals

- Belum ada backend baru untuk service, Docker, atau log.
- Belum ada perubahan pada endpoint rename/delete yang sudah ada.

## Acceptance Criteria

- Kartu device tidak lagi menampilkan descructive action di depan.
- Hover/focus kartu menampilkan `Detail` dengan jelas; touch device tetap
  menampilkan link Detail.
- Route `/devices/:id/details` bisa dibuka langsung dan saat device tidak ada
  menampilkan empty state.
- Rename memperbarui nama tanpa reload penuh; Delete meminta konfirmasi lalu
  kembali ke `/`.
- Build frontend lulus dan tidak ada horizontal overflow di 375px.

## Test Plan

- Manual: hover card, keyboard Tab ke link Detail, buka detail, rename, delete
  pada device uji, cek device offline.
- Build: `docker build --target web -f deploy/server.Dockerfile .`.
- Regression: desktop/terminal/files dari kartu dan detail tetap berfungsi.
