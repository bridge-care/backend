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

## ADR-B04: Penggunaan Base Image golang:alpine untuk Kompatibilitas Air
- **Status:** Diterima
- **Konteks:** Air versi terbaru memerlukan toolchain Go modern yang tidak tersedia pada base image lama `golang:1.23-alpine`.
- **Keputusan:** Mengadopsi base image `golang:alpine` dengan konfigurasi `ENV GOPROXY=https://proxy.golang.org,direct` serta instalasi `air@latest`.
- **Konsekuensi:** Kompilasi live reload pada kontainer dev berjalan lancar tanpa kendala dependensi toolchain compiler.

## ADR-B05: Penerapan Linter Statis golangci-lint dan Formatter gofmt
- **Status:** Diterima
- **Konteks:** Menjaga standarisasi gaya penulisan Go, mencegah error runtime tersembunyi, dan memastikan kepatuhan aturan keamanan kode.
- **Keputusan:** Menetapkan konfigurasi `.golangci.yml` dengan linters `govet`, `errcheck`, `staticcheck`, `unused`, `ineffassign`, `gosec`, dan `misspell`, serta mewajibkan eksekusi `gofmt -s -w` sebelum pengajuan commit.
- **Konsekuensi:** Seluruh basis kode Go terstandarisasi seragam dan terverifikasi secara statis sebelum masuk ke tahap integrasi.

## ADR-B06: Fondasi Rekayasa Perangkat Lunak Lanjutan
- **Status:** Diterima
- **Konteks:** Kebutuhan otorisasi granular, observabilitas terstruktur, jejak audit ramah pengguna, pengiriman notifikasi FCM & Email, penyimpanan berkas kredensial nakes, dan dokumentasi OpenAPI.
- **Keputusan:**
  1. Otorisasi ganda: RBAC berbasis perizinan eksplisit dan ABAC berbasis kepemilikan data serta status verifikasi nakes.
  2. Pencatatan log terstruktur JSON via `log/slog` dengan pelacakan korelasi `X-Request-ID`.
  3. Jejak audit naratif bisnis non-teknis pada tabel `audit_logs`.
  4. Infrastruktur notifikasi terpadu untuk FCM Push dan Transactional Email SMTP Gmail.
  5. Penyimpanan berkas lokal pada volume Docker dengan validasi MIME magic bytes.
  6. Penyajian dokumentasi OpenAPI Swagger via `http-swagger` pada rute `/swagger/*`.
- **Konsekuensi:** Platform memiliki kesiapan fondasi operasional dan keamanan data untuk menopang seluruh modul klinis dan operasional.

## ADR-B07: Aktivasi Sesi Telekonsultasi Berbasis Kehadiran Ganda dan SLA Ruang Tunggu
- **Status:** Diterima
- **Konteks:** Menghindari sengketa durasi konsultasi berkurang saat pasien masuk sendirian menunggu dokter, serta mencegah penundaan kehadiran dokter tanpa batas waktu.
- **Keputusan:**
  1. Status sesi diawali `PAID_WAITING_DOCTOR` saat pasien masuk ke ruangan telekonsultasi.
  2. Timestamp `actual_started_at = NOW()` dan mutasi ke status `ACTIVE` baru dicatat saat dokter dan pasien sama-sama terdeteksi aktif pada ruangan WebSocket.
  3. Worker memantau batas tunggu dokter maksimal 10 menit dari jadwal/pembayaran. Jika dokter tidak hadir, status dimutasi menjadi `EXPIRED` dengan rekomendasi pengembalian dana `REQUIRES_REFUND`.
  4. Durasi 1.800 detik (30 menit) dihitung secara continuous dari `actual_started_at` dengan sinyal `SESSION_WARNING` pada sisa 60 detik dan pemutusan frame RFC 6455 kode 1000 saat batas waktu tercapai.
- **Konsekuensi:** State machine konsultasi dokter dan pasien tersinkronisasi secara presisi, hak durasi pasien terproteksi penuh, dan background worker memiliki SLA jelas untuk pembatalan otomatis.



