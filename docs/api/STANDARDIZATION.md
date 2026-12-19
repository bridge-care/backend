# Standarisasi Respons REST API & Kode Kesalahan

## Repositori: bridge-care/backend

Dokumen ini mendefinisikan struktur amplop JSON standar, format penomoran deterministik, dan konvensi query untuk seluruh endpoint REST API backend Bridge Care.

### 1. Struktur Respons Sukses Global

```json
{
  "success": true,
  "message": "Request successful",
  "data": {},
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-9b8c7d6e-5f4a-3b2c-1d0e-9f8a7b6c5d4e"
  }
}
```

Seluruh nilai nominal moneter pada payload JSON diserialisasi sebagai angka desimal presisi tetap tanpa aproksimasi biner `float64`.

### 2. Struktur Respons Kesalahan Global

```json
{
  "success": false,
  "error": {
    "code": "RESOURCE_CONFLICT",
    "message": "The requested resource conflict occurred.",
    "details": [
      {
        "field": "booking_period",
        "issue": "Slot overlap detected"
      }
    ]
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-9b8c7d6e-5f4a-3b2c-1d0e-9f8a7b6c5d4e"
  }
}
```

### 3. Konvensi Penomoran Kode Pesanan Deterministik

Untuk memfasilitasi identifikasi instan pada penanganan webhook pembayaran, format identifier transaksi diklasifikasikan sebagai berikut:

| Domain Layanan | Format Kode Bisnis | Format `order_id` Pembayaran | Contoh Nilai |
| :--- | :--- | :--- | :--- |
| **Home Care** | `HC-YYYYMMDD-XXXX` | `ORDER-HC-YYYYMMDD-XXXX` | `ORDER-HC-20261011-0001` |
| **Telekonsultasi** | `TC-YYYYMMDD-XXXX` | `ORDER-TC-YYYYMMDD-XXXX` | `ORDER-TC-20261011-0012` |
| **Ambulans** | `AMB-YYYYMMDD-XXXX` | `ORDER-AMB-YYYYMMDD-XXXX` | `ORDER-AMB-20261011-0045` |

Keterangan: `XXXX` merupakan sequence numerik heksadesimal 4 karakter yang di-generate deterministik.

### 4. Konvensi Pagination & Query Parameter

Untuk endpoint daftar data:
- `page`: Nomor halaman (integer, default: 1, minimum: 1).
- `limit`: Jumlah entri per halaman (integer, default: 20, maksimum: 100).
- `sort`: Nama kolom pengurutan (contoh: `created_at`).
- `order`: Arah pengurutan (`asc` atau `desc`, default: `desc`).

Format Meta Pagination pada Respons Sukses:

```json
{
  "success": true,
  "message": "Records retrieved successfully",
  "data": [],
  "meta": {
    "page": 1,
    "limit": 20,
    "total_records": 120,
    "total_pages": 6,
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-9b8c7d6e-5f4a-3b2c-1d0e-9f8a7b6c5d4e"
  }
}
```

### 5. Matriks Kode Kesalahan Baku

| Kode Kesalahan | HTTP Status | Keterangan Fungsional |
| :--- | :--- | :--- |
| `UNAUTHORIZED` | 401 | Kredensial tidak valid atau token otentikasi kedaluwarsa |
| `INVALID_TOKEN_TYPE` | 401 | Jenis token tidak sesuai untuk rute otorisasi |
| `TOKEN_REVOKED` | 401 | Token sesi sudah dicabut saat keluar dari aplikasi |
| `INVALID_SIGNATURE` | 401 | Tanda tangan SHA-512 webhook pembayaran tidak sah atau kunci server kosong |
| `FORBIDDEN` | 403 | Pengguna tidak memiliki hak akses role terhadap operasi |
| `NOT_FOUND` | 404 | Entitas data yang dicari tidak ditemukan di basis data |
| `VALIDATION_ERROR` | 422 | Format payload JSON tidak memenuhi spesifikasi skema |
| `OUT_OF_SERVICE_AREA` | 422 | Titik koordinat jemput berada di luar batas operasional |
| `GROSS_AMOUNT_MISMATCH` | 422 | Nilai nominal tagihan webhook berbeda dengan nilai pesanan |
| `RESOURCE_CONFLICT` | 409 | Benturan konkurensi (slot terkunci atau sudah terisi) |
| `SLOT_ALREADY_LOCKED` | 409 | Slot waktu tenaga medis sedang dikunci atau sudah terkonfirmasi |
| `RATE_LIMIT_EXCEEDED`| 429 | Batas kuota panggilan per unit waktu terlampaui (dilengkapi header `Retry-After`) |
| `PAYLOAD_TOO_LARGE` | 413 | Ukuran body JSON melampaui batas maksimal 1 MB |
| `IDEMPOTENCY_CONFLICT` | 409 | Permintaan dengan `Idempotency-Key` yang sama sedang diproses |
| `IDEMPOTENCY_PAYLOAD_MISMATCH` | 422 | `Idempotency-Key` dipakai ulang dengan payload berbeda |
| `ACTIVE_REQUEST_EXISTS` | 409 | Pasien masih memiliki panggilan ambulans aktif |
| `INTERNAL_SERVER_ERROR` | 500 | Kegagalan runtime yang tidak tertangani di sisi backend |
| `SERVICE_UNAVAILABLE` | 503 | Salah satu layanan inti basis data atau Redis tidak dapat dijangkau |
| `AUTH_STORE_UNAVAILABLE` | 503 | Penyimpanan status pencabutan token Redis tidak dapat dijangkau |

### 6. Proteksi HTTP, Pembatasan Laju, & Idempotency-Key

- Seluruh respons HTTP API menyertakan `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`, dan `Content-Security-Policy: frame-ancestors 'none'` (serta `Strict-Transport-Security` di lingkungan non-development/non-test).
- Body JSON dibatasi maksimal 1 MB di luar permintaan unggah multipart.
- Endpoint autentikasi (`/api/v1/auth/login`, `/register/*`, `/refresh`) dan unggah dokumen (`/api/v1/uploads/documents`) menerapkan pembatasan laju berbasis Redis (`HTTP 429` dengan header `Retry-After`).
- Header `Idempotency-Key` (1-128 karakter `[A-Za-z0-9._:-]`) disimpan selama 24 jam pada `POST /api/v1/bookings`, `POST /api/v1/consultations`, `POST /api/v1/ambulance/requests`, dan `POST /api/v1/admin/refunds` dengan verifikasi hash SHA-256 isi permintaan.
