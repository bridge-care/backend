# Kontrak API: Auditor & Manajemen Finansial

## 1. GET /api/v1/admin/ledger-entries
Auditor finansial mengambil daftar riwayat mutasi ledger kompensasi (append-only ledger).

Request Headers:
```text
Authorization: Bearer <access_token>
```

Query Parameters:
- `order_id`: Filter kode pesanan tertentu.
- `entry_type`: Filter tipe mutasi (`DEBIT` atau `CREDIT`).
- `page`: Nomor halaman.
- `limit`: Jumlah per halaman.

Response (200 OK):
```json
{
  "success": true,
  "data": [
    {
      "id": "e7eebc99-9c0b-4ef8-bb6d-6bb9bd380a88",
      "order_id": "ORDER-HC-20261011-0001",
      "payment_id": "a1eebc99-9c0b-4ef8-bb6d-6bb9bd380a99",
      "entry_type": "CREDIT",
      "amount": 450000.00,
      "balance_after": 450000.00,
      "reason_code": "LATE_SETTLEMENT_OVERLAP_REFUND",
      "description": "Pengembalian dana akibat slot terisi transaksi lain.",
      "created_at": "2026-10-10T08:35:00Z"
    }
  ],
  "meta": {
    "page": 1,
    "limit": 20,
    "total_records": 1,
    "total_pages": 1,
    "timestamp": "2026-10-10T08:35:05Z",
    "request_id": "req-adm-ledg-01"
  }
}
```

---

## 2. POST /api/v1/admin/refunds
Auditor memicu eksekusi pengembalian dana manual untuk transaksi berstatus `REQUIRES_REFUND`.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "order_id": "ORDER-HC-20261011-0001",
  "reason": "Konfirmasi transfer manual pengembalian dana."
}
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "order_id": "ORDER-HC-20261011-0001",
    "refund_status": "REFUNDED",
    "refunded_amount": 450000.00,
    "processed_at": "2026-10-10T08:40:00Z"
  },
  "meta": {
    "timestamp": "2026-10-10T08:40:01Z",
    "request_id": "req-adm-ref-01"
  }
}
```
