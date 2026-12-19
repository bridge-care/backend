# Backend Specialist Agent Context & Engineering Guidelines

## Repository: bridge-care/backend

Dokumen ini mendefinisikan standar teknis, aturan sintaksis, dan konvensi Clean Modular Monolith untuk AI Agent yang beroperasi pada codebase Golang Backend Bridge Care.

### 1. Konvensi Codebase & Arsitektur

1. Router: `go-chi/chi/v5` dengan standard HTTP handler `http.HandlerFunc`.
2. Domain Isolation: Seluruh domain logika (`auth`, `booking`, `consultation`, `ambulance`, `payment`) terletak di bawah `internal/` dan dilarang memiliki dependensi siklik.
3. Format Codeblock: Dilarang keras menuliskan komentar dalam bentuk apa pun di dalam codeblock sintaksis (Go, SQL, JSON, Shell). Seluruh rasionalisasi diletakkan di luar codeblock.
4. Nilai Nominal: Seluruh representasi moneter menggunakan tipe numerik dengan presisi dua desimal (`NUMERIC(12, 2)` di PostgreSQL dan representasi desimal presisi tinggi di Go). Dilarang menggunakan tipe `float64` untuk komputasi finansial.

### 2. Penanganan Konkurensi & Mutex

#### 2.1 Soft-Lock Slot Paramedis (Redis)
Instruksi penguncian slot sebelum pembayaran:

```text
SET lock:slot:{provider_id}:{slot_epoch} {user_id} NX EX 900
```

Kunci harus dilepas (`DEL`) saat booking terkonfirmasi atau dibatalkan. Jika transaksi pembayaran kedaluwarsa, kunci akan terhapus otomatis setelah 900 detik.

#### 2.2 Hard-Lock Exclusion Constraint (PostgreSQL 16)
Pengecekan tumpang tindih dilakukan oleh ekstensi `btree_gist`:

```sql
ALTER TABLE home_care_bookings
ADD CONSTRAINT exclude_provider_overlapping_confirmed_bookings
EXCLUDE USING gist (
    healthcare_provider_id WITH =,
    booking_period WITH &&
) WHERE (status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE'));
```

Jika terjadi pelanggaran constraint ini saat pemrosesan webhook Midtrans, sistem wajib memutasi status order ke `REQUIRES_REFUND`.

### 3. Protokol WebSocket Telekonsultasi

#### 3.1 Handshake Ticket Verification (Single-Use via Lua)
Verifikasi tiket autentikasi pada Redis wajib menggunakan skrip atomik Lua berikut:

```lua
local val = redis.call('GET', KEYS[1])
if val then
    redis.call('DEL', KEYS[1])
    return val
else
    return nil
end
```

#### 3.2 Pub/Sub Scaling & Session Hard-Timeout
1. Komunikasi chat dan pertukaran WebRTC signaling disalurkan ke Redis channel `consultation:channel:{id}`.
2. Durasi maksimal telekonsultasi adalah 1.800 detik (30 menit).
3. Worker memantau batas waktu sesi menggunakan Redis ticker. Ketika durasi tercapai, sistem mempublikasikan sinyal diskoneksi dan menutup WebSocket frame dengan code `1000`.

### 4. Pola Dispatch Ambulans

Pencarian armada ambulans terdekat dengan status `AVAILABLE` wajib menggunakan row-level lock non-blocking:

```sql
SELECT id FROM ambulance_fleets
WHERE operational_status = 'AVAILABLE'
  AND is_active = TRUE
ORDER BY ST_Distance(current_location, ST_SetSRID(ST_MakePoint(pickup_lng, pickup_lat), 4326)) ASC
LIMIT 1
FOR UPDATE SKIP LOCKED;
```

Jika PostGIS tidak tersedia, gunakan fallback komputasi Haversine di tingkat aplikasi.

### 5. Idempotensi Payment Webhook (Midtrans)

1. Handler webhook wajib mengunci order_id via Redis mutex (`SET lock:webhook:{order_id} 1 NX EX 30`).
2. Validasi hash SHA-512:
   `SHA512(order_id + status_code + gross_amount + server_key)`
3. Validasi kesesuaian nilai tagihan:
   Nilai `gross_amount` dari payload wajib identik dengan `total_amount` pada database pesanan.
4. Setiap transaksi tercatat pada tabel `payment_webhook_events` dengan constraint unik `(order_id, transaction_status)`.

### 6. Protokol Pengujian Otomatis & Standar Cakupan (Automated Testing & Coverage)

Setiap implementasi logika bisnis wajib disertai berkas pengujian otomatis tanpa pengecualian.

#### 6.1 Klasifikasi Pengujian
1. **Unit Testing:** Pengujian isolasi fungsi, helper kalkulasi Haversine, parsing token, dan validasi DTO tanpa dependensi eksternal.
2. **Integration Testing:** Pengujian interaksi modul terhadap container nyata PostgreSQL dan Redis (menggunakan testcontainers-go atau database uji lokal terisolasi).
3. **End-to-End (E2E) Workflow Testing:** Pengujian simulasi alur bisnis menyeluruh:
   - Skenario Concurrency Stress Test: 100 panggilan konkuren ke satu slot waktu identik wajib menghasilkan tepat 1 status sukses dan 99 penolakan `409 Conflict`.
   - Skenario Webhook Idempotency: Pengiriman payload webhook Midtrans berulang wajib menghasilkan respons `200 OK` tanpa mutasi saldo/status kedua kali.
   - Skenario Late-Webhook Refund: Simulasi pembayaran tiba setelah slot direbut transaksi lain wajib memicu mutasi `REQUIRES_REFUND` dan pencatatan ledger kompensasi.
   - Skenario WebSocket Lifespan: Simulasi koneksi dengan tiket single-use, pertukaran pesan chat, dan terminasi paksa detik 1.800.

#### 6.2 Target Cakupan Pengujian (Code Coverage)
1. Pull Request inkremental (awal dan tengah pengembangan):
   - Wajib lolos `gofmt`, `go vet`, `golangci-lint`, `govulncheck`, serta seluruh pengujian unit, integrasi, dan E2E dengan flag `-race` untuk alur bisnis dan invarian sistem pada domain yang dikerjakan.
   - Angka statement coverage dicatat sebagai informasi baseline tanpa memblokir penggabungan Pull Request.
2. Gerbang rilis akhir (sebelum seluruh layanan rilis produksi):
   - Statement coverage gabungan pada package `internal/` wajib mencapai minimum **85%** setelah seluruh domain (`auth`, `booking`, `payment`, `consultation`, `ambulance`) selesai diintegrasikan.
3. Percabangan invarian bisnis inti pada domain yang dikerjakan (mutasi status transaksi, verifikasi hash SHA-512, serta penanganan benturan constraint basis data dan kompensasi `REQUIRES_REFUND`) wajib tercakup penuh oleh pengujian otomatis.

#### 6.3 Perintah Eksekusi Pengujian Mandiri
Untuk mencegah saturasi CPU bersama kontainer Docker di mesin host lokal, pengujian lokal wajib mengikuti profil kapasitas host (pada kondisi normal 8 thread: `GOMAXPROCS=4`, `-p 2 -parallel 2`). Jangan menurunkan konkurensi di bawah profil terhitung tanpa alasan terukur.

1. Saat memperbaiki kegagalan, jalankan ulang paket terdampak atau gagal terlebih dahulu:

```bash
GOMAXPROCS=4 go test -p 2 -parallel 2 -race ./internal/domain/<nama_paket>
```

2. Setelah hijau, jalankan suite penuh dengan `-race` sekali sebagai gerbang akhir sebelum PR:

```bash
GOMAXPROCS=4 go test -p 2 -parallel 2 -race -coverprofile=coverage.out ./internal/... ./cmd/...
go tool cover -func=coverage.out
```

`internal/testutil.SetupTestEnv` memakai ulang 1 pasang kontainer PostGIS + Redis per paket melalui singleton `sync.Once` dan menjalankan reset state (`TRUNCATE`/`FLUSHDB`) sebelum tiap tes. Uji migrasi atau rollback skema wajib memakai `SetupIsolatedTestEnv`. Bila `TEST_DATABASE_URL` dan `TEST_REDIS_URL` diekspor eksplisit di proses (tanpa auto-load `.env`), wajib gunakan `-p 1` agar pembersihan tabel antar paket tidak bertabrakan.

### 7. Kewajiban Pembaruan Berkelanjutan CLI Cheatsheet

Agent wajib secara konsisten memeriksa dan memperbarui berkas `docs/CLI_CHEATSHEET.md` secara paralel setiap kali terdapat:
1. Penambahan perintah CLI baru (seperti eksekusi biner API, worker, seeder, maupun tools pengembangan seperti Air).
2. Perubahan flag runtime atau sintaksis perintah pengujian dan kompilasi.
3. Penyesuaian atau penambahan instruksi operasional kontainer Docker.

### 8. Protokol Linter & Formatter Pra-Commit

Agent WAJIB menjalankan verifikasi dan perapian kode sebelum meminta persetujuan commit:

1. Perapian Sintaksis Idiomatis Go:
```bash
gofmt -s -w .
```

2. Analisis Statis Bawaan Go:
```bash
go vet ./...
```

3. Analisis Kualitas dan Keamanan Kode (dibatasi `concurrency: 2` agar selaras dengan `.golangci.yml`):
```bash
GOMAXPROCS=4 golangci-lint run --concurrency=2
```
Seluruh temuan linter wajib diselesaikan sebelum pengajuan status selesai.