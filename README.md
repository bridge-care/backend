# Bridge Care Backend

Backend Go untuk layanan home care, telekonsultasi, ambulans, pembayaran, dan administrasi Bridge Care. Setiap layanan memiliki database PostgreSQL sendiri. Layanan bertukar event melalui NATS JetStream. Booking, consultation, dan ambulance meminta tagihan ke payment melalui gRPC.

| Layanan | Port HTTP | Tanggung jawab |
| :--- | :--- | :--- |
| `identity` | `28496` | Akun, sesi, JWKS, verifikasi nakes, dan unggahan |
| `booking` | `28495` | Katalog home care, slot, dan pesanan kunjungan |
| `consultation` | `28494` | Jadwal dokter, konsultasi, pesan, dan WebSocket |
| `ambulance` | `28493` | Pesanan darurat, armada, cakupan PostGIS, dan telemetri |
| `payment` | `28491` | Tagihan Midtrans, refund, dan ledger; gRPC pada `28492` |
| `notification` | `28489` | Notifikasi push dan email; HTTP hanya untuk cek kesehatan |
| `reporting` | `28490` | Proyeksi metrik dan audit admin |

## Menjalankan sistem lengkap

Ikuti [panduan Docker Compose di workspace](https://github.com/bridge-care/workspace#menjalankan-secara-lokal) untuk menyiapkan rahasia, database, Redis, NATS JetStream, dan proxy. Dari root workspace yang sudah dikonfigurasi:

```bash
docker compose up -d --build --wait
curl http://127.0.0.1:28488/api/v1/health
```

Akses API, WebSocket, dan Swagger melalui Caddy di `http://127.0.0.1:28488`. Compose tidak memublikasikan port HTTP layanan, gRPC, atau NATS ke host. Kontrak tersedia di [OpenAPI 3.1](docs/openapi/openapi.yaml) dan [rincian API per domain](docs/api/).

## Membangun dan menjalankan layanan sendiri

Gunakan Go sesuai [go.mod](go.mod), atau Docker untuk image. Jalankan perintah berikut dari root repositori `backend/`.

```bash
for service in identity booking consultation ambulance payment notification reporting; do
  go build -o "bin/$service" "./services/$service/cmd" || exit 1
done
```

Untuk Docker, pilih target `service` dan tetapkan `SERVICE_HTTP_PORT` sesuai tabel. Contoh untuk reporting:

```bash
docker build --target service --build-arg SERVICE=reporting --build-arg SERVICE_HTTP_PORT=28490 -t bridgecare-reporting .
```

Image menjalankan `/bin/service` sebagai pengguna `app`. Jika menjalankan identity di kontainer, pasang volume yang dapat ditulisi di `/app/uploads` agar unggahan tetap tersedia setelah kontainer diganti. Jika memublikasikan port untuk pengembangan lokal, ikat ke `127.0.0.1`.

Untuk menjalankan biner di host, siapkan PostgreSQL, NATS JetStream dengan alamat yang dapat dijangkau host, dan Redis sesuai kebutuhan. Database ambulance memerlukan PostGIS. Salin isi [`.env.example`](.env.example) ke berkas lingkungan per layanan, sesuaikan nilainya, lalu ekspor variabel sebelum menjalankan biner. Biner tidak membaca `.env` secara otomatis. Gunakan database milik layanan yang dijalankan. Layanan menerapkan migrasinya saat mulai.

| Variabel | Penggunaan |
| :--- | :--- |
| `APP_ENV`, `DATABASE_URL`, `NATS_URL` | Semua layanan. `APP_ENV` bawaan `development`; database dan broker wajib diisi. |
| `HTTP_HOST`, `HTTP_PORT` | Alamat dengar. Di host, bawaan `127.0.0.1` dan port pada tabel. Biarkan `HTTP_PORT` kosong untuk memakai port masing-masing. |
| `REDIS_URL`, `IDENTITY_JWKS_URL` | Identity memakai Redis. Payment, booking, consultation, ambulance, dan reporting memakai Redis yang sama untuk memeriksa sesi dan JWKS identity untuk memverifikasi token. JWKS lokal berada di `http://127.0.0.1:28496/.well-known/jwks.json`. |
| `JWT_SIGNING_KEY`, `JWT_EXPIRY_MINUTES`, `REFRESH_TOKEN_EXPIRY_DAYS`, `COOKIE_SECURE`, `UPLOADS_DIR`, `SWAGGER_ENABLED` | Khusus identity. Buat `JWT_SIGNING_KEY` dengan `openssl rand -base64 32`. Kunci kosong hanya diizinkan pada `development` dan `test`; token lama tidak berlaku setelah proses dimulai ulang. Jika `SWAGGER_ENABLED` tidak diisi, Swagger hanya aktif pada `development`. |
| `PAYMENT_GRPC_HOST`, `PAYMENT_GRPC_PORT`, `MIDTRANS_SERVER_KEY`, `MIDTRANS_IS_PRODUCTION` | Khusus payment. Gunakan kunci Midtrans sandbox untuk pengembangan. |
| `PAYMENT_GRPC_ADDR`, `PAYMENT_BOOKING_TOKEN`, `PAYMENT_CONSULTATION_TOKEN`, `PAYMENT_AMBULANCE_TOKEN` | Booking, consultation, dan ambulance memakai alamat gRPC payment dan token masing-masing. Setel ketiga token yang sama pada payment. |
| `TURN_URLS`, `TURN_SECRET`, `TURN_TTL_SECONDS` | Opsional untuk TURN pada consultation. |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM_EMAIL`, `SMTP_FROM_NAME`, `SMTP_USER`, `SMTP_PASSWORD`, `FIREBASE_CREDENTIALS_FILE` | Opsional untuk notification. Bila `SMTP_HOST` diisi, isi port dan alamat pengirim; isi pengguna dan kata sandi SMTP berpasangan. |
| `CORS_ALLOWED_ORIGINS`, `TRUSTED_PROXIES`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Atur origin HTTP yang diizinkan, alamat IP atau CIDR proxy yang dikelola, dan tujuan ekspor trace sesuai lingkungan. Bila `TRUSTED_PROXIES` kosong, `X-Forwarded-For` diabaikan. |

Contoh menjalankan identity setelah `DATABASE_URL` dan `NATS_URL` diekspor:

```bash
go run ./services/identity/cmd
curl http://127.0.0.1:28496/api/v1/health
```

Jalankan `go run "./services/$service/cmd"` untuk layanan lain, dengan `service` berisi nama dari tabel dan variabel lingkungan milik layanan tersebut. Nyalakan identity dan payment sebelum layanan pemesan bila ingin menguji alur pembayaran lengkap.

## Mengisi data awal dan menerbitkan ulang snapshot

`seed` hanya tersedia pada `development` dan `test`, dapat dijalankan ulang, dan menerapkan migrasi layanan jika perlu. Khusus identity, ekspor `USER_DEFAULT_PASSWORD` sepanjang 8-72 byte sebelum menjalankan seed. Seed identity mengisi akun dan nakes; booking mengisi katalog, consultation mengisi jadwal dokter, dan ambulance mengisi area cakupan serta armada. Payment, notification, dan reporting tidak memiliki perintah seed.

Untuk perintah dari host, ekspor `APP_ENV=development` dan pilih `DATABASE_URL` milik layanan pada setiap baris. Di Compose, jalankan dari root workspace setelah sistem menyala. Ekspor `USER_DEFAULT_PASSWORD` pada shell untuk baris identity:

```bash
docker compose run --rm --no-deps -e APP_ENV=development -e USER_DEFAULT_PASSWORD identity /bin/service seed
for service in booking consultation ambulance; do
  docker compose run --rm --no-deps -e APP_ENV=development "$service" /bin/service seed || exit 1
done
```

| Layanan | Seed dari `backend/` | Terbitkan ulang snapshot dari `backend/` |
| :--- | :--- | :--- |
| `identity` | `go run ./services/identity/cmd seed` | `go run ./services/identity/cmd republish users,providers,files` |
| `booking` | `go run ./services/booking/cmd seed` | `go run ./services/booking/cmd republish orders` |
| `consultation` | `go run ./services/consultation/cmd seed` | `go run ./services/consultation/cmd republish orders` atau `go run ./services/consultation/cmd republish attachments` |
| `ambulance` | `go run ./services/ambulance/cmd seed` | `go run ./services/ambulance/cmd republish orders` atau `go run ./services/ambulance/cmd republish fleets` |
| `payment` | Tidak tersedia | `go run ./services/payment/cmd republish ledger` |
| `notification` | Tidak tersedia | Tidak tersedia |
| `reporting` | Tidak tersedia | Tidak tersedia |

Jalankan `republish` pada database pemilik data. Perintah menulis snapshot baru ke outbox; relay pada layanan sumber meneruskannya ke JetStream. Notification tidak mengantrekan notifikasi dari snapshot. Snapshot `files` tidak menyalin berkas fisik; gunakan snapshot `attachments` untuk membangun ulang izin dari pesan konsultasi yang tersimpan.

## Pengujian dan CI

Siapkan Docker untuk tes integrasi dan end-to-end yang memakai Testcontainers. Dari `backend/`:

```bash
GOMAXPROCS=4 go test -p 2 -parallel 2 -race ./...
go vet ./...
scripts/ci/domain-names.sh
scripts/ci/e2e-tests.sh check
```

Bila memakai `TEST_DATABASE_URL` dan `TEST_REDIS_URL`, setel keduanya hanya ke database khusus tes. Tes mengosongkan tabel dan Redis. Jalankan paket secara berurutan dengan `-p 1 -parallel 1` saat infrastruktur tes dipakai bersama.

[Backend CI](.github/workflows/ci.yml) membagi tes dengan detektor race menjadi `e2e-payment` (alur pembayaran), `e2e-standalone` (layanan mandiri), `e2e-core` (alur lintas layanan lain), `heavy` (database dan paket identity, payment, ambulance, consultation, booking), dan `rest` (paket lain). CI juga memeriksa format, nama domain, pembagian tes E2E, hasil pembuatan kode gRPC, `go vet`, build tujuh biner, linter, dan kerentanan dependensi.

Lihat [panduan CLI](docs/CLI_CHEATSHEET.md) untuk menjalankan satu kelompok E2E, memeriksa kontrak OpenAPI, atau membuat ulang kode gRPC.
