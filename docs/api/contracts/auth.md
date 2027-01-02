# Kontrak API: Autentikasi & Identitas

Token akses dan refresh ditandatangani dengan kunci Ed25519 yang sama (`alg: EdDSA`). Header `kid` memilih kunci publik. Verifikasi mewajibkan `exp`, `iss: bridgecare-identity`, dan `jti`. Token dengan `token_type: refresh` tidak dapat dipakai sebagai token akses, dan token dengan `token_type: access` tidak dapat dipakai untuk refresh. Token HS256 lama ditolak. Klaim `sid` mengidentifikasi sesi login dan nilainya tetap sama saat refresh. Token EdDSA lama tanpa `sid` tetap diterima dan mendapat `sid` saat refresh. Pencabutan sesi memakai Redis.

## GET /.well-known/jwks.json

Endpoint publik tanpa autentikasi. Respons `200 OK` bertipe `application/json` dengan header `Cache-Control: public, max-age=300`. Isi respons adalah objek `keys` berisi daftar kunci publik, tanpa envelope API. Setiap kunci memuat `kty: OKP`, `crv: Ed25519`, `use: sig`, `alg: EdDSA`, `kid`, dan `x`. Nilai `kid` adalah 16 byte pertama SHA-256 dari kunci publik, dan `x` adalah byte kunci publik. Keduanya dikodekan dengan base64url tanpa padding. Respons tidak memuat seed atau kunci privat.

## 1. POST /api/v1/auth/register/patient
Mendaftarkan akun pasien baru dan menginisiasi profil kesehatan dasar secara atomik. Peran akun dikunci menjadi `PATIENT`.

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
  "gender": "FEMALE",
  "date_of_birth": "1995-05-14",
  "address_line": "Jl. Sudirman Kav 21, Jakarta Selatan"
}
```

Response (201 Created):
```json
{
  "success": true,
  "message": "Patient registered successfully",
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

## 2. POST /api/v1/auth/register/provider
Mendaftarkan akun tenaga kesehatan baru (`DOCTOR`, `NURSE`, atau `PHYSIOTHERAPIST`) beserta profil kredensial STR/SIP dengan status awal menunggu verifikasi. Permintaan peran `ADMIN` ditolak dengan HTTP `403`. `hourly_rate` wajib berupa rupiah bulat positif; tarif pecahan ditolak dengan `422`.

Request Headers:
```text
Content-Type: application/json
```

Request Payload:
```json
{
  "email": "nurse.maya@bridgecare.id",
  "password": "SecurePassword123!",
  "full_name": "Ns. Maya Putri, S.Kep",
  "phone_number": "+628123450001",
  "role": "NURSE",
  "str_number": "STR-NURSE-7788",
  "sip_number": "SIP-NURSE-7788",
  "specialization": "Perawat Medis",
  "hourly_rate": 185000,
  "bio": "Perawat medis berpengalaman perawatan rumah."
}
```

Dokumen STR/SIP wajib diunggah setelah autentikasi lewat `POST /api/v1/uploads/documents`, kemudian ditautkan lewat `PUT /api/v1/auth/profile` menggunakan URL format `/api/v1/uploads/{id}` milik akun terkait.

Response (201 Created):
```json
{
  "success": true,
  "message": "Healthcare provider registered successfully",
  "data": {
    "user_id": "a9eebc99-9c0b-4ef8-bb6d-6bb9bd380a10",
    "provider_id": "b1eebc99-9c0b-4ef8-bb6d-6bb9bd380a22",
    "email": "nurse.maya@bridgecare.id",
    "full_name": "Ns. Maya Putri, S.Kep",
    "role": "NURSE",
    "created_at": "2026-10-10T08:19:55Z"
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-reg-prov-01"
  }
}
```

---

## 3. POST /api/v1/auth/login
Memvalidasi kredensial pengguna dan mengembalikan JWT Access Token serta Refresh Token bersecret terpisah di HTTP-Only Cookie. Token memuat `provider_id` dan `is_verified` untuk tenaga medis.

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
Set-Cookie: refresh_token=abc123refresh; HttpOnly; SameSite=Strict; Path=/api/v1/auth; Max-Age=604800
```

Response Payload (200 OK):
```json
{
  "success": true,
  "message": "Login successful",
  "data": {
    "access_token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.header.payload.signature",
    "token_type": "Bearer",
    "expires_in": 900,
    "user": {
      "id": "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11",
      "provider_id": "21000000-0000-0000-0000-000000000002",
      "email": "doctor.handoko@bridgecare.id",
      "full_name": "Dr. Handoko, Sp.PD",
      "role": "DOCTOR",
      "is_verified": true
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:19:55Z",
    "request_id": "req-login-01"
  }
}
```

---

## 4. POST /api/v1/auth/refresh
Memvalidasi Refresh Token dari cookie dengan secret refresh khusus, mencabut JTI lama di Redis, merotasi cookie refresh baru, serta menerbitkan JWT Access Token baru.

Request Headers:
```text
Cookie: refresh_token=abc123refresh
```

Response Payload (200 OK):
```json
{
  "success": true,
  "message": "Token refreshed successfully",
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

## 5. GET /api/v1/auth/me
Mengambil detail akun, profil kesehatan dasar pasien, serta profil mitra tenaga medis milik pengguna terotentikasi.

Request Headers:
```text
Authorization: Bearer <access_token>
```

Response Payload (200 OK):
```json
{
  "success": true,
  "message": "User details retrieved successfully",
  "data": {
    "id": "60000000-0000-0000-0000-000000000006",
    "email": "sarah.santoso@bridgecare.id",
    "full_name": "Sarah Santoso",
    "phone_number": "+6281100000006",
    "role": "PATIENT",
    "is_active": true,
    "profile": {
      "date_of_birth": "1995-05-14",
      "gender": "FEMALE",
      "address_line": "Jl. Sudirman Kav 21, Jakarta Selatan",
      "emergency_contact_name": "Budi Santoso",
      "emergency_contact_phone": "+6281199990001",
      "medical_notes": "Riwayat perawatan pasca operasi ringan",
      "blood_type": "O+",
      "allergies": "Penisilin",
      "chronic_conditions": "Tidak ada"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:35:00Z",
    "request_id": "req-me-01"
  }
}
```

---

## 6. PUT /api/v1/auth/profile
Memperbarui biodata kontak, rekam medis dasar pasien, maupun biografi serta berkas dokumen STR/SIP tenaga kesehatan tanpa mengizinkan perubahan status verifikasi mandiri. URL `str_document_url` dan `sip_document_url` wajib berformat `/api/v1/uploads/{id}` dan dimiliki akun pemanggil. Perubahan pada `str_document_url`, `sip_document_url`, atau `specialization` milik tenaga kesehatan berstatus `VERIFIED` secara atomik mereset status menjadi `PENDING` (`is_verified = false`) dan mencabut sesi token aktif sampai administrator memverifikasi ulang.

Jika dikirim, `hourly_rate` wajib berupa rupiah bulat positif. Tarif pecahan ditolak dengan `422`.

Request Headers:
```text
Content-Type: application/json
Authorization: Bearer <access_token>
```

Request Payload:
```json
{
  "full_name": "Sarah Santoso",
  "blood_type": "AB+",
  "allergies": "Seafood",
  "chronic_conditions": "Hipertensi ringan",
  "emergency_contact_name": "Budi Santoso",
  "emergency_contact_phone": "+6281199990001"
}
```

Response Payload (200 OK):
```json
{
  "success": true,
  "message": "Profile updated successfully",
  "data": {
    "id": "60000000-0000-0000-0000-000000000006",
    "email": "sarah.santoso@bridgecare.id",
    "full_name": "Sarah Santoso",
    "phone_number": "+6281100000006",
    "role": "PATIENT",
    "is_active": true,
    "profile": {
      "blood_type": "AB+",
      "allergies": "Seafood",
      "chronic_conditions": "Hipertensi ringan"
    }
  },
  "meta": {
    "timestamp": "2026-10-10T08:35:30Z",
    "request_id": "req-profile-01"
  }
}
```

---

## 7. POST /api/v1/auth/logout
Menghapus cookie refresh token dan mencabut sesi login perangkat ini beserta seluruh token turunannya. Sesi di perangkat lain tetap berlaku.

Request Headers:
```text
Authorization: Bearer <access_token>
Cookie: refresh_token=abc123refresh
```

Response Headers:
```text
Set-Cookie: refresh_token=; HttpOnly; SameSite=Strict; Path=/api/v1/auth; Max-Age=0
```

Response Payload (200 OK):
```json
{
  "success": true,
  "message": "Logout successful",
  "data": null,
  "meta": {
    "timestamp": "2026-10-10T08:36:00Z",
    "request_id": "req-logout-01"
  }
}
```

---

## 8. GET /api/v1/uploads/{id}
Menyajikan berkas terunggah secara terautentikasi khusus pemilik berkas, administrator, atau peserta sesi telekonsultasi yang menautkan berkas terkait. Rute publik `/uploads/*` telah dihapus. Respons menyertakan `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, `Cache-Control: private, no-store`, dan `Content-Disposition: attachment` untuk dokumen PDF (`inline` untuk JPEG/PNG).

Request Headers:
```text
Authorization: Bearer <access_token>
```
