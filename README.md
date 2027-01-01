# Bridge Care Backend

Layanan backend modular monolith berbasis Go untuk platform layanan kesehatan terintegrasi Bridge Care, meliputi manajemen identitas, penjadwalan home care, pembayaran Midtrans idempoten, telekonsultasi waktu nyata berbasis WebSocket dan sinyal WebRTC, penugasan ambulans geospasial, serta konsol audit administrator.

## Arsitektur Modular

- `cmd/api`: Server HTTP API dan gateway WebSocket dengan middleware log terstruktur JSON, korelasi `X-Request-ID`, pembatasan asal CORS, serta penyajian kontrak OpenAPI berbasis saklar konfigurasi.
- `cmd/worker`: Proses latar belakang terpisah untuk penjadwal Redis Sorted Set berinterval 1 detik dan rekonsiliasi transaksi kedaluwarsa serta batas ruang tunggu berinterval 60 detik.
- `cmd/seed`: Utilitas inisialisasi akun demo, katalog layanan, jadwal dokter, area cakupan poligon ambulans, dan armada awal.
- `internal/domain/auth`: Registrasi pasien maupun tenaga kesehatan, autentikasi JWT ganda dengan rotasi dan daftar hitam token Redis, serta pemeliharaan profil akun.
- `internal/domain/booking`: Katalog layanan klinis, penjadwalan slot `home_care_bookings` anti-irisan berbasis PostgreSQL `btree_gist` dan kunci distribusi Redis, alur status layanan, serta ringkasan tindakan medis.
- `internal/domain/payment`: Inisiasi Midtrans Snap, verifikasi callback SHA-512 idempoten berproteksi kunci mutex Redis, mutasi atomik status target, serta buku besar berantai berbasis penguncian penasihat PostgreSQL.
- `internal/domain/consultation`: Jadwal dan kuota sesi dokter, tiket WebSocket Lua sekali pakai 30 detik, hub WebSocket berkanal tulis tunggal, sinyal WebRTC beserta kredensial TURN HMAC-SHA1, terminasi dini oleh dokter, dan resume medis.
- `internal/domain/ambulance`: Validasi titik jemput poligon PostGIS dengan cadangan ray-casting, pemilihan armada terdekat ber-kunci non-blocking `FOR UPDATE SKIP LOCKED`, isolasi telemetri GPS pada `ambulance_telemetry_locations`, gateway pelacakan pasien dan radar dispatcher, serta tagihan pasca-layanan Midtrans.
- Rute `/api/v1/admin` tetap sama. Verifikasi nakes dimiliki auth, katalog dimiliki booking, armada dimiliki ambulance, dan buku besar serta refund dimiliki payment. Domain reporting menyajikan metrik dan audit dari event. Domain notification mengirim email dan push dari antrean pengiriman.
- `internal/platform/`: Fondasi lintas domain untuk konfigurasi, PostgreSQL, migrasi, Redis, event, audit, otorisasi, penyimpanan berkas, dan respons HTTP.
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
- `DATABASE_URL`: URL koneksi PostgreSQL wajib untuk API, worker, dan seeder. Ganti `GANTI_PASSWORD` pada templat dengan kata sandi PostgreSQL yang dipakai.
- `REDIS_URL`: String koneksi Redis sasaran (bawaan `redis://127.0.0.1:28483/0`).
- `NATS_URL`: Alamat broker NATS JetStream. Jika kosong, relay API meneruskan event ke konsumen di proses yang sama. Worker tidak menjalankan relay.
- `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`: URL tujuan ekspor trace API. Kosong berarti trace tidak diekspor.
- `JWT_SIGNING_KEY`: Seed Ed25519 dalam base64 standar untuk menandatangani token akses dan refresh. Buat dengan `openssl rand -base64 32`. API mewajibkannya di luar `development` dan `test`. Pada kedua lingkungan itu, nilai kosong menghasilkan kunci sementara dan token lama tidak berlaku setelah API dimulai ulang. Worker dan seeder tidak membutuhkannya.
- `MIDTRANS_SERVER_KEY` dan `MIDTRANS_CLIENT_KEY`: Kredensial sandbox atau produksi Midtrans (kosong memicu respons sandbox simulasi atau penolakan fail-closed pada webhook).
- `SWAGGER_ENABLED`: Atur `true` untuk menyajikan `/swagger/openapi.yaml` saat pengembangan lokal atau `false` saat `APP_ENV=production` agar mengembalikan HTTP `404`.
- `TURN_URLS`, `TURN_SECRET`, dan `TURN_TTL_SECONDS`: Konfigurasi server TURN untuk menerbitkan kredensial HMAC-SHA1 sementara pada `GET /api/v1/consultations/ice-servers`.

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

Hentikan API dan worker versi lama sebelum menerapkan migrasi `000014`. Setelah dinyalakan kembali, API menjalankan relay untuk saga, audit, dan proyeksi; menjalankan pengirim notifikasi; serta mencoba ulang tagihan ambulans yang tertunda. Worker tetap menangani kedaluwarsa, SLA ruang tunggu, dan rekonsiliasi settlement tanpa menjalankan relay.

Periksa kesehatan server API pada `127.0.0.1:28480`:

```bash
curl -i http://127.0.0.1:28480/api/v1/health
```

### Menjalankan satu layanan terpisah

Siapkan database PostgreSQL kosong khusus layanan dan NATS dengan JetStream. Di shell, ekspor `DATABASE_URL` untuk database layanan dan `NATS_URL` untuk broker. Untuk reporting, ekspor `IDENTITY_JWKS_URL` (URL lengkap `/.well-known/jwks.json`) dan `REDIS_URL` yang menunjuk ke database logis Redis milik identity. Binary layanan hanya membaca variabel yang diekspor, bukan berkas `.env`.

Dari `backend/`, pilih salah satu perintah. Migrasi tertanam di binary. Layanan menolak database yang riwayat migrasinya tidak dikenali:

```bash
go run ./services/notification/cmd
go run ./services/reporting/cmd
```

Notification hanya membuka `/api/v1/health` di `127.0.0.1:28489`; reporting memakai `127.0.0.1:28490` dan juga menyajikan rute admin metrik dan audit. Port reporting berada di luar blok awal ADR-010 karena seluruh port lain sudah dialokasikan. Timpakan `HTTP_HOST` dan `HTTP_PORT` bila perlu. SMTP dan Firebase opsional; jika mengisi `SMTP_HOST`, isi juga `SMTP_PORT` (1-65535) dan `SMTP_FROM_EMAIL`. Isi `SMTP_USER` dan `SMTP_PASSWORD` berpasangan.

Jangan menjalankan `cmd/api` dengan NATS yang sama dengan layanan terpisah: nama durable sama sehingga keduanya berebut dan mengakui pesan untuk database berbeda. Untuk membangun ulang proyeksi, gunakan salinan database sumber dengan outbox lama yang sudah terkirim dan broker terpisah. Dari `backend/`, jalankan `go run ./cmd/republish -relay` dengan `DATABASE_URL` sumber dan `NATS_URL` broker tujuan. Perintah menerbitkan seluruh outbox yang belum terkirim tanpa menjalankan konsumen monolith; hentikan setelah proyeksi terisi. Snapshot tidak memicu notifikasi. Salin `device_tokens`, `notification_logs`, dan `audit_logs` secara terpisah bila perlu mempertahankan data tersebut; republish tidak mengisinya.

Gunakan `docker build --target service --build-arg SERVICE=notification -t bridgecare-notification .` atau ganti `notification` dengan `reporting`. Image memakai pengguna `app` dan tidak perlu menyalin berkas migrasi. Port HTTP di dalam kontainer bawaan `28489`; jika memublikasikannya, ikat port host ke `127.0.0.1`.

## Pengujian, Pemeriksaan Statis, dan Kontrak API

Jalankan pemeriksaan format, linter, pemindaian kerentanan, validasi OpenAPI 3.1, dan rangkaian pengujian berdetektor race:

```bash
gofmt -s -w .
go vet ./...
GOMAXPROCS=4 golangci-lint run --concurrency=2
govulncheck ./...
npx --yes @redocly/cli lint docs/openapi/openapi.yaml
GOMAXPROCS=4 go test -p 2 -parallel 2 -v -race -coverprofile=coverage.out ./internal/...
go tool cover -func=coverage.out
```

Dokumentasi kontrak API tersedia sebagai berkas tunggal Spec-First OpenAPI 3.1 di [openapi.yaml](docs/openapi/openapi.yaml) dan rincian per domain di [docs/api/](docs/api/). Panduan perintah harian tercantum di [CLI_CHEATSHEET.md](docs/CLI_CHEATSHEET.md).
