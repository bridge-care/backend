# Panduan Perintah Baris Perintah (CLI Cheatsheet) Backend

Dokumen ini memuat kumpulan perintah operasional untuk pengembangan backend Golang pada proyek Bridge Care.

## 1. Menjalankan Layanan di Lingkungan Lokal (Mode Hybrid Host)

Jalankan layanan infrastruktur dari direktori root workspace memakai `docker compose up -d postgres redis mailpit`, lalu pastikan berkas `.env` backend mengarah ke `HTTP_HOST=127.0.0.1`, `HTTP_PORT=28480`, PostgreSQL (`127.0.0.1:28482`), Redis (`127.0.0.1:28483/0`), dan Mailpit SMTP (`127.0.0.1:28485`).

### A. Menjalankan Server HTTP API dan WebSocket (127.0.0.1:28480)
```bash
go run cmd/api/main.go
```

### B. Menjalankan Worker untuk Compose Lama

API menjalankan penjadwal dan rekonsiliasi. Proses ini tidak menjalankan pekerjaan latar.
```bash
go run cmd/worker/main.go
```

### C. Menjalankan Seeder Data Awal (Non-Produksi)
Setel `USER_DEFAULT_PASSWORD` (8-72 byte) sebelum menjalankan seeder; ditolak saat `APP_ENV=production`:
```bash
USER_DEFAULT_PASSWORD="<kata_sandi_uji>" go run cmd/seed/main.go
```

### D. Mengisi Ulang Salinan Identity dan Reporting

Jalankan pada database sumber yang sudah dimigrasikan. Relay API akan memproses event baru, baik lewat broker di `NATS_URL` maupun di proses API yang sama jika nilainya kosong.

```bash
go run ./cmd/republish -only=users,providers,files
go run ./cmd/republish -only=orders,fleets,ledger
```

Tanpa `-only`, semua jenis snapshot dibuat. Untuk layanan terpisah, gunakan `go run ./cmd/republish -relay` dengan `NATS_URL` broker tujuan dan salinan database sumber yang outbox lamanya sudah terkirim. Mode ini mengirim outbox tanpa konsumen monolith. Hentikan setelah proyeksi terisi. Di image produksi, biner tersedia di `/bin/republish`.

### E. Menjalankan dengan Live Reload (Air)
```bash
go install github.com/air-verse/air@latest
air
```

### F. Menjalankan Notification atau Reporting

Gunakan database khusus per layanan, NATS JetStream, dan variabel lingkungan sesuai [README](../README.md#menjalankan-satu-layanan-terpisah). Jalankan dari direktori `backend/`:

```bash
go run ./services/notification/cmd
go run ./services/reporting/cmd
docker build --target service --build-arg SERVICE=notification -t bridgecare-notification .
docker build --target service --build-arg SERVICE=reporting -t bridgecare-reporting .
```

### G. Menjalankan Booking Mandiri (127.0.0.1:28495)

Ekspor variabel [booking](../README.md#menjalankan-booking-mandiri) sebelum menjalankan layanan atau menerbitkan ulang snapshot pesanan.

```bash
go run ./services/booking/cmd
go run ./services/booking/cmd republish orders
docker build --target service --build-arg SERVICE=booking --build-arg SERVICE_HTTP_PORT=28495 -t bridgecare-booking .
```

## 2. Pengujian Otomatis dan Cakupan Kode

### A. Pengujian Unit & Integrasi via testcontainers-go
`testutil.SetupTestEnv` memakai ulang 1 pasang kontainer PostGIS 16 dan Redis per paket melalui singleton `sync.Once` serta menjalankan `TRUNCATE`/`FLUSHDB` sebelum tiap tes; uji migrasi dan rollback skema memakai `SetupIsolatedTestEnv`:
```bash
GOMAXPROCS=4 go test -p 2 -parallel 2 -race -coverprofile=coverage.out ./internal/... ./cmd/... ./services/...
go tool cover -func=coverage.out
```

Bila `TEST_DATABASE_URL` dan `TEST_REDIS_URL` diekspor eksplisit di proses (tanpa auto-load `.env`), wajib pakai `-p 1`:
```bash
TEST_DATABASE_URL="<dsn_uji>" TEST_REDIS_URL="<redis_uji>" GOMAXPROCS=4 go test -p 1 -parallel 1 -race ./internal/... ./cmd/... ./services/...
```

### B. Pengujian pada Paket Domain Spesifik
```bash
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/domain/auth/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./services/booking/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./services/ambulance/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./services/consultation/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./services/payment/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/e2e/... ./internal/architecture/... -run TestAdmin
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/e2e/...
```

## 3. Kompilasi Biner Executable

```bash
go build ./...
go build -o bin/api cmd/api/main.go
go build -o bin/worker cmd/worker/main.go
go build -o bin/seed cmd/seed/main.go
go build -o bin/republish ./cmd/republish
```

## 4. Manajemen Dependensi Modul Go

```bash
go mod tidy
go mod download
```

## 5. Operasional Kontainer Dependensi (Dari Root Workspace)

```bash
docker compose up -d postgres redis mailpit
docker compose logs -f postgres redis mailpit
```

## 6. Analisis Statis, Keamanan Dependensi, Pemformatan, dan Kontrak OpenAPI 3.1

### A. Pemformatan dan Analisis Kode Go
```bash
export PATH="$PATH:$(go env GOPATH)/bin"
gofmt -s -w .
go vet ./...
GOMAXPROCS=4 golangci-lint run --concurrency=2
govulncheck ./...
```

### B. Validasi Spesifikasi Spec-First OpenAPI 3.1
```bash
go test -v ./cmd/api -run TestOpenAPISpec
npx --yes @redocly/cli lint docs/openapi/openapi.yaml
```
