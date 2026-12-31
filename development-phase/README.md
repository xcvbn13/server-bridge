# Development Phase Plan

Rencana pengembangan lanjutan Server Bridge setelah native capture helper dan
halaman detail perangkat.

## Daftar phase

| Phase | Judul | Status |
| --- | --- | --- |
| [phase01](phase01.md) | Device Detail Foundation & Navigasi | Implemented |
| [phase02](phase02.md) | Agent Management RPC & Service Manager Read | Implemented |
| [phase03](phase03.md) | Service Manager Control & Policy | Implemented |
| [phase04](phase04.md) | Docker Management Core (Container) | Implemented |
| [phase05](phase05.md) | Docker Resources (Image, Volume, Network) | Implemented |
| [phase06](phase06.md) | Docker Compose Management | Implemented |
| [phase07](phase07.md) | Log Explorer Core | Implemented |
| [phase08](phase08.md) | Log Explorer Live Streaming & Hardening | Implemented |
| [phase09](phase09.md) | Native Capture Helper Performance | Implemented |
| [phase10](phase10.md) | Wayland DMA-BUF Capture Pipeline | Implemented |
| [phase11](phase11.md) | Linux Process Manager | Implemented |
| [phase12](phase12.md) | Desktop Capture Pointer Separation & Memory/Damage Audit | Partial |

## Prinsip

- Reuse jalur agent yang sudah ada: yamux stream di atas WebSocket dengan
  `proto.Header` sebagai frame pertama.
- Semua operasi baru lewat server (authz per request, audit log, rate limit).
  Browser tidak pernah konek langsung ke Docker socket atau systemd host.
- Agent hanya mengeksekusi operasi terstruktur, bukan shell command bebas.
- Linux-only untuk fitur manajemen; device non-Linux menampilkan status
  unavailable dan tidak memengaruhi desktop/terminal/files.
- Perubahan bertahap: setiap phase harus punya acceptance criteria dan test
  sendiri sebelum lanjut.
