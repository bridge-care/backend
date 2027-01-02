# Bridge Care Backend

Layanan backend modular monolith berbasis Go untuk platform layanan kesehatan terintegrasi Bridge Care, meliputi manajemen identitas, penjadwalan home care, pembayaran Midtrans idempoten, telekonsultasi waktu nyata berbasis WebSocket dan sinyal WebRTC, penugasan ambulans geospasial, serta konsol audit administrator.

## Arsitektur Modular

- `cmd/api`: Server HTTP API dan gateway WebSocket dengan middleware log terstruktur JSON, korelasi `X-Request-ID`, pembatasan asal CORS, serta penyajian kontrak OpenAPI berbasis saklar konfigurasi.
- `cmd/worker`: Proses latar belakang terpisah untuk penjadwal Redis Sorted Set berinterval 1 detik dan rekonsiliasi pesanan kedaluwarsa serta batas ruang tunggu berinterval 60 detik.
- `cmd/seed`: Utilitas inisialisasi akun demo, katalog layanan, jadwal dokter, area cakupan poligon ambulans, dan armada awal.
- `services/identity`: Registrasi pasien dan nakes, profil akun, verifikasi nakes, penerbitan JWT dan JWKS, sesi Redis, serta penyimpanan berkas dan izin unduh lampiran konsultasi.
- `services/booking`: Katalog layanan klinis, penjadwalan slot `home_care_bookings` anti-irisan berbasis PostgreSQL `btree_gist` dan kunci distribusi Redis, alur status layanan, serta ringkasan tindakan medis.
- `services/payment`: Inisiasi Midtrans Snap, verifikasi webhook SHA-512 dengan mutex Redis, pencatatan ledger di PostgreSQL, dan pengiriman event pembayaran ke pemilik pesanan.
- `services/consultation`: Jadwal dan kuota sesi dokter, tiket WebSocket sekali pakai yang berlaku 30 detik dan ditukar dengan Redis `GETDEL`, hub WebSocket berkanal tulis tunggal, sinyal WebRTC beserta kredensial TURN HMAC-SHA1, terminasi dini oleh dokter, dan resume medis.
- `services/ambulance`: Validasi titik jemput dengan poligon PostGIS, pemilihan armada terdekat dengan `FOR UPDATE SKIP LOCKED`, pelacakan dan radar dispatcher lewat Redis dengan tiket WebSocket sekali pakai yang ditukar dengan `GETDEL`, serta tagihan pasca-layanan.
- Rute `/api/v1/admin` tetap sama. Verifikasi nakes dimiliki identity, katalog dimiliki booking, armada dimiliki ambulance, dan buku besar serta refund dimiliki payment. Domain reporting menyajikan metrik dan audit dari event. Domain notification mengirim email dan push dari antrean pengiriman.
- `internal/platform/`: Fondasi lintas domain untuk konfigurasi, PostgreSQL, migrasi, Redis, event, audit, otorisasi, dan respons HTTP.
- `services/notification/` dan `services/reporting/`: Perakit modul yang dipakai `cmd/api` dan binary layanan. Kode layanan berada di `internal/`, binary di `cmd/`, dan migrasi per layanan di `migrations/`.

## Prasyarat Runtime

1. Go versi 1.26 ke atas.
2. PostgreSQL 16 dengan ekstensi `postgis`, `btree_gist`, dan `uuid-ossp` (dari root workspace lewat `docker compose up -d postgres redis mailpit` pada port host `127.0.0.1:28482`).
3. Redis versi 7.2 ke atas (port host `127.0.0.1:28483`) dan Mailpit SMTP (port host `127.0.0.1:28485`).
4. Node.js bersama `npx` untuk validasi spesifikasi `@redocly/cli` saat menyunting kontrak OpenAPI 3.1.

## Konfigurasi Lingkungan

Salin templat variabel lingkungan sebelum menyalakan server API atau worker lokal:

```bash
cp .env.example .env
```

Lengkapi variabel sensitif pada berkas `.env` sesuai lingkungan lokal Anda:

- `HTTP_HOST` dan `HTTP_PORT`: Alamat dan port mendengarkan server API lokal (nilai bawaan `127.0.0.1` dan `28480`; di dalam kontainer Docker ditimpa ke `0.0.0.0` dan `8080`).
- `DATABASE_URL`: URL koneksi PostgreSQL wajib untuk API dan seeder. Ganti `GANTI_PASSWORD` pada templat dengan kata sandi PostgreSQL yang dipakai.
- `REDIS_URL`: String koneksi Redis sasaran (bawaan `redis://127.0.0.1:28483/0`).
- `NATS_URL`: Alamat broker NATS JetStream. Jika kosong, relay API meneruskan event ke konsumen di proses yang sama. Worker tidak menjalankan relay.
- `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`: URL tujuan ekspor trace API. Kosong berarti trace tidak diekspor.
- `JWT_SIGNING_KEY`: Seed Ed25519 dalam base64 standar untuk menandatangani token akses dan refresh. Buat dengan `openssl rand -base64 32`. Setel hanya pada pemilik identity, termasuk `cmd/api` dalam mode monolith. Di luar `development` dan `test` nilainya wajib. Pada kedua lingkungan itu, nilai kosong menghasilkan kunci sementara dan token lama tidak berlaku setelah proses dimulai ulang. Worker dan seeder tidak membutuhkannya.
- `MIDTRANS_SERVER_KEY` dan `MIDTRANS_CLIENT_KEY`: Kredensial sandbox atau produksi Midtrans (kosong memicu respons sandbox simulasi atau penolakan fail-closed pada webhook).
- `SWAGGER_ENABLED`: Berlaku sama untuk monolith dan identity mandiri. `true` menyajikan Swagger UI dan `/swagger/openapi.yaml` dari kontrak yang sama; `false` menonaktifkan keduanya. Jika tidak disetel, Swagger hanya aktif pada `APP_ENV=development`.
- `TURN_URLS`, `TURN_SECRET`, dan `TURN_TTL_SECONDS`: Konfigurasi server TURN untuk menerbitkan kredensial HMAC-SHA1 sementara pada `GET /api/v1/consultations/ice-servers`.

Isi `TRUSTED_PROXIES` jika monolith atau layanan mandiri menerima trafik dari reverse proxy yang menambahkan alamat klien ke `X-Forwarded-For`. Pisahkan alamat IP atau CIDR dengan koma, misalnya `172.20.0.0/24` untuk subnet Docker khusus proxy. Cantumkan hanya proxy yang Anda kelola. Jika nilainya kosong, server mengabaikan `X-Forwarded-For`.

Kunci publik tersedia di `GET /.well-known/jwks.json`. Setelah perpindahan dari HS256 ke EdDSA, pengguna dengan token lama perlu login ulang.

## Menjalankan Layanan Secara Lokal

Jalankan server HTTP API dan proses background worker dari direktori `backend/`:

```bash
go run cmd/seed/main.go
go run cmd/api/main.go
go run cmd/worker/main.go
```

Hentikan API versi lama sebelum menerapkan migrasi `000012` agar tidak ada penulisan identity tanpa event saat peralihan. Untuk mengisi ulang salinan, jalankan perintah berikut pada database sumber yang sudah dimigrasikan dan biarkan relay API memproses event baru:

```bash
go run ./cmd/republish -only=users,providers,files
go run ./cmd/republish -only=orders,fleets,ledger
```

Tanpa `-only`, perintah menerbitkan seluruh jenis snapshot. Ini tidak menghapus data sumber atau memutar ulang event lama.

Hentikan API dan worker versi lama sebelum menerapkan migrasi `000014`. Setelah dinyalakan kembali, API menjalankan relay untuk saga, audit, dan proyeksi; menjalankan pengirim notifikasi; serta mencoba ulang tagihan ambulans yang tertunda. API juga menangani penjadwal sesi, SLA ruang tunggu, serta kedaluwarsa booking dan konsultasi. `cmd/worker` tetap berjalan untuk Compose lama tanpa menjalankan pekerjaan latar. Payment menangani kedaluwarsa tagihan dan pengumuman ulang settlement di proses pemiliknya. Event settlement yang diumumkan ulang memakai `reannounced=true` agar notifikasi pembayaran tidak diantrekan. Jika settlement tidak mengubah status pesanan, balasan `order_changed` memakai `snapshot_only=true` agar proyeksi tetap diperbarui tanpa mengantrekan notifikasi.

Periksa kesehatan server API pada `127.0.0.1:28480`:

```bash
curl -i http://127.0.0.1:28480/api/v1/health
```

### Menjalankan satu layanan terpisah

Siapkan database PostgreSQL kosong khusus layanan dan NATS dengan JetStream. Di shell, ekspor `DATABASE_URL` untuk database layanan dan `NATS_URL` untuk broker. Untuk reporting dan payment, ekspor `IDENTITY_JWKS_URL` (URL lengkap `/.well-known/jwks.json`) dan `REDIS_URL` yang menunjuk ke database logis Redis milik identity. Binary layanan hanya membaca variabel yang diekspor, bukan berkas `.env`.

Dari `backend/`, pilih salah satu perintah. Migrasi notification dan reporting tertanam di binary; payment membaca `services/payment/migrations`. Layanan menolak database yang riwayat migrasinya tidak dikenali:

```bash
go run ./services/notification/cmd
go run ./services/reporting/cmd
go run ./services/payment/cmd
```

Notification hanya membuka `/api/v1/health` di `127.0.0.1:28489`; reporting memakai `127.0.0.1:28490` dan juga menyajikan rute admin metrik dan audit. Port reporting berada di luar blok awal ADR-010 karena seluruh port lain sudah dialokasikan. Timpakan `HTTP_HOST` dan `HTTP_PORT` bila perlu. SMTP dan Firebase opsional; jika mengisi `SMTP_HOST`, isi juga `SMTP_PORT` (1-65535) dan `SMTP_FROM_EMAIL`. Isi `SMTP_USER` dan `SMTP_PASSWORD` berpasangan.

Jangan menjalankan dua pemilik konsumen dengan NATS yang sama, termasuk notification atau reporting mandiri bersama `cmd/api`: nama durable sama sehingga keduanya berebut dan mengakui pesan untuk database berbeda. Untuk membangun ulang proyeksi, gunakan salinan database sumber dengan outbox lama yang sudah terkirim dan broker terpisah. Dari `backend/`, jalankan `go run ./cmd/republish -relay` dengan `DATABASE_URL` sumber dan `NATS_URL` broker tujuan. Perintah menerbitkan seluruh outbox yang belum terkirim tanpa menjalankan konsumen monolith; hentikan setelah proyeksi terisi. Snapshot tidak memicu notifikasi. Salin `device_tokens`, `notification_logs`, dan `audit_logs` secara terpisah bila perlu mempertahankan data tersebut; republish tidak mengisinya.

Bangun image dengan `docker build --target service --build-arg SERVICE=payment --build-arg SERVICE_HTTP_PORT=28491 -t bridgecare-payment .`. Untuk notification dan reporting, cukup isi `SERVICE` dengan nama layanan; port HTTP image tetap `28489` secara bawaan. Image berjalan sebagai pengguna `app`. Jika memublikasikan port HTTP ke host, ikat ke `127.0.0.1`.

### Menjalankan payment bersama API

- Jika `PAYMENT_GRPC_ADDR` kosong, API melayani payment dalam proses yang sama. Jika diisi, misalnya `127.0.0.1:28492`, API memanggil payment lewat gRPC dan tidak menjalankan rute, konsumen, atau pekerjaan latar payment lokal. Kedua proses harus memakai `NATS_URL` yang sama.
- Pada proses API dan payment, isi `PAYMENT_BOOKING_TOKEN`, `PAYMENT_CONSULTATION_TOKEN`, dan `PAYMENT_AMBULANCE_TOKEN` dengan tiga nilai rahasia berbeda. Jangan gunakan contoh atau menyimpan nilai ke Git. Konfigurasikan `MIDTRANS_SERVER_KEY` dan `MIDTRANS_IS_PRODUCTION` pada payment untuk penggunaan nyata.
- Payment memakai HTTP `127.0.0.1:28491` dan gRPC `127.0.0.1:28492` secara bawaan. Jika memakai ulang variabel API, timpa `HTTP_PORT` dan `DATABASE_URL` untuk proses payment. Dalam Compose atau kind, ikat `HTTP_HOST` dan `PAYMENT_GRPC_HOST` ke `0.0.0.0` di dalam kontainer, pakai nama layanan dalam `PAYMENT_GRPC_ADDR`, dan jangan publikasikan gRPC ke jaringan luar. Jika host perlu menjangkaunya untuk pengembangan, publikasikan hanya pada `127.0.0.1`.
- Pertahankan URL publik. Arahkan `/api/v1/payments`, `/api/v1/payments/*`, `/api/v1/admin/ledger-entries`, dan `/api/v1/admin/refunds` ke HTTP payment. URL tersebut mencakup kedua rute webhook Midtrans; refund tetap menerima `Idempotency-Key`. Gateway mengalihkan rute pada origin publik yang sama karena HTTP payment tidak memasang middleware CORS sendiri.

Untuk memindahkan data lama, hentikan penulisan payment dan tunggu outbox lama terkirim. Terapkan migrasi payment pada database kosong, lalu salin `payments`, `payment_webhook_events`, dan seluruh riwayat `financial_ledger_entries` dengan ID dan waktu aslinya. Lanjutkan sequence `outbox_seq_seq` dari batas sebelumnya sebelum mengirim event baru ke proyeksi yang sudah ada. Jangan salin status proyeksi lama sebagai sumber kebenaran. Setelah salin ledger dan sebelum membuka trafik, jalankan perintah berikut dari `backend/` dengan `DATABASE_URL` milik payment:

```bash
go run ./services/payment/cmd ledger-opening-balance
go run ./services/payment/cmd republish ledger
```

Nyalakan payment agar relay mengirim snapshot ledger. Dari database API, jalankan `go run ./cmd/republish -only=orders` untuk mengisi `payment_orders` lewat event. Ini tidak membuat tagihan, refund, atau entri ledger. Tunggu proyeksi pesanan siap sebelum mengalihkan trafik.

### Menjalankan ambulans mandiri

Siapkan database kosong dengan PostGIS dan izin memasang `postgis` serta `uuid-ossp`. Ekspor `DATABASE_URL` khusus ambulans, `NATS_URL` yang sama dengan payment, `REDIS_URL` yang sama dengan identity dan antar replika ambulans, serta `IDENTITY_JWKS_URL`. Isi `PAYMENT_GRPC_ADDR` dan `PAYMENT_AMBULANCE_TOKEN` dengan nilai yang dikenal payment. Token booking dan konsultasi serta kunci Midtrans tidak dipakai proses ambulans. Setel `CORS_ALLOWED_ORIGINS` sesuai origin publik untuk WebSocket.

```sh
go run ./services/ambulance/cmd
docker build --target service --build-arg SERVICE=ambulance --build-arg SERVICE_HTTP_PORT=28493 -t bridgecare-ambulance .
```

HTTP berjalan di `127.0.0.1:28493` secara bawaan. Pada origin publik yang sama, arahkan `/api/v1/ambulance/*`, `/api/v1/admin/fleets`, `/api/v1/admin/fleets/*`, dan `/ws/ambulance` ke ambulans. Teruskan header `Idempotency-Key` dan upgrade WebSocket. Layanan menyimpan tagihan tertunda di PostgreSQL jika payment mati, lalu mencobanya kembali.

Hentikan pemilik ambulans lama dan tunggu outbox terkirim sebelum memindahkan trafik. Jangan menjalankan ambulans mandiri bersama `cmd/api` pada NATS yang sama jika database keduanya berbeda: konsumen dan job ambulans masih terpasang pada monolith. Salin area cakupan, armada, pesanan, dan telemetri dengan ID aslinya. Isi salinan `ambulance_users` dari event identity. Lanjutkan `outbox_seq_seq` dari versi sumber agar payment dan reporting tidak mengabaikan snapshot baru. Setelah salin, antrekan snapshot dengan `DATABASE_URL` milik ambulans, lalu nyalakan layanan agar relay mengirimkannya:

```sh
go run ./services/ambulance/cmd republish orders
go run ./services/ambulance/cmd republish fleets
```

### Menjalankan konsultasi mandiri

Siapkan database kosong khusus konsultasi. Ekspor `DATABASE_URL`, `NATS_URL`, `REDIS_URL`, `IDENTITY_JWKS_URL`, `PAYMENT_GRPC_ADDR`, dan `PAYMENT_CONSULTATION_TOKEN` untuk proses konsultasi. Gunakan broker yang sama dengan payment dan Redis yang sama dengan identity serta semua replika konsultasi. Di luar development dan test token konsultasi wajib diisi. Proses ini tidak memakai token booking, token ambulans, atau kredensial Midtrans. `CORS_ALLOWED_ORIGINS` dan pengaturan `TURN_*` berlaku seperti di API. Dari `backend/`:

```sh
go run ./services/consultation/cmd
docker build --target service --build-arg SERVICE=consultation --build-arg SERVICE_HTTP_PORT=28494 -t bridgecare-consultation .
```

HTTP memakai `127.0.0.1:28494` secara bawaan di host. Gateway pada origin publik yang sama dapat meneruskan `/api/v1/consultations`, `/api/v1/consultations/*`, rute jadwal dokter, dan `/ws/consultations` tanpa mengubah URL publik. Berkas tetap di identity. Konsultasi memeriksa kepemilikan dari `consultation_files` dan menerbitkan `consultation.attachment_shared` ketika pesan berlampiran disimpan. Identity memakai event itu untuk memberi izin unduh kepada peserta tanpa membaca database konsultasi.

Jangan menjalankan `cmd/api` dan konsultasi mandiri dengan database berbeda pada broker yang sama: keduanya memasang konsumen konsultasi yang sama. Saat beralih, hentikan pemilik lama, tunggu pengiriman outbox, salin tabel konsultasi beserta ID dan waktu aslinya, lalu lanjutkan `outbox_seq_seq` dari batas sebelumnya. Proyeksi identity dapat dibangun lewat republish `users,providers,files` dari sumber identity. Jalankan `go run ./services/consultation/cmd republish orders` dengan `DATABASE_URL` konsultasi untuk membangun ulang snapshot pesanan, lalu nyalakan relay layanan. Jalankan republish `orders` monolith hanya selama monolith masih menjadi pemilik data konsultasi.

### Menjalankan booking mandiri

Siapkan database kosong yang mengizinkan `btree_gist` dan `uuid-ossp`. Ekspor `DATABASE_URL`, `NATS_URL`, `REDIS_URL`, dan `IDENTITY_JWKS_URL` sesuai `.env.example`. Pakai broker yang sama dengan payment dan Redis yang sama dengan identity serta semua replika booking. Ekspor `PAYMENT_GRPC_ADDR` dan `PAYMENT_BOOKING_TOKEN` yang dikenal payment. Token booking wajib di luar `development` dan `test`; booking tidak membaca token pemanggil lain atau kredensial Midtrans.

```bash
go run ./services/booking/cmd
docker build --target service --build-arg SERVICE=booking --build-arg SERVICE_HTTP_PORT=28495 -t bridgecare-booking .
```

HTTP host memakai `127.0.0.1:28495`. Gateway pada origin publik yang sama meneruskan rute `/api/v1/bookings`, `/api/v1/bookings/*`, `/api/v1/providers`, `/api/v1/providers/*`, `/api/v1/services`, dan `/api/v1/admin/services` beserta rute turunannya tanpa mengubah URL publik.

Jangan jalankan dua pemilik booking dengan database berbeda pada broker yang sama. Saat peralihan, hentikan pemilik lama, tunggu outbox terkirim, salin tabel booking termasuk katalog dan relasi penyedia, pertahankan ID dan waktu, lalu lanjutkan `outbox_seq_seq` dari batas sebelumnya. Bangun salinan identity dengan republish `users,providers`. Jalankan `go run ./services/booking/cmd republish orders` pada database booking untuk menerbitkan snapshot dari pemilik baru. `cmd/api` belum memiliki sakelar untuk melepas booking, sehingga peralihan produksi memerlukan pemisahan pemilik lama sebelum trafik dialihkan.

### Menjalankan identity mandiri

Siapkan database PostgreSQL kosong khusus identity. Ekspor `DATABASE_URL`, `NATS_URL` untuk JetStream, dan `REDIS_URL` untuk sesi. Gunakan broker dan database logis Redis yang sama pada layanan pemverifikasi agar logout berlaku lintas layanan. Setel `IDENTITY_JWKS_URL` pada proses pemverifikasi ke `http://127.0.0.1:28496/.well-known/jwks.json` untuk proses lokal, atau gunakan alamat identity yang dapat dijangkau dari jaringan layanan. Identity memverifikasi token memakai kunci publik lokal dan tidak membaca `IDENTITY_JWKS_URL`, alamat payment, atau token payment.

Setel `JWT_SIGNING_KEY`, `JWT_EXPIRY_MINUTES`, `REFRESH_TOKEN_EXPIRY_DAYS`, `COOKIE_SECURE`, `CORS_ALLOWED_ORIGINS`, dan `SWAGGER_ENABLED` sesuai lingkungan. `UPLOADS_DIR` harus dapat ditulisi proses identity; nilai bawaan `./uploads`. Jika variabel dari monolith sudah diekspor, hapus atau timpa `HTTP_PORT` agar identity memakai `127.0.0.1:28496`. Dari `backend/`:

```bash
go run ./services/identity/cmd
docker build --target service --build-arg SERVICE=identity --build-arg SERVICE_HTTP_PORT=28496 -t bridgecare-identity .
```

Image berjalan sebagai pengguna `app`. Siapkan `identity.env` dengan alamat PostgreSQL, Redis, dan NATS yang dapat dijangkau dari kontainer. Jangan ikut menyalin `HTTP_HOST` dan `HTTP_PORT` monolith ke berkas tersebut. Pasang volume bernama di `/app/uploads` untuk menyimpan berkas antar kontainer. Jika memilih bind mount, siapkan izin tulis direktori host untuk pengguna `app` di dalam kontainer.

```bash
docker run --env-file identity.env -e UPLOADS_DIR=/app/uploads -p 127.0.0.1:28496:28496 --mount type=volume,source=bridgecare-identity-uploads,target=/app/uploads bridgecare-identity
```

Pada origin publik yang sama, arahkan `/api/v1/auth/*`, `/api/v1/uploads/*`, `/api/v1/admin/providers/*` beserta rute induknya, dan `/.well-known/jwks.json` ke identity. Teruskan `/swagger` dan `/swagger/*` ke identity jika Swagger diaktifkan. Saklar `SWAGGER_ENABLED` berlaku sama seperti pada monolith: jika tidak disetel, Swagger hanya aktif pada `APP_ENV=development`.

Untuk data demo, ekspor `APP_ENV=development` atau `test`, `USER_DEFAULT_PASSWORD` (8-72 byte), dan `DATABASE_URL` milik identity. Seed hanya mengisi data identity dengan ID yang sama seperti seed monolith, dapat dijalankan berulang, dan tidak mencetak kata sandi. Untuk memulihkan salinan identity, jalankan `republish` dengan `DATABASE_URL` pemilik data; tanpa argumen tambahan, perintah menerbitkan snapshot pengguna, nakes, dan metadata berkas. Nyalakan relay identity untuk mengirim outbox.

```bash
go run ./services/identity/cmd seed
go run ./services/identity/cmd republish users,providers,files
```

Identity menyimpan izin pasien dan dokter yang menangani konsultasi di `identity_attachment_grants`. Selain pengunggah dan admin, pengguna di luar konsultasi tidak mendapat akses. Unduhan dapat menunggu hingga 700 ms jika izin belum tiba. Dokumen STR/SIP hanya dapat diunduh pengunggah atau admin, meski pernah dirujuk dalam pesan. Monolith memakai pemeriksaan yang sama dan migrasi `000016` mengisi izin lampiran lama. Pada database terpisah, bangun ulang izin dengan `go run ./services/consultation/cmd republish attachments` dari database konsultasi dan biarkan relay konsultasi mengirim event ke identity.

Saat beralih dari monolith, hentikan pemilik lama, tunggu outbox terkirim, lalu pindahkan data identity dan direktori unggahan dengan ID dan nama berkas yang sama. Terapkan migrasi `000016` pada sumber sebelum menyalin metadata agar berkas STR/SIP lama sudah ditandai. Lanjutkan `outbox_seq_seq` dari batas sumber sebelum menerbitkan snapshot baru. Jangan jalankan pemilik lama dan baru pada broker yang sama dengan database berbeda.

### Membuat ulang kode gRPC

Dari `backend/`, jalankan `sh proto/generate.sh`. Skrip memakai Docker `golang:1.26.12-bookworm`, `protoc` 3.21.12 (`3.21.12-3+deb12u1`), `protoc-gen-go` v1.36.12, dan `protoc-gen-go-grpc` v1.6.2. Simpan kedua berkas Go di `proto/payment/v1/` bersama perubahan `.proto`; job lint memeriksa bahwa hasilnya sama.

## Pengujian, Pemeriksaan Statis, dan Kontrak API

Jalankan pemeriksaan format, linter, pemindaian kerentanan, validasi OpenAPI 3.1, dan rangkaian pengujian berdetektor race:

```bash
gofmt -s -w .
go vet ./...
GOMAXPROCS=4 golangci-lint run --concurrency=2
govulncheck ./...
npx --yes @redocly/cli lint docs/openapi/openapi.yaml
GOMAXPROCS=4 go test -p 2 -parallel 2 -v -race -coverprofile=coverage.out ./internal/... ./cmd/... ./services/...
go tool cover -func=coverage.out
```

Dokumentasi kontrak API tersedia sebagai berkas tunggal Spec-First OpenAPI 3.1 di [openapi.yaml](docs/openapi/openapi.yaml) dan rincian per domain di [docs/api/](docs/api/). Panduan perintah harian tercantum di [CLI_CHEATSHEET.md](docs/CLI_CHEATSHEET.md).
