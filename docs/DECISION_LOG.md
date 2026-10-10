# Log Keputusan Arsitektur Backend (ADR)

## ADR-B01: Modular Monolith Domain Isolation
- **Status:** Diterima
- **Konteks:** Mengurangi overhead jaringan antarlayanan microservice sembari menjaga pemisahan tanggung jawab bisnis yang tegas.
- **Keputusan:** Mengorganisir kode Go dalam modular monolith di bawah `internal/` (`auth`, `booking`, `consultation`, `ambulance`, `payment`, `platform`). Dependensi siklik dilarang.
- **Konsekuensi:** Komunikasi antar-domain diwajibkan melalui kontrak antarmuka Go.

## ADR-B02: Dual Binary Separation (API Server & Background Worker)
- **Status:** Diterima
- **Konteks:** Menjaga responsivitas API dari pekerjaan rekonsiliasi dan pemantauan timer sesi WebRTC.
- **Keputusan:** Mengkompilasi dua binary dari satu codebase: `cmd/api/main.go` untuk HTTP/WS router `go-chi/chi/v5` dan `cmd/worker/main.go` untuk ticker scanning Redis.
- **Konsekuensi:** Deployment container backend dan worker dapat diskalakan secara independen di Docker Compose.

## ADR-B03: Standarisasi UUID Global & Peniadaan Surrogate ID pada Tabel Pivoting
- **Status:** Diterima
- **Konteks:** Mencegah manipulasi ID sekuensial (ID enumeration attacks) dan menghindari redundansi kolom `id` pada tabel junction many-to-many.
- **Keputusan:** Seluruh entitas independen wajib menggunakan tipe data `UUID` (`uuid_generate_v4()`). Seluruh tabel pivoting (seperti `provider_services`) dilarang menggunakan kolom `id`, melainkan wajib murni menggunakan Composite Primary Key dari foreign key terkait.
- **Konsekuensi:** Kunci relasional lebih aman dari manipulasi tebakan numerik, dan tabel perantara murni mencerminkan pemetaan relasi data.
