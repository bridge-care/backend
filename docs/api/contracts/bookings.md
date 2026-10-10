# Kontrak API: Reservasi Home Care

## 1. GET /api/v1/providers
Mengambil daftar mitra perawat dan fisioterapis terverifikasi beserta tarif per jam.

Query Parameters:
- `specialization`: Filter spesialisasi medis (contoh: `Perawat Medis`, `Fisioterapis Stroke`).
- `page`: Nomor halaman.
- `limit`: Jumlah per halaman.

Response (200 OK):
```json
{
  "success": true,
  "data": [
    {
      "provider_id": "b1eebc99-9c0b-4ef8-bb6d-6bb9bd380a22",
      "full_name": "Ns. Ratna Sari, S.Kep",
      "specialization": "Perawat Luka & Medis",
      "str_number": "STR-NURSE-998877",
      "hourly_rate": 225000.00,
      "is_verified": true
    }
  ],
  "meta": {
    "page": 1,
    "limit": 20,
    "total_records": 1,
    "total_pages": 1,
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-prov-01"
  }
}
```

---

## 2. GET /api/v1/providers/{id}/slots
Mengambil status ketersediaan slot waktu untuk provider tertentu pada tanggal yang ditentukan.

Query Parameters:
- `date`: Format `YYYY-MM-DD` (contoh: `2026-10-11`).

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "provider_id": "b1eebc99-9c0b-4ef8-bb6d-6bb9bd380a22",
    "date": "2026-10-11",
    "slots": [
      {
        "start_time": "2026-10-11T08:00:00Z",
        "end_time": "2026-10-11T10:00:00Z",
        "is_available": true
      },
      {
        "start_time": "2026-10-11T10:00:00Z",
        "end_time": "2026-10-11T12:00:00Z",
        "is_available": false
      }
    ]
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-slot-01"
  }
}
```

---

## 3. POST /api/v1/bookings
Menginisiasi pemesanan home care, mengamankan Redis soft lock selama 15 menit, dan menerbitkan entri pesanan awal.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "healthcare_provider_id": "b1eebc99-9c0b-4ef8-bb6d-6bb9bd380a22",
  "start_time": "2026-10-11T09:00:00Z",
  "end_time": "2026-10-11T11:00:00Z",
  "service_address": "Jl. MH Thamrin No. 1, Jakarta Pusat",
  "service_latitude": -6.193125,
  "service_longitude": 106.823456
}
```

Response (201 Created):
```json
{
  "success": true,
  "data": {
    "booking_id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
    "booking_code": "HC-20261011-0001",
    "status": "PENDING_PAYMENT",
    "total_price": 450000.00,
    "lock_expires_at": "2026-10-10T08:34:55Z",
    "payment_details": {
      "order_id": "ORDER-HC-20261011-0001",
      "snap_token": "midtrans-token-7a8b9c0d",
      "redirect_url": "https://app.midtrans.com/snap/v2/vtweb/7a8b9c0d"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-02"
  }
}
```

Response (409 Conflict):
```json
{
  "success": false,
  "error": {
    "code": "SLOT_ALREADY_LOCKED",
    "message": "The selected provider time slot is currently being held or has been booked.",
    "details": []
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-03"
  }
}
```

---

## 4. GET /api/v1/bookings/{id}
Mengambil detail lengkap informasi pemesanan layanan home care.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
    "booking_code": "HC-20261011-0001",
    "status": "CONFIRMED",
    "provider": {
      "id": "b1eebc99-9c0b-4ef8-bb6d-6bb9bd380a22",
      "name": "Ns. Ratna Sari, S.Kep",
      "phone": "+6281234567890"
    },
    "booking_period": {
      "start": "2026-10-11T09:00:00Z",
      "end": "2026-10-11T11:00:00Z"
    },
    "service_address": "Jl. MH Thamrin No. 1, Jakarta Pusat",
    "total_price": 450000.00,
    "created_at": "2026-10-10T08:19:55Z"
  },
  "meta": {
    "timestamp": "2026-10-10T08:25:00Z",
    "request_id": "req-bkg-get-01"
  }
}
```

---

## 5. PATCH /api/v1/bookings/{id}/status
Memutasi status pelaksanaan home care oleh mitra paramedis.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "status": "IN_TRANSIT"
}
```

Nilai `status` yang diizinkan untuk transisi:
- `IN_TRANSIT`: Paramedis bergerak ke lokasi pasien.
- `IN_SERVICE`: Paramedis tiba dan memulai tindakan medis.
- `COMPLETED`: Tindakan medis selesai dilaksanakan.
- `CANCELLED`: Pembatalan sebelum tindakan dimulai.

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "booking_id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
    "previous_status": "CONFIRMED",
    "current_status": "IN_TRANSIT"
  },
  "meta": {
    "timestamp": "2026-10-11T08:30:00Z",
    "request_id": "req-bkg-patch-01"
  }
}
```
