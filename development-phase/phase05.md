# Phase 05 — Docker Resources (Image, Volume, Network)

**Status:** Implemented
**Dependency:** phase04
**Tujuan:** melengkapi manajemen resource Docker selain container.

## Scope

## Images

- List image: repository, tag, image ID, size, created.
- Inspect image (architecture, layers, labels, digest).
- Hapus image dengan konfirmasi; tampilkan error jika masih dipakai container.
- Pull image dengan progress stream (opsional phase ini, bisa menyusul di
  phase06 bila stream butuh desain tambahan).

## Volumes

- List volume: name, driver, mountpoint, created, labels, usage jika tersedia.
- Inspect volume.
- Create volume (name + driver).
- Remove volume dengan konfirmasi eksplisit; peringatan data hilang permanen.

## Networks

- List network: name, driver, scope, subnet, container terhubung.
- Inspect network.
- Create network (name, driver, subnet opsional).
- Remove network dengan konfirmasi.

## UI

- Sub-tab di Docker Management: Containers, Images, Volumes, Networks.
- Tabel konsisten, kolom aksi tidak menumpuk di layar kecil.
- Dialog konfirmasi destruktif memuat nama resource dan dampak.
- Empty state per resource dan pesan error Docker yang jelas.

## Keamanan

- Create/remove hanya `can_manage`.
- Tolak remove volume/network yang sedang terpakai bila Docker menolak; jangan
  retry paksa.
- Audit semua operasi: `docker.image.remove`, `docker.volume.*`,
  `docker.network.*`.
- Batasi ukuran response list dan hindari menampilkan data sensitif dari labels.

## Acceptance Criteria

- Semua list resource tampil dan bisa di-refresh.
- Create/remove volume dan network bekerja pada Docker uji.
- Remove image/volume/network gagal menampilkan alasan Docker tanpa crash.
- Tidak ada konfirmasi destruktif yang bisa terlewat karena double-click.

## Test Plan

- Integration test Docker API terhadap daemon uji.
- Manual test resource disposable: buat volume/network, pasang container,
  coba hapus saat terpakai dan saat kosong.
