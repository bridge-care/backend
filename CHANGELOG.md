# Catatan Perubahan Backend (Changelog)

Seluruh perubahan relevan pada repositori Backend Bridge Care didokumentasikan di berkas ini.

## [Unreleased]

### Ditambahkan
- Inisialisasi struktur dokumentasi teknis domain basis data dan kontrak antarmuka API (`docs/database/ERD.md`, `docs/api/STANDARDIZATION.md`, `docs/api/contracts/`).
- Spesifikasi kontrak endpoint untuk autentikasi, reservasi, telekonsultasi, logistik ambulans, webhook Midtrans, dan audit ledger.
- Skema PostgreSQL 16 lengkap dengan constraint `chk_payments_single_target`, `exclude_provider_overlapping_confirmed_bookings`, dan tabel `ambulance_telemetry_locations`.
- Standarisasi UUID global dan peniadaan kolom ID pada tabel pivoting `provider_services` berbasis Composite Primary Key.
- Master tabel `service_catalogs` untuk katalog tindakan medis home care.
- Berkas panduan operasional agen pada `.agents/AGENTS.md`.
- Inisialisasi modul Go `github.com/bridge-care/backend` dan manifest dependensi `go.mod`.
- Berkas migrasi DDL SQL di `migrations/` (`000001` hingga `000005`) dengan PostGIS dan exclusion constraints.
- Paket platform internal untuk konfigurasi, pool basis data, klien Redis, middleware autentikasi, dan standardisasi JSON.
- Domain logika bisnis modular: `auth`, `booking`, `consultation`, `ambulance`, dan `payment`.
- Gateway WebSocket dengan verifikasi tiket atomik via script Lua Redis dan relai WebRTC.
- Alokasi armada ambulans terdekat dengan kueri atomik `SELECT ... FOR UPDATE SKIP LOCKED`.
- Pemrosesan webhook pembayaran Midtrans dengan verifikasi SHA-512 dan tabel idempotensi.
- Skrip inisiasi data awal di `cmd/seed/main.go` untuk akun nakes, admin, pasien, armada, dan katalog tindakan.
- Entrypoint server HTTP API pada `cmd/api/main.go` dan background worker pada `cmd/worker/main.go`.
- Berkas kompilasi kontainer `Dockerfile` multi-stage build.
- Rangkaian pengujian unit pada seluruh paket domain dan platform.
- Dokumen panduan referensi CLI operasional backend pada `docs/CLI_CHEATSHEET.md`.
- Konfigurasi live reload kontainer via Air pada `.air.toml` dan target dev `Dockerfile`.
- Berkas konfigurasi linter statis `.golangci.yml` untuk analisis kualitas dan keamanan kode.
- Panduan eksekusi pemformatan kode dan analisis statis pada Seksi 6 `docs/CLI_CHEATSHEET.md`.
- Modul pencatatan log terstruktur berbasis `log/slog` JSON dengan propagasi korelasi `X-Request-ID`.
- Migrasi `000006_create_audit_logs` dan layanan jejak audit naratif berorientasi bahasa bisnis operasional.
- Modul otorisasi granular mencakup matriks RBAC permissions dan evaluator kepemilikan data ABAC.
- Migrasi `000007_create_notification_tables` dan layanan notifikasi terpadu untuk FCM Push dan Transactional Email SMTP Gmail.
- Modul penyimpanan berkas lokal multipart dokumen kredensial medis STR/SIP dengan validasi MIME magic bytes.
- Spesifikasi OpenAPI Swagger 2.0 dan penyajian antarmuka interaktif pada rute `/swagger/*`.


### Diperbaiki
- Penyesuaian base image dev `Dockerfile` ke `golang:alpine` dan penambahan `ENV GOPROXY` guna menjamin kompatibilitas kompilasi Air versi terbaru.
- Penyelarasan formula kunci Redis soft-lock reservasi paramedis ke format standar `lock:slot:{provider_id}:{slot_epoch}`.
- Penambahan Redis mutex atomik berumur 30 detik pada alur pemrosesan webhook Midtrans.
- Penegakan validasi kesesuaian nilai nominal tagihan `gross_amount` terhadap `total_amount` entitas pesanan.
- Otomasi pelepasan kunci slot Redis saat pesanan terkonfirmasi settlement dan integrasi transaksi Snap token riil.
- Pengalihan status pesanan ke `REQUIRES_REFUND` dan pencatatan ledger debit kompensasi saat terjadi pelanggaran GiST constraint.
- Penambahan pengujian konkurensi 100 request simultan pada slot identik dengan verifikasi tepat 1 keberhasilan dan 99 penolakan konflik jadwal.
- Migrasi `000008_align_database_boundaries` untuk penegakan batas fisik alokasi karakter, peniadaan `VARCHAR(255)` generik, penambahan indeks komposit, indeks parsial aktif, covering index autentikasi, dan indeks kursor Keyset Pagination.


