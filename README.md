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
- `internal/domain/admin`: Verifikasi berkas STR/SIP tenaga kesehatan, manajemen katalog layanan dan armada ambulans, paginasi kursor buku besar dan jejak audit naratif, penyelesaian pengembalian dana manual ke entri `DEBIT`, serta metrik operasional.
- `internal/platform/`: Paket fondasi lintas domain untuk konfigurasi lingkungan, kolam koneksi PostgreSQL, migrator skema, klien Redis, broker Pub/Sub, audit naratif, otorisasi RBAC/ABAC, notifikasi SMTP/FCM, penyimpanan berkas, serta format amplop respons JSON terstandar.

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
- `DATABASE_URL`: String koneksi PostgreSQL 16 PostGIS sasaran (bawaan `postgres://bridgecare_user:bridgecare_password@127.0.0.1:28482/bridgecare_db?sslmode=disable`).
- `REDIS_URL`: String koneksi Redis sasaran (bawaan `redis://127.0.0.1:28483/0`).
- `JWT_SECRET` dan `JWT_REFRESH_SECRET`: Kunci penanda token akses serta refresh acak yang kuat.
- `MIDTRANS_SERVER_KEY` dan `MIDTRANS_CLIENT_KEY`: Kredensial sandbox atau produksi Midtrans (kosong memicu respons sandbox simulasi atau penolakan fail-closed pada webhook).
- `SWAGGER_ENABLED`: Atur `true` untuk menyajikan `/swagger/openapi.yaml` saat pengembangan lokal atau `false` saat `APP_ENV=production` agar mengembalikan HTTP `404`.
- `TURN_URLS`, `TURN_SECRET`, dan `TURN_TTL_SECONDS`: Konfigurasi server TURN untuk menerbitkan kredensial HMAC-SHA1 sementara pada `GET /api/v1/consultations/ice-servers`.

## Menjalankan Layanan Secara Lokal

Jalankan server HTTP API dan proses background worker dari direktori `backend/`:

```bash
go run cmd/seed/main.go
go run cmd/api/main.go
go run cmd/worker/main.go
```

Periksa kesehatan server API pada `127.0.0.1:28480`:

```bash
curl -i http://127.0.0.1:28480/api/v1/health
```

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
