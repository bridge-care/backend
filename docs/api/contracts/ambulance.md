# Kontrak API: Logistik & Dispatch Ambulans

## 1. POST /api/v1/ambulance/requests
Memvalidasi hak akses peran (`PATIENT` atau `ADMIN`), rentang koordinat WGS84, serta titik jemput terhadap poligon PostGIS aktif. Setiap pasien dibatasi maksimal satu panggilan aktif (`HTTP 409 ACTIVE_REQUEST_EXISTS` bila sudah ada permintaan aktif). Armada terdekat dikunci secara atomik via `FOR UPDATE SKIP LOCKED` beserta estimasi jarak kilometer dan ETA menit tanpa blokir pembayaran di muka.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "pickup_address": "Apartemen Menteng Park Tower Emerald, Jakarta Pusat",
  "pickup_latitude": -6.191200,
  "pickup_longitude": 106.841500,
  "destination_hospital_name": "RSUP Cipto Mangunkusumo"
}
```

Response (201 Created):
```json
{
  "success": true,
  "data": {
    "request_id": "e4eebc99-9c0b-4ef8-bb6d-6bb9bd380a55",
    "request_code": "AMB-20261010-0089",
    "status": "FLEET_ASSIGNED",
    "assigned_fleet": {
      "fleet_id": "f5eebc99-9c0b-4ef8-bb6d-6bb9bd380a66",
      "vehicle_plate_number": "B 1122 EM",
      "driver_name": "Agus Santoso",
      "driver_phone": "+6281234567890",
      "current_latitude": -6.195000,
      "current_longitude": 106.839000,
      "estimated_arrival_minutes": 8
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-05"
  }
}
```

Response (422 Unprocessable Entity - Di Luar Batas Operasional):
```json
{
  "success": false,
  "error": {
    "code": "OUT_OF_SERVICE_AREA",
    "message": "Coordinates provided are outside the operational bounding box.",
    "details": [
      {
        "field": "pickup_latitude",
        "issue": "Exceeds operational boundary coordinates"
      }
    ]
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-06"
  }
}
```

---

## 2. GET /api/v1/ambulance/requests/{id}
Mengambil status pelacakan armada ambulans aktif oleh pemanggil.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "request_id": "e4eebc99-9c0b-4ef8-bb6d-6bb9bd380a55",
    "request_code": "AMB-20261010-0089",
    "status": "EN_ROUTE_PICKUP",
    "pickup_address": "Apartemen Menteng Park Tower Emerald, Jakarta Pusat",
    "destination_hospital": "RSUP Cipto Mangunkusumo",
    "fleet": {
      "id": "f5eebc99-9c0b-4ef8-bb6d-6bb9bd380a66",
      "plate_number": "B 1122 EM",
      "latest_latitude": -6.193400,
      "latest_longitude": 106.840100,
      "last_updated_at": "2026-10-10T08:21:00Z"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:21:02Z",
    "request_id": "req-amb-track-01"
  }
}
```

---

## 3. POST /api/v1/ambulance/driver/location
Pengemudi mengirimkan telemetri koordinat GPS berkala untuk pencatatan posisi armada (disimpan di tabel terisolasi `ambulance_telemetry_locations`). Server menolak nilai `NaN`/`Inf`, koordinat di luar batas WGS84, serta lonjakan kecepatan di atas 180 km/jam dibanding titik sebelumnya (`HTTP 422`).

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "latitude": -6.193400,
  "longitude": 106.840100
}
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "recorded": true,
    "recorded_at": "2026-10-10T08:21:00Z"
  },
  "meta": {
    "timestamp": "2026-10-10T08:21:01Z",
    "request_id": "req-amb-loc-01"
  }
}
```

---

## 4. PATCH /api/v1/ambulance/requests/{id}/status
Pengemudi memutasi status tahapan penjemputan darurat.

Ketika tarif lebih dari nol, transisi ke `ARRIVED_HOSPITAL` menyimpan penanda tagihan sebelum mencoba menerbitkannya. Jika kontak belum tersedia atau gateway gagal, respons tetap `200` dengan `payment_details: null`. API mencoba kembali dan mengirim pesan WebSocket `STATUS_UPDATED` ketika tagihan terbit. Pasien juga dapat meminta `GET /api/v1/payments/ORDER-<request_code>` untuk mengambil `payment_token` dan `redirect_url`.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "status": "ON_SCENE"
}
```

Nilai `status` yang diizinkan untuk transisi:
- `EN_ROUTE_PICKUP`: Armada meluncur menuju titik penjemputan.
- `ON_SCENE`: Armada tiba di lokasi penjemputan pasien.
- `EN_ROUTE_HOSPITAL`: Pasien berada di dalam ambulans menuju rumah sakit.
- `ARRIVED_HOSPITAL`: Tiba di instalasi gawat darurat; armada beralih kembali ke `AVAILABLE`, jarak aktual dari telemetri dihitung ke `total_fare`, dan tagihan Midtrans pasca-layanan diberikan di `payment_details` jika sudah terbit.
- `COMPLETED`: Konsumen settlement menyelesaikan perjalanan yang tagihannya lunas. Jika status masih `ARRIVED_HOSPITAL`, `ADMIN` dan driver armada terkait hanya dapat menyelesaikannya setelah `paid_at` tercatat. Dispatcher tidak dapat menyelesaikan transisi ini.
- `CANCELLED`: Pembatalan tugas darurat (melepaskan armada kembali ke `AVAILABLE`).

`REQUIRES_REFUND` dan `REFUNDED` dihasilkan oleh saga, bukan dikirim sebagai permintaan transisi driver. Tagihan yang kedaluwarsa setelah pasien tiba tidak membatalkan perjalanan.

Response (200 OK - Transisi ARRIVED_HOSPITAL):
```json
{
  "success": true,
  "data": {
    "request_id": "e4eebc99-9c0b-4ef8-bb6d-6bb9bd380a55",
    "previous_status": "EN_ROUTE_HOSPITAL",
    "current_status": "ARRIVED_HOSPITAL",
    "total_fare": 217500,
    "payment_details": {
      "order_id": "ORDER-AMB-20261010-0089",
      "gross_amount": 217500,
      "snap_token": "snap-token-e4eebc99",
      "redirect_url": "https://app.sandbox.midtrans.com/snap/v2/vtweb/e4eebc99"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:45:00Z",
    "request_id": "req-amb-status-02"
  }
}
```

---

## 5. GET /api/v1/ambulance/fleets
Dispatcher dan admin mengambil daftar armada aktif beserta status operasional dan titik koordinat telemetri terakhir.

Response (200 OK):
```json
{
  "success": true,
  "data": [
    {
      "id": "41000000-0000-0000-0000-000000000004",
      "vehicle_plate_number": "B 1122 EM",
      "model_name": "Toyota HiAce Ambulans ICU",
      "driver_id": "40000000-0000-0000-0000-000000000004",
      "driver_name": "Agus Santoso",
      "operational_status": "AVAILABLE",
      "is_active": true,
      "latitude": -6.195,
      "longitude": 106.839
    }
  ]
}
```

---

## 6. GET /api/v1/ambulance/requests
Mengambil riwayat dan status permintaan ambulans sesuai hak akses peran (`PATIENT` hanya miliknya, `AMBULANCE_DRIVER` tugas pada armadanya, `DISPATCHER` dan `ADMIN` seluruh permintaan).

Query Parameters:
- `status`: Filter status permintaan.
- `page`: Nomor halaman.
- `limit`: Jumlah baris per halaman.

---

## 7. POST /api/v1/ambulance/ws-ticket
Menerbitkan tiket WebSocket sekali pakai yang berlaku selama 30 detik. `PATIENT` dan `AMBULANCE_DRIVER` wajib menyertakan `request_id` terotorisasi, sedangkan `DISPATCHER` atau `ADMIN` dapat mengosongkannya untuk berlangganan saluran `radar`.

Request Payload:
```json
{
  "request_id": "e4eebc99-9c0b-4ef8-bb6d-6bb9bd380a55"
}
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "ticket": "3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f",
    "ws_endpoint": "/ws/ambulance",
    "scope": "request:e4eebc99-9c0b-4ef8-bb6d-6bb9bd380a55",
    "expires_in_seconds": 30
  }
}
```

---

## 8. Protokol WebSocket: GET /ws/ambulance?ticket={ticket}
Server memvalidasi header `Origin`. Query string membawa tiket, tanpa token akses. Server menukar tiket sekali pakai dengan `GETDEL` di Redis dan mengembalikan `HTTP 401 Unauthorized` jika sesi login telah dicabut.

Jika pengguna logout, server menutup koneksi aktif dengan kode `1008 Policy Violation` dalam sekitar 10 detik. Selama terhubung, server menyiarkan frame JSON untuk `LOCATION_UPDATED`, `DISPATCH_CREATED`, dan `STATUS_UPDATED`.

