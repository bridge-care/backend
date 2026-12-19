# Kontrak API: Pembayaran & Webhook Midtrans

## 1. POST /api/v1/payments/midtrans-webhook
Menerima callback asinkron notifikasi transaksi pembayaran dari Midtrans. Titik akhir alias `/api/v1/payments/webhooks/midtrans` juga dilayani oleh handler yang sama. Verifikasi SHA-512 bersifat wajib (`HTTP 401` apabila `signature_key` tidak cocok atau kunci server kosong) serta mengembalikan `HTTP 404` untuk `order_id` yang tidak terdaftar dan `HTTP 422` bila nominal `gross_amount` tidak cocok terhadap baris pembayaran maupun nilai otoritatif target layanan, atau bila mata uang berbeda. Status webhook dinormalisasi ke huruf kecil sebelum pencatatan idempotensi. Peristiwa `capture` hanya dianggap lunas apabila `status_code` bernilai `"200"` dan `fraud_status` bernilai `"accept"`; nilai `"challenge"` menahan status `PENDING` dan nilai `"deny"` membatalkan tagihan tertunda. Status terminal `SETTLEMENT`/`CAPTURE` menolak regresi atau benturan peristiwa ganda (hanya mengizinkan transisi `refund` dan `chargeback`). Pada tagihan pasca-layanan ambulans, notifikasi settlement memutasi `ambulance_requests` dari `ARRIVED_HOSPITAL` menjadi `COMPLETED`.

Request Headers:
```text
Content-Type: application/json
User-Agent: Midtrans-Webhook-Agent
```

Request Payload:
```json
{
  "order_id": "ORDER-HC-20261011-0001",
  "transaction_id": "1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d",
  "gross_amount": "450000.00",
  "currency": "IDR",
  "payment_type": "bank_transfer",
  "transaction_time": "2026-10-10 15:20:01",
  "transaction_status": "settlement",
  "fraud_status": "accept",
  "status_code": "200",
  "signature_key": "d718a38a7c2b0c15f9b4c09d57a2c07ef024a1b8c3924e39132541c6d7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2"
}
```

Response (200 OK - Mutasi Berhasil):
```json
{
  "success": true,
  "message": "Webhook event processed",
  "data": {
    "order_id": "ORDER-HC-20261011-0001",
    "action": "MUTATION_APPLIED",
    "status": "CONFIRMED"
  },
  "meta": {
    "timestamp": "2026-10-10T08:20:02Z",
    "request_id": "req-07"
  }
}
```

Response (200 OK - Idempotent Duplikat Diabaikan):
```json
{
  "success": true,
  "message": "Webhook event processed",
  "data": {
    "order_id": "ORDER-HC-20261011-0001",
    "action": "NOOP_DUPLICATE_EVENT_IGNORED",
    "status": "SETTLEMENT"
  },
  "meta": {
    "timestamp": "2026-10-10T08:20:05Z",
    "request_id": "req-08"
  }
}
```

Response (200 OK - Kompensasi Late Webhook):
```json
{
  "success": true,
  "message": "Webhook event processed",
  "data": {
    "order_id": "ORDER-HC-20261011-0001",
    "action": "MUTATION_REQUIRES_REFUND",
    "status": "REQUIRES_REFUND",
    "reason": "SLOT_OVERLAPPED_DURING_LATE_SETTLEMENT"
  },
  "meta": {
    "timestamp": "2026-10-10T08:35:00Z",
    "request_id": "req-09"
  }
}
```

---

## 2. GET /api/v1/payments
Mengambil daftar pembayaran lintas layanan (`BOOKING`, `CONSULTATION`, `AMBULANCE`). Akun pasien hanya menerima tagihan miliknya sedangkan administrator dapat memantau seluruh transaksi.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Query Parameters:
- `status`: Filter status gateway (`PENDING`, `SETTLEMENT`, `EXPIRE`, `CANCEL`, `REFUND`).
- `service_type`: Filter jenis layanan (`BOOKING`, `CONSULTATION`, `AMBULANCE`).
- `page`: Nomor halaman.
- `limit`: Jumlah data per halaman.

Response (200 OK):
```json
{
  "success": true,
  "message": "Payments retrieved successfully",
  "data": [
    {
      "id": "a1eebc99-9c0b-4ef8-bb6d-6bb9bd380a99",
      "order_id": "ORDER-HC-20261011-0001",
      "booking_id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
      "gross_amount": 450000,
      "currency": "IDR",
      "payment_type": "bank_transfer",
      "transaction_status": "SETTLEMENT",
      "expiry_time": "2026-10-10T08:34:55Z",
      "patient_id": "60000000-0000-0000-0000-000000000006",
      "service_type": "BOOKING",
      "target_status": "CONFIRMED",
      "created_at": "2026-10-10T08:19:55Z"
    }
  ],
  "meta": {
    "page": 1,
    "limit": 20,
    "total_records": 1,
    "total_pages": 1,
    "timestamp": "2026-10-10T08:40:00Z",
    "request_id": "req-pay-list-01"
  }
}
```

---

## 3. GET /api/v1/payments/{order_id}
Mengambil detail transaksi pembayaran berdasarkan `order_id` dengan otorisasi kepemilikan pasien pemilik atau administrator (`HTTP 403` bagi pihak ketiga).

Request Headers:
```text
Authorization: Bearer <access_token>
```

Penerbitan token Snap pembayaran dilakukan secara internal oleh layanan domain (`POST /api/v1/bookings`, `POST /api/v1/consultations`, serta transisi `ARRIVED_HOSPITAL` ambulans). Rute publik `POST /api/v1/payments/snap-token` telah dihapus.
