# Kontrak API: Webhook Pembayaran Midtrans

## Endpoint: POST /api/v1/payments/midtrans-webhook

Menerima callback asinkron notifikasi transaksi pembayaran dari Midtrans.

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
  "status_code": "200",
  "signature_key": "d718a38a7c2b0c15f9b4c09d57a2c07ef024a1b8c3924e39132541c6d7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2"
}
```

Response (200 OK - Mutasi Berhasil):
```json
{
  "success": true,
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
  "data": {
    "order_id": "ORDER-HC-20261011-0001",
    "action": "NOOP_DUPLICATE_EVENT_IGNORED",
    "status": "CONFIRMED"
  },
  "meta": {
    "timestamp": "2026-10-10T08:20:05Z",
    "request_id": "req-08"
  }
}
```

Response (200 OK - Rekonsiliasi Pengembalian Dana / Late Webhook):
```json
{
  "success": true,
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
