# Kontrak API: Reservasi Home Care

## 1. GET /api/v1/providers
Mengambil daftar mitra tenaga kesehatan terverifikasi beserta tarif per jam dan ulasan.

Query Parameters:
- `role`: Filter peran mitra (`DOCTOR`, `NURSE`, `PHYSIOTHERAPIST`).
- `specialization`: Filter spesialisasi medis (contoh: `Perawat Medis`, `Fisioterapis`).
- `page`: Nomor halaman (bawaan `1`).
- `limit`: Jumlah item per halaman (bawaan `20`, maksimal `100`).

Response (200 OK):
```json
{
  "success": true,
  "message": "Healthcare providers retrieved successfully",
  "data": [
    {
      "provider_id": "31000000-0000-0000-0000-000000000003",
      "role": "NURSE",
      "full_name": "Ns. Ratna Sari, S.Kep",
      "specialization": "Perawat Medis & Luka",
      "str_number": "STR-NURSE-998877",
      "hourly_rate": 200000,
      "bio": "Perawat home care berpengalaman pada perawatan luka pasca operasi.",
      "rating": 4.85,
      "total_reviews": 28,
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
Mengambil status ketersediaan slot per jam (jendela `08:00` sampai `18:00` `Asia/Jakarta`) untuk mitra terverifikasi pada tanggal yang ditentukan berdasarkan data pesanan dan kunci sementara Redis.

Query Parameters:
- `date`: Format `YYYY-MM-DD` (contoh: `2026-10-11`; bila kosong memakai tanggal hari ini di zona `Asia/Jakarta`).

Response (200 OK):
```json
{
  "success": true,
  "message": "Provider slots retrieved successfully",
  "data": {
    "provider_id": "31000000-0000-0000-0000-000000000003",
    "date": "2026-10-11",
    "slots": [
      {
        "start_time": "2026-10-11T01:00:00Z",
        "end_time": "2026-10-11T02:00:00Z",
        "is_available": true
      },
      {
        "start_time": "2026-10-11T02:00:00Z",
        "end_time": "2026-10-11T03:00:00Z",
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
Menginisiasi pemesanan home care khusus peran `PATIENT` atau `ADMIN` untuk slot 1 atau 2 jam di masa mendatang tepat pada pergantian jam dalam rentang operasional `08:00` hingga `18:00` `Asia/Jakarta` (maksimal 3 pesanan `PENDING_PAYMENT` aktif per pasien). Apabila `service_id` diisi, layanan wajib aktif dan terhubung dengan penyedia pada `provider_services` (`HTTP 422` bila tidak terhubung, `HTTP 404` bila tidak ada). Apabila `service_id` bernilai `null`, tarif dihitung memakai `hourly_rate` penyedia. Untuk tarif lama yang pecahan, total setelah dikalikan durasi dibulatkan ke rupiah terdekat sebelum disimpan atau ditagih.

Jika kontak pasien belum tersalin setelah menunggu paling lama 2 detik, API mengembalikan `503 SERVICE_UNAVAILABLE`. Pesanan tidak dibuat dan slot tidak dikunci. Klien dapat mencoba lagi.

Jika gateway gagal setelah pesanan dibuat, API juga mengembalikan `503`, membatalkan pesanan, dan melepas kunci slot milik pesanan itu. Konfirmasi pembayaran terjadi setelah event `payment.settled` diproses. Benturan slot atau pembayaran setelah kedaluwarsa menandai pesanan `REQUIRES_REFUND`.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "healthcare_provider_id": "31000000-0000-0000-0000-000000000003",
  "service_id": "70000000-0000-0000-0000-000000000001",
  "start_time": "2026-10-11T02:00:00Z",
  "end_time": "2026-10-11T04:00:00Z",
  "service_address": "Jl. MH Thamrin No. 1, Jakarta Pusat",
  "service_latitude": -6.193125,
  "service_longitude": 106.823456
}
```

Response (201 Created):
```json
{
  "success": true,
  "message": "Booking initiated successfully",
  "data": {
    "booking_id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
    "booking_code": "HC-20261011-0001",
    "status": "PENDING_PAYMENT",
    "total_price": 360000,
    "lock_expires_at": "2026-10-10T08:34:55Z",
    "payment_details": {
      "order_id": "ORDER-HC-20261011-0001",
      "snap_token": "midtrans-token-7a8b9c0d",
      "redirect_url": "https://app.sandbox.midtrans.com/snap/v2/vtweb/7a8b9c0d"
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
    "message": "the selected provider time slot is currently being held or has been booked",
    "details": null
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-03"
  }
}
```

---

## 4. GET /api/v1/bookings
Mengambil daftar pesanan sesuai peran akun terotentikasi: pasien menerima pesanan miliknya, mitra medis menerima daftar penugasan dirinya berdasarkan `provider_id`, dan administrator menerima seluruh daftar pesanan.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Query Parameters:
- `status`: Filter status pesanan opsional (contoh: `CONFIRMED`, `IN_SERVICE`).
- `page`: Nomor halaman.
- `limit`: Jumlah item per halaman.

---

## 5. GET /api/v1/bookings/{id}
Mengambil detail lengkap pesanan beserta informasi mitra dan resume tindakan kunjungan apabila telah dicatat. Dilindungi aturan kepemilikan pasien pemilik atau mitra tenaga medis tertugas (menolak HTTP `403` untuk akses pihak ketiga).

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response (200 OK):
```json
{
  "success": true,
  "message": "Booking details retrieved successfully",
  "data": {
    "id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
    "booking_code": "HC-20261011-0001",
    "patient_id": "60000000-0000-0000-0000-000000000006",
    "healthcare_provider_id": "31000000-0000-0000-0000-000000000003",
    "start_time": "2026-10-11T02:00:00Z",
    "end_time": "2026-10-11T04:00:00Z",
    "service_address": "Jl. MH Thamrin No. 1, Jakarta Pusat",
    "base_price": 180000,
    "total_price": 360000,
    "status": "COMPLETED",
    "provider": {
      "id": "31000000-0000-0000-0000-000000000003",
      "name": "Ns. Ratna Sari, S.Kep",
      "phone": "+6281100000003"
    },
    "action_summary": {
      "id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
      "booking_id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
      "healthcare_provider_id": "31000000-0000-0000-0000-000000000003",
      "blood_pressure": "120/80 mmHg",
      "heart_rate_bpm": 76,
      "temperature_celsius": 36.7,
      "oxygen_saturation": 98,
      "clinical_notes": "Perawatan luka steril selesai.",
      "recommendations": "Jaga kebersihan perban 24 jam."
    },
    "created_at": "2026-10-10T08:19:55Z"
  },
  "meta": {
    "timestamp": "2026-10-10T08:25:00Z",
    "request_id": "req-bkg-get-01"
  }
}
```

---

## 6. PATCH /api/v1/bookings/{id}/status
Memutasi status pelaksanaan kunjungan rumah sesuai transisi yang sah (`PENDING_PAYMENT` -> `CANCELLED`, `CONFIRMED` -> `IN_TRANSIT` / `REQUIRES_REFUND`, `IN_TRANSIT` -> `IN_SERVICE`, `IN_SERVICE` -> `COMPLETED`). Permintaan `CANCELLED` pada pesanan berstatus `CONFIRMED` otomatis dipetakan ke `REQUIRES_REFUND` agar masuk antrean refund manual administrator. Pembatalan melepaskan seluruh ember kunci Redis milik pesanan tersebut secara bersyarat.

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

Response (200 OK):
```json
{
  "success": true,
  "message": "Booking status updated successfully",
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

---

## 7. POST /api/v1/bookings/{id}/summary
Tenaga kesehatan terverifikasi yang bertugas mencatat tanda vital dan resume tindakan kunjungan untuk pesanan berstatus `IN_SERVICE` atau `COMPLETED`. Pencatatan ulang pada pesanan yang sama ditolak dengan HTTP `409`.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "blood_pressure": "120/80 mmHg",
  "heart_rate_bpm": 76,
  "temperature_celsius": 36.7,
  "oxygen_saturation": 98,
  "clinical_notes": "Pembersihan luka dan penggantian balutan steril.",
  "recommendations": "Kontrol ulang tiga hari lagi."
}
```

Response (201 Created):
```json
{
  "success": true,
  "message": "Action summary recorded successfully",
  "data": {
    "id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "booking_id": "c2eebc99-9c0b-4ef8-bb6d-6bb9bd380a33",
    "healthcare_provider_id": "31000000-0000-0000-0000-000000000003",
    "blood_pressure": "120/80 mmHg",
    "heart_rate_bpm": 76,
    "temperature_celsius": 36.7,
    "oxygen_saturation": 98,
    "clinical_notes": "Pembersihan luka dan penggantian balutan steril.",
    "recommendations": "Kontrol ulang tiga hari lagi.",
    "recorded_at": "2026-10-11T10:05:00Z"
  },
  "meta": {
    "timestamp": "2026-10-11T10:05:00Z",
    "request_id": "req-bkg-sum-01"
  }
}
```
