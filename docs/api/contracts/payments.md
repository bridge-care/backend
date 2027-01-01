# Kontrak API: Pembayaran & Webhook Midtrans

Tagihan booking dan konsultasi berlaku 15 menit sejak penerbitan Snap; tagihan ambulans berlaku 24 jam. Tagihan ambulans yang sudah terbit tidak diterbitkan ulang setelah kedaluwarsa.

## 1. POST /api/v1/payments/midtrans-webhook
Menerima notifikasi Midtrans. Rute alias `/api/v1/payments/webhooks/midtrans` memakai handler yang sama. Tanda tangan SHA-512 wajib (`401` bila tidak cocok atau kunci server kosong). `404` berarti `order_id` tidak terdaftar. `422` berarti nominal berbeda dari `payments.gross_amount` atau mata uang tidak cocok. `capture` dianggap lunas hanya bila `status_code` adalah `200` dan `fraud_status` adalah `accept`.

Webhook settlement mencatat status `SETTLEMENT`, satu `CREDIT PAYMENT_SETTLEMENT`, dan event dalam satu transaksi. Respons tidak menyatakan pesanan sudah dikonfirmasi. Konsumen pesanan membandingkan nominal dan menentukan konfirmasi atau `REQUIRES_REFUND`. Pembayaran untuk pesanan kedaluwarsa atau yang slotnya bentrok tetap dicatat sebagai uang masuk. Alasan refund ada pada pesanan, bukan pada baris kredit baru.

Webhook `refund` dan `chargeback` hanya mengubah status pembayaran seperti sebelumnya. Keduanya tidak membuat entri DEBIT, mengubah status pesanan, atau menerbitkan event refund. Refund manual melalui admin mencatat DEBIT dan menerbitkan event terpisah.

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
    "action": "SETTLEMENT_RECORDED",
    "status": "SETTLEMENT"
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


---

## 2. GET /api/v1/payments
Mengambil daftar pembayaran lintas layanan (`BOOKING`, `CONSULTATION`, `AMBULANCE`). Pasien hanya melihat tagihan miliknya. `target_status` berasal dari salinan `payment_orders` dan dapat tertinggal dari status pesanan.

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
