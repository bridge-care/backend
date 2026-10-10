# Kontrak API: Logistik & Dispatch Ambulans

## 1. POST /api/v1/ambulance/requests
Membuat permintaan penjemputan darurat dan mengunci armada ambulans terdekat secara atomik via `FOR UPDATE SKIP LOCKED`.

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
Pengemudi mengirimkan telemetri koordinat GPS berkala untuk pencatatan posisi armada (disimpan di tabel terisolasi `ambulance_telemetry_locations`).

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
- `ARRIVED_HOSPITAL`: Tiba di instalasi gawat darurat (armada beralih kembali ke status `AVAILABLE`).
- `COMPLETED`: Tugas selesai penuh.
- `CANCELLED`: Pembatalan tugas darurat.

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "request_id": "e4eebc99-9c0b-4ef8-bb6d-6bb9bd380a55",
    "previous_status": "EN_ROUTE_PICKUP",
    "current_status": "ON_SCENE"
  },
  "meta": {
    "timestamp": "2026-10-10T08:25:00Z",
    "request_id": "req-amb-status-01"
  }
}
```
