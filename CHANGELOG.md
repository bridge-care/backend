# Catatan Perubahan Backend (Changelog)

Seluruh perubahan relevan pada repositori Backend Bridge Care didokumentasikan di berkas ini.

## [Unreleased]

## [0.2.0] - 2027-01-02

Backend kini terdiri dari tujuh layanan terpisah: identity, booking, consultation, ambulance, payment, notification, dan reporting. Alamat API tidak berubah.

### Perlu disiapkan dari v0.1.0
- API dan worker gabungan sudah dihapus. Jalankan sistem dengan Compose atau Kubernetes lokal dari workspace v0.2.0.
- Tiap layanan memakai database sendiri. Pindahkan data lama dengan panduan di workspace.
- `JWT_SIGNING_KEY` menggantikan `JWT_SECRET` dan `JWT_REFRESH_SECRET`. Semua pengguna harus login ulang.
- Isi `TRUSTED_PROXIES` bila memakai proxy sendiri.

### Ditambahkan
- Email untuk pembayaran, konfirmasi pesanan, layanan berjalan, dan refund.
- Refund perjalanan ambulans oleh admin.
- Pencatatan refund penuh dan pembatalan bank dari Midtrans.

### Diubah
- Pesanan terkonfirmasi sesaat setelah pembayaran lunas.
- Tagihan ambulans berlaku 24 jam.
- Tarif baru harus rupiah bulat.
- Pemeriksaan kesehatan menampilkan PostgreSQL, Redis, dan NATS.

### Diperbaiki
- Pesan konsultasi langsung tampil di sisi pengirim dan tidak tersimpan ganda.
- Email lama tidak terkirim ulang setelah pemindahan data.

### Keamanan
- Logout memutus obrolan dan pelacakan ambulans di perangkat itu dalam sekitar 10 detik.
- Hanya identity yang memegang kunci login.

### Keterbatasan
- Midtrans sandbox, notifikasi perangkat, SMTP asli, dan TURN belum diuji.
- Notifikasi perangkat belum sampai ke pasien karena pendaftaran perangkat belum tersedia.
- Refund sebagian belum dicatat otomatis.

## [0.1.0] - 2026-12-31

Rilis pertama backend Bridge Care dengan arsitektur modular monolith.

### Ditambahkan
- Inisialisasi struktur dokumentasi teknis domain basis data dan kontrak antarmuka API (`docs/database/ERD.md`, `docs/api/STANDARDIZATION.md`, `docs/api/contracts/`).
- Spesifikasi kontrak endpoint untuk autentikasi, reservasi, telekonsultasi, logistik ambulans, webhook Midtrans, dan audit ledger.
- Skema PostgreSQL 16 lengkap dengan constraint `chk_payments_single_target`, `exclude_provider_overlapping_confirmed_bookings`, dan tabel `ambulance_telemetry_locations`.
- Standarisasi UUID global dan peniadaan kolom ID pada tabel pivoting `provider_services` berbasis Composite Primary Key.
- Master tabel `service_catalogs` untuk katalog tindakan medis home care.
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
- Pendaftaran terpisah untuk pasien dan tenaga kesehatan, klaim profil nakes, serta pencabutan sesi.
- Kunci slot reservasi multi-jam yang atomik dan siklus status kunjungan home care hingga ringkasan tindakan medis.
- Jadwal dan kuota sesi dokter, pembayaran telekonsultasi, kredensial TURN sementara, serta penjadwal durasi sesi berbasis Redis Sorted Set.
- Validasi area layanan ambulans berbasis poligon PostGIS, pelacakan armada lewat WebSocket, dan tagihan pasca-layanan.
- Konsol admin untuk verifikasi nakes, katalog layanan, armada, ledger, refund manual, metrik operasional, dan jejak audit.
- Migrasi `000009_expand_domain_foundation` dan `000010_security_hardening_constraints`, beserta pelacak versi migrasi.
- Pengujian alur e2e dan workflow CI untuk format, lint, pemindaian kerentanan, build, serta tes dengan race detector.


### Diubah
- Kontrak API dipindahkan ke berkas tunggal OpenAPI 3.1, dan penyajian Swagger dapat dimatikan lewat konfigurasi.
- Nilai uang diproses sebagai desimal, bukan bilangan floating point.
- Port lokal dipindahkan ke blok khusus proyek `127.0.0.1:28480-28489`.
- Versi pada respons health check disamakan dengan versi rilis.

### Keamanan
- Dokumen unggahan hanya dapat dibuka lewat endpoint terautentikasi yang mencatat kepemilikan berkas.
- Batas basis data mencegah pembayaran aktif ganda, kredit settlement ganda, dan nilai uang nol atau negatif.
- Pembatasan laju permintaan pada login, pendaftaran, refresh token, dan unggah dokumen.

### Diperbaiki
- Penyesuaian base image dev `Dockerfile` ke `golang:alpine` dan penambahan `ENV GOPROXY` guna menjamin kompatibilitas kompilasi Air versi terbaru.
- Penyelarasan formula kunci Redis soft-lock reservasi paramedis ke format standar `lock:slot:{provider_id}:{slot_epoch}`.
- Penambahan Redis mutex atomik berumur 30 detik pada alur pemrosesan webhook Midtrans.
- Penegakan validasi kesesuaian nilai nominal tagihan `gross_amount` terhadap `total_amount` entitas pesanan.
- Otomasi pelepasan kunci slot Redis saat pesanan terkonfirmasi settlement dan integrasi transaksi Snap token riil.
- Pengalihan status pesanan ke `REQUIRES_REFUND` dan pencatatan ledger debit kompensasi saat terjadi pelanggaran GiST constraint.
- Penambahan pengujian konkurensi 100 request simultan pada slot identik dengan verifikasi tepat 1 keberhasilan dan 99 penolakan konflik jadwal.
- Migrasi `000008_align_database_boundaries` untuk penegakan batas fisik alokasi karakter, peniadaan `VARCHAR(255)` generik, penambahan indeks komposit, indeks parsial aktif, covering index autentikasi, dan indeks kursor Keyset Pagination.
