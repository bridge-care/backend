# Kontrak API & Protokol WebSocket: Telekonsultasi

## 1. POST /api/v1/consultations
Menginisiasi pesanan sesi telekonsultasi dokter berbayar dan menerbitkan token Snap pembayaran.

Tarif dokter lama yang pecahan dibulatkan ke rupiah terdekat saat pesanan dibuat. Nominal pesanan dan tagihan sama.

Jika kontak pasien belum tersalin setelah menunggu paling lama 2 detik, API mengembalikan `503 SERVICE_UNAVAILABLE`. Pesanan tidak dibuat dan kuota tidak dikunci. Klien dapat mencoba lagi.

Jika gateway gagal setelah pesanan dibuat, API juga mengembalikan `503` dan membatalkan pesanan. Pesanan menjadi `PAID_WAITING_DOCTOR` setelah event settlement diproses. Batas waktu tunggu dihitung dari waktu pembayaran atau jadwal, mana yang lebih akhir.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "doctor_id": "b1eebc99-9c0b-4ef8-bb6d-6bb9bd380a22",
  "scheduled_start": "2026-10-10T10:00:00Z"
}
```

Response (201 Created):
```json
{
  "success": true,
  "data": {
    "consultation_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "consultation_code": "TC-20261010-0012",
    "status": "PENDING_PAYMENT",
    "price": 150000.00,
    "payment_details": {
      "order_id": "ORDER-TC-20261010-0012",
      "snap_token": "midtrans-token-consult-1122",
      "redirect_url": "https://app.midtrans.com/snap/v2/vtweb/consult-1122"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-tc-create-01"
  }
}
```

---

## 2. GET /api/v1/consultations/{id}
Mengambil status detail dan metadata sesi telekonsultasi.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "consultation_code": "TC-20261010-0012",
    "status": "PAID_WAITING_DOCTOR",
    "max_duration_seconds": 1800,
    "doctor": {
      "id": "b1eebc99-9c0b-4ef8-bb6d-6bb9bd380a22",
      "name": "Dr. Handoko, Sp.PD"
    },
    "patient": {
      "id": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11",
      "name": "Sarah Santoso"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:25:00Z",
    "request_id": "req-tc-get-01"
  }
}
```

---

## 3. GET /api/v1/consultations/{id}/messages
Mengambil riwayat percakapan teks sesi telekonsultasi.

Query Parameters:
- `page`: Nomor halaman.
- `limit`: Jumlah pesan (maksimal 50).

Response (200 OK):
```json
{
  "success": true,
  "data": [
    {
      "id": "f1eebc99-9c0b-4ef8-bb6d-6bb9bd380a77",
      "sender_id": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11",
      "message_type": "TEXT",
      "content": "Selamat pagi dokter, tensi saya 140/90.",
      "sent_at": "2026-10-10T08:26:00Z"
    }
  ],
  "meta": {
    "page": 1,
    "limit": 50,
    "total_records": 1,
    "total_pages": 1,
    "timestamp": "2026-10-10T08:26:05Z",
    "request_id": "req-tc-msg-01"
  }
}
```

---

## 4. POST /api/v1/consultations/{id}/summary
Dokter penanggung jawab mengisi resume medis dan e-preskripsi ketika sesi berada pada status `CONSULTATION_ENDED` atau memasuki jendela toleransi 15 detik terakhir masa aktif (kecocokan kepemilikan melalui `claims.ProviderID`).

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "medical_summary": "Hipertensi derajat 1. Pasien disarankan istirahat dan diet rendah garam.",
  "prescription_data": {
    "medicines": [
      {
        "name": "Amlodipine 5mg",
        "dosage": "1x1 tablet pagi",
        "quantity": 10
      }
    ]
  }
}
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "consultation_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "status": "SUMMARY_FILED",
    "filed_at": "2026-10-10T08:55:00Z"
  },
  "meta": {
    "timestamp": "2026-10-10T08:55:01Z",
    "request_id": "req-tc-sum-01"
  }
}
```

---

## 5. POST /api/v1/consultations/{id}/ws-ticket
Menerbitkan tiket WebSocket sekali pakai yang berlaku selama 30 detik. Mengembalikan `HTTP 409 Conflict` bila konsultasi masih berstatus `PENDING_PAYMENT`. Saat tiket ditukar, server mengembalikan `HTTP 401 Unauthorized` jika sesi login telah dicabut atau status konsultasi bukan `PAID_WAITING_DOCTOR` maupun `ACTIVE`.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "ticket": "9f8e7d6c5b4a3a2b1c0d9e8f7a6b5c4d3e2f1a0b",
    "ws_endpoint": "wss://api.bridgecare.id/ws/consultations",
    "expires_in_seconds": 30
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-04"
  }
}
```

---

## 6. Protokol WebSocket: /ws/consultations?ticket={ticket_token}

Handshake menukar tiket sesuai ketentuan pada bagian 5. Setelah terhubung, server memeriksa sesi login dan status konsultasi setiap 10 detik.

Handshake:
```text
GET /ws/consultations?ticket=9f8e7d6c5b4a3a2b1c0d9e8f7a6b5c4d3e2f1a0b HTTP/1.1
Host: api.bridgecare.id
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==
Sec-WebSocket-Version: 13
```

Event: SEND_MESSAGE (klien ke server, lalu server ke seluruh koneksi ruang):

- `message_id` opsional. Jika kosong atau tidak dikirim, server membuat UUID. Jika dikirim, nilainya harus berupa UUID non-nol dan dipakai sebagai `id` pesan. Server mengambil `consultation_id` dan `sender_id` dari koneksi WebSocket.
- `message_type` menerima `TEXT`, `IMAGE`, atau `DOCUMENT` (bawaan `TEXT`). Pesan wajib berisi teks atau `file_url` yang merujuk ke `/api/v1/uploads/{id}` milik pengirim.
- Setelah pesan tersimpan, server menyiarkan `SEND_MESSAGE` ke seluruh koneksi ruang, termasuk pengirim. Data siaran memuat `id`, `consultation_id`, `sender_id`, `message_type`, `content`, `sent_at`, dan `payload` untuk lampiran.
- Untuk mencoba lagi, kirim `message_id` yang sama dengan tipe, isi, dan lampiran yang sama dari pengirim dan konsultasi yang sama. Server menyiarkan ulang pesan dengan `sent_at` yang sudah tersimpan tanpa menambah baris. Penggunaan ID yang sama untuk pesan berbeda ditolak.

```json
{
  "event": "SEND_MESSAGE",
  "data": {
    "message_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "content": "Halo dokter, gejala pusing sudah berlangsung 2 hari.",
    "message_type": "TEXT"
  }
}
```

Event: MESSAGE_FAILED (server ke pengirim saja):

```json
{"event":"MESSAGE_FAILED","data":{"code":"SESSION_ENDED","message":"Konsultasi telah berakhir.","message_id":"d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44"}}
```

`message_id` disalin dari kiriman jika berisi UUID non-nol yang valid. Jika tidak, kolom tersebut dihilangkan. Server mengabaikan JSON yang rusak.

| Kode | Penyebab | Pesan |
| --- | --- | --- |
| `SESSION_ENDED` | Konsultasi telah berakhir. | Konsultasi telah berakhir. |
| `RETRY_LATER` | Batas 15 kiriman per 10 detik terlampaui, kepemilikan lampiran belum dapat diperiksa, atau penyimpanan atau siaran gagal. Jika siaran gagal, pesan mungkin sudah tersimpan. | Pesan gagal disimpan. Silakan coba lagi. |
| `MESSAGE_REJECTED` | ID atau tipe tidak sah, isi kosong tanpa lampiran, URL lampiran tidak sah, lampiran milik pengguna lain, atau ID sudah dipakai untuk pesan berbeda. | Pesan tidak dapat diterima. Periksa isi atau lampirannya. |

Event: WEBRTC_SIGNAL (pertukaran sinyal SDP/ICE):
Sinyal hanya diteruskan apabila sesi konsultasi berstatus `ACTIVE` dan tidak dikirim ke koneksi milik pengirim.

```json
{
  "event": "WEBRTC_SIGNAL",
  "data": {
    "consultation_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "type": "OFFER",
    "sdp": "v=0\r\no=- 4611731400430051336 2 IN IP4 127.0.0.1..."
  }
}
```

Event: SESSION_ENGAGED (Server ke Client):
```json
{
  "event": "SESSION_ENGAGED",
  "data": {
    "consultation_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "max_duration_seconds": 1800,
    "started_at": "2026-10-10T08:25:00Z"
  }
}
```

Event: SESSION_WARNING (Server ke Client):
```json
{
  "event": "SESSION_WARNING",
  "data": {
    "consultation_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "remaining_seconds": 60,
    "message": "Sesi telekonsultasi akan berakhir dalam 60 detik."
  }
}
```

Event: SESSION_TERMINATED (Server ke Client):
```json
{
  "event": "SESSION_TERMINATED",
  "data": {
    "consultation_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "reason": "MAX_DURATION_REACHED",
    "message": "Batas durasi 30 menit telah berakhir. Sesi ditutup."
  }
}
```
Jika sesi login dicabut, server menutup koneksi dengan kode `1008 Policy Violation`. Jika pemeriksaan mendeteksi konsultasi telah berakhir, server mengirim `SESSION_TERMINATED` dengan `reason: SESSION_ENDED`, lalu menutup koneksi dengan kode `1000 Normal Closure`.

---

## 7. GET /api/v1/consultations
Mengambil daftar antrean dan riwayat sesi telekonsultasi pengguna aktif (pasien atau dokter).

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response (200 OK):
```json
{
  "success": true,
  "data": [
    {
      "id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
      "consultation_code": "TC-20261010-0012",
      "status": "PAID_WAITING_DOCTOR",
      "max_duration_seconds": 1800,
      "price": 150000.00
    }
  ]
}
```

---

## 8. GET /api/v1/consultations/{id}/ice-servers
Menyajikan daftar server STUN dan kredensial TURN sementara HMAC-SHA1 khusus pasien pemilik, dokter penanggung jawab, atau administrator ketika sesi berstatus `PAID_WAITING_DOCTOR` atau `ACTIVE` (`HTTP 403` bagi pihak ketiga, `HTTP 409` bila sesi sudah berakhir atau belum lunas). Masa berlaku kredensial dibatasi sisa durasi sesi.

Response (200 OK):
```json
{
  "success": true,
  "data": [
    {
      "urls": [
        "stun:stun.l.google.com:19302",
        "stun:stun1.l.google.com:19302"
      ]
    },
    {
      "urls": [
        "turn:turn.bridgecare.local:3478?transport=udp"
      ],
      "username": "1792100000:a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11",
      "credential": "kRedensialHmacSha1Base64=="
    }
  ]
}
```

---

## 9. GET /api/v1/doctors/{id}/schedules
Mengambil daftar jendela jadwal konsultasi dokter beserta sisa kuota aktif pada tanggal sasaran (`?date=YYYY-MM-DD`).

Response (200 OK):
```json
{
  "success": true,
  "data": [
    {
      "id": "c4eebc99-9c0b-4ef8-bb6d-6bb9bd380a10",
      "doctor_id": "21000000-0000-0000-0000-000000000002",
      "day_of_week": 1,
      "start_time": "09:00",
      "end_time": "17:00",
      "max_quota": 12,
      "is_active": true,
      "booked_count": 3,
      "remaining_quota": 9
    }
  ]
}
```

---

## 10. PUT /api/v1/doctors/me/schedules
Dokter terverifikasi mengganti jadwal serta kuota praktik konsultasinya secara atomik memakai `claims.ProviderID`.

Request Payload:
```json
{
  "schedules": [
    {
      "day_of_week": 1,
      "start_time": "09:00",
      "end_time": "17:00",
      "max_quota": 12,
      "is_active": true
    }
  ]
}
```

---

## 11. POST /api/v1/consultations/{id}/end
Dokter penanggung jawab mengakhiri sesi `ACTIVE` lebih awal sebelum batas waktu 30 menit tercapai, menghapus jadwal ZSET di Redis, serta memicu sinyal penutupan WebSocket `ENDED_BY_DOCTOR` (kode `1000`).

Response (200 OK):
```json
{
  "success": true,
  "data": {
    "consultation_id": "d3eebc99-9c0b-4ef8-bb6d-6bb9bd380a44",
    "status": "CONSULTATION_ENDED",
    "ended_at": "2026-10-10T08:42:10Z"
  }
}
```


