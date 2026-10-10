# Kontrak API: Autentikasi & Identitas

## 1. POST /api/v1/auth/register
Mendaftarkan akun pasien atau profesional medis baru ke dalam platform.

Request Headers:
```text
Content-Type: application/json
```

Request Payload:
```json
{
  "email": "sarah.santoso@bridgecare.id",
  "password": "SecurePassword123!",
  "full_name": "Sarah Santoso",
  "phone_number": "+6281122334455",
  "role": "PATIENT"
}
```

Response (201 Created):
```json
{
  "success": true,
  "data": {
    "user_id": "b3eebc99-9c0b-4ef8-bb6d-6bb9bd380a99",
    "email": "sarah.santoso@bridgecare.id",
    "full_name": "Sarah Santoso",
    "role": "PATIENT",
    "created_at": "2026-10-10T08:19:55Z"
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-reg-01"
  }
}
```

---

## 2. POST /api/v1/auth/login
Memvalidasi kredensial pengguna dan mengembalikan JWT Access Token serta Refresh Token di HTTP-Only Cookie.

Request Headers:
```text
Content-Type: application/json
```

Request Payload:
```json
{
  "email": "doctor.handoko@bridgecare.id",
  "password": "CorrectPassword123!"
}
```

Response Headers:
```text
HTTP/1.1 200 OK
Content-Type: application/json
Set-Cookie: refresh_token=abc123refresh; HttpOnly; Secure; SameSite=Strict; Path=/api/v1/auth; Max-Age=604800
```

Response Payload (200 OK):
```json
{
  "success": true,
  "data": {
    "access_token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.header.payload.signature",
    "token_type": "Bearer",
    "expires_in": 900,
    "user": {
      "id": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11",
      "email": "doctor.handoko@bridgecare.id",
      "full_name": "Dr. Handoko, Sp.PD",
      "role": "DOCTOR"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-login-01"
  }
}
```

---

## 3. POST /api/v1/auth/refresh
Menerbitkan JWT Access Token baru menggunakan Refresh Token yang tersimpan di cookie.

Request Headers:
```text
Cookie: refresh_token=abc123refresh
```

Response Payload (200 OK):
```json
{
  "success": true,
  "data": {
    "access_token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.newtoken.signature",
    "token_type": "Bearer",
    "expires_in": 900
  },
  "meta": {
    "timestamp": "2026-10-10T08:34:55Z",
    "request_id": "req-refresh-01"
  }
}
```

---

## 4. GET /api/v1/auth/me
Mengambil data profil dan sesi pengguna yang sedang terotentikasi.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response Payload (200 OK):
```json
{
  "success": true,
  "data": {
    "id": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11",
    "email": "doctor.handoko@bridgecare.id",
    "full_name": "Dr. Handoko, Sp.PD",
    "phone_number": "+6281234567890",
    "role": "DOCTOR",
    "is_active": true
  },
  "meta": {
    "timestamp": "2026-10-10T08:35:00Z",
    "request_id": "req-me-01"
  }
}
```

---

## 5. POST /api/v1/auth/logout
Menghapus sesi refresh token pada cookie dan menolak token aktif.

Request Headers:
```text
Authorization: Bearer <access_token>
Cookie: refresh_token=abc123refresh
```

Response Headers:
```text
Set-Cookie: refresh_token=; HttpOnly; Secure; SameSite=Strict; Path=/api/v1/auth; Max-Age=0
```

Response Payload (200 OK):
```json
{
  "success": true,
  "data": {
    "message": "Sesi otentikasi berhasil diterminasi."
  },
  "meta": {
    "timestamp": "2026-10-10T08:36:00Z",
    "request_id": "req-logout-01"
  }
}
```
