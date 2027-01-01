# Kontrak API: Konsol Administrator & Audit Finansial

Seluruh titik akhir pada dokumen ini mensyaratkan token JWT dengan peran `ADMIN`.

## 1. GET /api/v1/admin/ledger-entries
Mengambil daftar riwayat mutasi ledger kompensasi (append-only ledger) memakai paginasi kursor deterministik berbasis `(created_at, id)`.

Query Parameters:
- `order_id`: Filter kode pesanan tertentu.
- `entry_type`: Filter tipe mutasi (`DEBIT` atau `CREDIT`).
- `cursor`: Kursor opaque base64 dari `meta.next_cursor`.
- `limit`: Jumlah baris per halaman (maksimal 100).

Response (200 OK):
```json
{
  "success": true,
  "message": "Financial ledger entries retrieved",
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
    "limit": 20,
    "next_cursor": "MjAyNi0xMC0xMFQwODozNTowMFp8ZTdlZWJjOTktOWMwYi00ZWY4LWJiNmQtNmJiOWJkMzgwYTg4",
    "has_more": false,
    "timestamp": "2026-10-10T08:35:05Z",
    "request_id": "req-adm-ledg-01"
  }
}
```

## 2. POST /api/v1/admin/refunds
Refund manual berlaku untuk booking, konsultasi, dan ambulans. Payment hanya menerima refund setelah salinan pesanan menunjukkan `REQUIRES_REFUND`. Sebelum event tersebut diterima, API mengembalikan `409`. Satu transaksi mencatat pembayaran `REFUND`, satu entri `DEBIT MANUAL_ADMIN_REFUND`, dan event `payment.refunded`. Status sumber pesanan menjadi `REFUNDED` setelah event diproses.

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
  "message": "Manual refund completed",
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

## 3. GET /api/v1/admin/providers & PATCH /api/v1/admin/providers/{id}/verify
Mengambil daftar tenaga kesehatan beserta status dokumen STR/SIP (`?verification_status=PENDING|VERIFIED|REJECTED&role=...&page=1&limit=20`) serta memverifikasi atau menolak izin praktik.

Request Payload (`PATCH /providers/{id}/verify`):
```json
{
  "status": "REJECTED",
  "rejection_reason": "Dokumen STR tidak terbaca jelas."
}
```

## 4. CRUD Katalog Layanan: /api/v1/admin/services

`base_rate` pada POST dan PUT wajib berupa rupiah bulat positif. Tarif pecahan ditolak dengan `422`.
- `GET /api/v1/admin/services`: Daftar penuh layanan termasuk yang dinonaktifkan.
- `POST /api/v1/admin/services`: Tambah layanan baru (`service_name`, `category`, `description`, `base_rate`, `is_active`).
- `PUT /api/v1/admin/services/{id}`: Ubah entri layanan katalog.
- `DELETE /api/v1/admin/services/{id}`: Penonaktifan lunak (`is_active = false`).

## 5. CRUD Armada Ambulans: /api/v1/admin/fleets
- `GET /api/v1/admin/fleets`: Daftar penuh armada disertai posisi telemetri terbaru.
- `POST /api/v1/admin/fleets`: Daftarkan armada baru untuk pengguna aktif berperan `AMBULANCE_DRIVER`.
- `PUT /api/v1/admin/fleets/{id}`: Ubah data unit armada (`409 Conflict` bila mencoba mengubah status saat `ASSIGNED` atau `DISPATCHED`).
- `DELETE /api/v1/admin/fleets/{id}`: Penonaktifan lunak (`409 Conflict` bila armada sedang bertugas).

## 6. GET /api/v1/admin/metrics
Mengembalikan ringkasan yang dihitung dari proyeksi reporting. Perubahan terbaru dapat belum terlihat sampai relay memproses event. Field respons tetap: `active_bookings`, `active_consultations`, `active_ambulance_requests`, `pending_provider_verifications`, `requires_refund_count`, `available_fleets`, `dispatched_fleets`, dan `ledger_balance`.

## 7. GET /api/v1/admin/audit-logs
Mengambil jejak audit naratif memakai paginasi kursor (`?action=...&entity_type=...&cursor=...&limit=20`) dengan struktur respons `CursorMeta` (`limit`, `next_cursor`, `has_more`, `timestamp`, `request_id`).
