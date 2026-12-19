# Panduan Perintah Baris Perintah (CLI Cheatsheet) Backend

Dokumen ini memuat kumpulan perintah operasional untuk pengembangan backend Golang pada proyek Bridge Care.

## 1. Menjalankan Layanan di Lingkungan Lokal (Mode Hybrid Host)

Jalankan layanan infrastruktur dari direktori root workspace memakai `docker compose up -d postgres redis mailpit`, lalu pastikan berkas `.env` backend mengarah ke `HTTP_HOST=127.0.0.1`, `HTTP_PORT=28480`, PostgreSQL (`127.0.0.1:28482`), Redis (`127.0.0.1:28483/0`), dan Mailpit SMTP (`127.0.0.1:28485`).

### A. Menjalankan Server HTTP API dan WebSocket (127.0.0.1:28480)
```bash
go run cmd/api/main.go
```

### B. Menjalankan Background Worker (Penjadwal ZSET 1 Detik & Rekonsiliasi 60 Detik)
```bash
go run cmd/worker/main.go
```

### C. Menjalankan Seeder Data Awal
```bash
go run cmd/seed/main.go
```

### D. Menjalankan dengan Live Reload (Air)
```bash
go install github.com/air-verse/air@latest
air
```

## 2. Pengujian Otomatis dan Cakupan Kode

### A. Pengujian Unit & Integrasi via testcontainers-go
`testutil.SetupTestEnv` selalu menjalankan kontainer PostGIS 16 dan Redis secara terisolasi melalui `testcontainers-go`:
```bash
GOMAXPROCS=4 go test -p 2 -parallel 2 -v -race -coverprofile=coverage.out ./internal/...
go tool cover -func=coverage.out
```

### B. Pengujian pada Paket Domain Spesifik
```bash
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/domain/auth/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/domain/booking/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/domain/consultation/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/domain/ambulance/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/domain/payment/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/domain/admin/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/worker/...
GOMAXPROCS=4 go test -p 1 -parallel 2 -v -race ./internal/e2e/...
```

## 3. Kompilasi Biner Executable

```bash
go build ./...
go build -o bin/api cmd/api/main.go
go build -o bin/worker cmd/worker/main.go
go build -o bin/seed cmd/seed/main.go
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
