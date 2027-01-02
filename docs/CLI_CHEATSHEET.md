# Panduan CLI Backend

Lihat [README](../README.md) untuk menjalankan Docker Compose, membangun tujuh biner, mengisi data awal, dan menerbitkan ulang snapshot. Perintah Go berikut dijalankan dari `backend/`.

## Pengujian

```bash
GOMAXPROCS=4 go test -p 2 -parallel 2 -race -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
```

Tes integrasi memakai Docker melalui Testcontainers. Untuk database tes yang dikonfigurasi sendiri, ekspor `TEST_DATABASE_URL` dan `TEST_REDIS_URL` ke penyimpanan khusus tes, lalu pakai `-p 1 -parallel 1`. Tes dapat menjalankan `TRUNCATE` dan `FLUSHDB`.

Untuk menjalankan salah satu kelompok E2E, ganti `payment` dengan `standalone` atau `core`:

```bash
GOMAXPROCS=4 go test -p 2 -parallel 2 -race -run "$(scripts/ci/e2e-tests.sh payment)" ./internal/e2e/...
```

## Pemeriksaan kode dan kontrak

```bash
test -z "$(gofmt -s -l .)"
go vet ./...
GOMAXPROCS=4 golangci-lint run --concurrency=2
govulncheck ./...
scripts/ci/domain-names.sh
scripts/ci/e2e-tests.sh check
go test ./services/identity/cmd -run '^TestIdentitySwaggerRoutes$'
npx --yes @redocly/cli lint docs/openapi/openapi.yaml
```

Jalankan `sh proto/generate.sh` dengan Docker setelah mengubah protobuf payment. Simpan hasil di `proto/payment/v1/` bersama perubahan `.proto`.

## Pemindahan data dari skema lama

Jika masih menyimpan database monolith, lihat [panduan pemindahan data di workspace](https://github.com/bridge-care/workspace/blob/main/docs/CLI_CHEATSHEET.md#pemindahan-data-monolith). Migrasi sumber tersedia pada commit backend `69e7ff5`. Gunakan Git untuk melihat daftar migrasi dan membaca SQL tanpa mengganti checkout:

```bash
git ls-tree --name-only 69e7ff5:migrations
git show 69e7ff5:migrations/000016_create_identity_attachment_grants.up.sql
```

Migrasi historis itu hanya untuk database sumber. `internal/testutil/testdata/migrations` adalah skema gabungan khusus tes. Database tujuan memakai migrasi masing-masing layanan.
