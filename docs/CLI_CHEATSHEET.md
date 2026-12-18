# Panduan Perintah Baris Perintah (CLI Cheatsheet) Backend

Dokumen ini memuat kumpulan perintah operasional yang sering digunakan untuk pengembangan backend Golang pada proyek Bridge Care.

---

## 1. Menjalankan Aplikasi di Lingkungan Lokal

### A. Menjalankan Server HTTP API
Biner otomatis membaca berkas `.env` pada direktori kerja (contoh `HTTP_PORT=28480` pada `127.0.0.1:28480`):
```bash
go run cmd/api/main.go
```

### B. Menjalankan Background Worker
```bash
go run cmd/worker/main.go
```

### C. Menjalankan Seeder Data Awal
```bash
go run cmd/seed/main.go
```

### D. Menjalankan dengan Live Reload (Hot Reload ala npm run dev)
Instalasi Air:
```bash
go install github.com/air-verse/air@latest
```
Menjalankan Air:
```bash
air
```

---

## 2. Pengujian dan Validasi Kode

### A. Menjalankan Seluruh Unit Test dan Cakupan Kode
```bash
go test -v -cover ./...
```

### B. Menjalankan Test pada Paket Tertentu
```bash
go test -v ./internal/domain/auth/...
go test -v ./internal/domain/booking/...
go test -v ./internal/domain/consultation/...
go test -v ./internal/domain/ambulance/...
go test -v ./internal/domain/payment/...
```

### C. Menghasilkan Laporan Cakupan Kode ke Berkas
Mode bawaan memakai kontainer terisolasi via `testcontainers-go`:
```bash
go test -v -race -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
```

Mode basis data dan Redis shared lokal (memakai `TEST_DATABASE_URL` dan `TEST_REDIS_URL` yang terisolasi pada basis data uji):
```bash
TEST_DATABASE_URL="postgres://bridgecare_user:<password>@127.0.0.1:5432/bridgecare_test?sslmode=disable" \
TEST_REDIS_URL="redis://127.0.0.1:6379/8" \
go test -v -race -coverprofile=coverage.out ./...
```

---

## 3. Kompilasi dan Build Biner Produksi

### A. Verifikasi Kompilasi Seluruh Paket
```bash
go build ./...
```

### B. Kompilasi Biner Executable Mandiri
```bash
go build -o bin/api cmd/api/main.go
go build -o bin/worker cmd/worker/main.go
go build -o bin/seed cmd/seed/main.go
```

---

## 4. Manajemen Dependensi Modul Go

### A. Menyelaraskan Berkas go.mod dan go.sum
```bash
go mod tidy
```

### B. Memasang Dependensi Pihak Ketiga Baru
```bash
go get <nama-package>
```

### C. Mengunduh Dependensi yang Tercatat di go.mod
```bash
go mod download
```

---

## 5. Operasional Melalui Docker Compose (Dari Root Workspace)

### A. Menjalankan Database PostgreSQL dan Redis Saja
```bash
docker compose up -d postgres redis
```

### B. Menjalankan Backend dengan Hot Reload di Docker (Air)
```bash
docker compose up -d backend
```
Perubahan kode pada direktori backend otomatis disinkronkan ke dalam kontainer melalui volume mount dan memicu kompilasi ulang instan via Air.

### C. Menjalankan Seeder Data Awal di Dalam Kontainer Backend
```bash
docker compose exec backend go run cmd/seed/main.go
```

### D. Menjalankan Pengujian di Dalam Kontainer Backend
```bash
docker compose exec backend go test -v -cover ./...
```

### E. Memeriksa Log Runtime Kontainer Backend
```bash
docker compose logs -f backend
```

---

## 6. Analisis Kode Statis, Keamanan Dependensi & Pemformatan

### A. Pemformatan Kode Otomatis (gofmt)
```bash
gofmt -s -w .
```

### B. Analisis Kode Statis Bawaan (go vet)
```bash
go vet ./...
```

### C. Linter Kualitas & Keamanan (golangci-lint)
```bash
golangci-lint run
```

### D. Pemindaian Kerentanan Dependensi (govulncheck)
```bash
govulncheck ./...
```

## 7. Pembuatan Dokumentasi OpenAPI / Swagger

### A. Regenerasi Spesifikasi Swagger
```bash
swag init -g cmd/api/main.go -o docs/swagger
```


