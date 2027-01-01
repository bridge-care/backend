# Entity Relationship Diagram (ERD) & Kamus Data Relasional

## Repositori: bridge-care/backend
Dokumen ini mendefinisikan arsitektur relasional per proses bisnis, kamus data lengkap, aturan peniadaan ID pada tabel pivoting, standarisasi UUID global, serta skrip DDL PostgreSQL 16.

---

## 1. Aturan Baku Skema Relasional

1. **Standarisasi UUID Global:** Seluruh identifier entitas independen wajib menggunakan tipe data `UUID` (`DEFAULT uuid_generate_v4()`) guna mengeliminasi kerentanan enumerasi dan manipulasi ID sekuensial.
2. **Peniadaan Kolom ID pada Tabel Pivoting:** Setiap tabel pivoting (junction table yang menghubungkan relasi many-to-many) dilarang menggunakan kolom surrogate `id`. Kunci primer wajib dibentuk murni dari composite primary key pasangan foreign key yang dihubungkan (`PRIMARY KEY (fk_a, fk_b)`).
3. **Peniadaan Kolom ID pada Tabel Ekstensi 1-ke-1:** Tabel profil pelengkap entitas (`user_profiles`) menggunakan foreign key induk sebagai kunci primer tunggal (`user_id UUID PRIMARY KEY`) tanpa surrogate `id`.
4. **Batasan Presisi Tipe Data (Universal Boundaries):** Larangan alokasi generik `VARCHAR(255)`. Alokasi nama dan email maksimal `VARCHAR(100)`, hash sandi `CHAR(60)`, nomor telepon `VARCHAR(20)`, kode transaksi `VARCHAR(30)` hingga `VARCHAR(50)`, durasi sesi `SMALLINT` (2 byte), dan moneter `NUMERIC(12, 2)`.
5. **Standarisasi Indeksasi Berkinerja Tinggi:** Seluruh Foreign Key terindeks B-Tree eksplisit, urutan komposit wajib ekuivalen sebelum rentang/sortir (`equality first`), pemanfaatan indeks parsial (`WHERE is_active = TRUE`), indeks pelindung otentikasi (`INCLUDE`), dan indeks kursor untuk Keyset Pagination.
6. **Konsistensi Bahasa Objek Basis Data:** Seluruh nama tabel, kolom, indeks, tipe enum, dan constraint wajib 100% menggunakan Bahasa Inggris baku berformat `snake_case`.


---

## Salinan Identity pada Domain

Migrasi `000012_create_identity_copies` membuat enam tabel tanpa FK ke identity. Setiap tabel memakai `id UUID` dari sumber sebagai PK dan `version BIGINT NOT NULL DEFAULT 0`. Seeder mengisi baris baru dengan versi 0. Migrasi mengunci tabel sumber dan memakai nilai terakhir sequence `outbox` sebagai versi awal, atau 0 jika sequence belum pernah dipakai. Penghapusan event lama tidak mengatur ulang sequence. Konsumen memakai `seq` event sebagai versi dan hanya mengganti baris bila versi event lebih tinggi.

| Tabel | Sumber | Kolom selain `id` dan `version` |
|---|---|---|
| `booking_users`, `consultation_users`, `ambulance_users` | `users` | `role`, `is_active`, `full_name`, `email`, `phone_number` |
| `booking_providers` | `healthcare_providers` | `user_id`, `is_verified`, `specialization`, `str_number`, `hourly_rate`, `bio`, `rating`, `total_reviews` |
| `consultation_providers` | `healthcare_providers` | `user_id`, `is_verified`, `hourly_rate` |
| `consultation_files` | `uploaded_files` | `uploader_id` |

Kolom salinan memakai tipe dan panjang kolom sumber. Kedua salinan provider memiliki indeks `user_id`. Pencarian substring tetap memakai `ILIKE` tanpa ekstensi tambahan. FK pada tabel transaksi lama tetap berlaku hingga B5.

## Saga pembayaran

Migrasi `000013_payment_saga` menambah salinan `payment_orders` milik payment. PK `(order_type, order_ref)` mengidentifikasi pesanan; kolom lainnya adalah `patient_id`, `status`, `amount`, `refund_reason`, `paid_at`, `version`, dan `updated_at`. Pengisian awal memakai batas sequence outbox saat tabel sumber dikunci. Konsumen hanya menerima versi lebih tinggi.

`payments` menyimpan `patient_id`, waktu pengiriman settlement, `settlement_retry_count`, serta penanda pengambilan hak menerbitkan token. Booking, consultation, dan ambulance menyimpan `paid_at` dan `refund_reason`. Ambulans juga menyimpan `billing_status`, `billing_attempts`, dan `billing_next_attempt_at`. FK lama tetap berlaku sampai B5.

`paid_at` menandakan settlement sudah diterapkan oleh domain pesanan. Migrasi membiarkannya kosong pada pesanan yang masih menunggu pembayaran, kedaluwarsa, atau batal, dan perjalanan yang baru tiba di rumah sakit. Payment mengirim ulang settlement saat salinan belum memiliki `paid_at`. Untuk payment lama berstatus `SETTLEMENT` atau `CAPTURE` tanpa `settlement_time`, migrasi memakai `updated_at` sebelum perubahan `patient_id`.

`ledger_opening_balance` menyimpan saldo bersih dan waktu ledger terakhir pada saat migrasi, tanpa mengubah entri lama. Setelah migrasi, penulisan ledger memakai saldo entri terbaru lewat `idx_ledger_latest`.

## Proyeksi pelaporan dan notifikasi

Migrasi `000014` mengisi `reporting_orders`, `reporting_providers`, `reporting_fleets`, dan `reporting_ledger` dari tabel asal dengan batas versi outbox. Indeks `(order_type, status)` mendukung hitungan status pesanan. `ambulance_requests.billing_audited` mencegah audit penerbitan tagihan ganda saat percobaan ulang atau settlement. `notification_users` menyimpan email dan status aktif; `notification_orders` menyimpan kode dan pemilik pesanan. `notification_deliveries` unik per jenis, referensi pesanan, kejadian, dan kanal. Indeks parsial mendukung pengambilan antrean `PENDING`. `notification_push_receipts` menyimpan perangkat yang sudah menerima pengiriman. Data lama tidak dimasukkan ke antrean. `audit_logs.event_id` unik dan nullable agar baris lama tetap utuh.

## 2. Diagram Hubungan Entitas (ERD) per Proses Bisnis

### 2.1 Diagram Global Seluruh Domain Sistem
```mermaid
erDiagram
    USERS ||--o| USER_PROFILES : owns
    USERS ||--o| HEALTHCARE_PROVIDERS : registers_as
    USERS ||--o{ HOME_CARE_BOOKINGS : requests
    USERS ||--o{ CONSULTATIONS : attends
    USERS ||--o{ AMBULANCE_REQUESTS : initiates
    USERS ||--o{ AMBULANCE_FLEETS : drives
    USERS ||--o{ CONSULTATION_MESSAGES : writes
    USERS ||--o{ UPLOADED_FILES : uploads

    HEALTHCARE_PROVIDERS ||--o{ PROVIDER_SERVICES : offers
    HEALTHCARE_PROVIDERS ||--o{ DOCTOR_SCHEDULES : defines
    SERVICE_CATALOGS ||--o{ PROVIDER_SERVICES : categorized_in

    HEALTHCARE_PROVIDERS ||--o{ HOME_CARE_BOOKINGS : assigned_to
    SERVICE_CATALOGS ||--o{ HOME_CARE_BOOKINGS : includes_service
    HOME_CARE_BOOKINGS ||--o| HOME_CARE_ACTION_SUMMARIES : summarizes
    HEALTHCARE_PROVIDERS ||--o{ HOME_CARE_ACTION_SUMMARIES : records
    HEALTHCARE_PROVIDERS ||--o{ CONSULTATIONS : provides

    CONSULTATIONS ||--o{ CONSULTATION_MESSAGES : contains

    AMBULANCE_FLEETS ||--o{ AMBULANCE_TELEMETRY_LOCATIONS : emits
    AMBULANCE_FLEETS ||--o{ AMBULANCE_REQUESTS : dispatched_for

    HOME_CARE_BOOKINGS ||--o| PAYMENTS : billed_in
    CONSULTATIONS ||--o| PAYMENTS : billed_in
    AMBULANCE_REQUESTS ||--o| PAYMENTS : billed_in

    PAYMENTS ||--o{ FINANCIAL_LEDGER_ENTRIES : reconciles
    PAYMENTS ||--o{ PAYMENT_WEBHOOK_EVENTS : verifies
```

---

### 2.2 Proses Bisnis 1: Identitas, Profil, & Katalog Layanan Paramedis
Mengelola kredensial akun, profil personal, katalog tindakan medis, dan tabel pivoting penugasan kompetensi paramedis tanpa surrogate ID.

```mermaid
erDiagram
    USERS {
        uuid id PK
        string email UK
        string password_hash
        string full_name
        string phone_number UK
        user_role_enum role
        boolean is_active
        timestamptz created_at
        timestamptz updated_at
    }

    USER_PROFILES {
        uuid user_id PK, FK
        date date_of_birth
        gender_enum gender
        text address_line
        string emergency_contact_name
        string emergency_contact_phone
        text medical_notes
        string blood_type
        text allergies
        text chronic_conditions
        timestamptz created_at
        timestamptz updated_at
    }

    HEALTHCARE_PROVIDERS {
        uuid id PK
        uuid user_id FK, UK
        string str_number UK
        string sip_number
        string specialization
        numeric hourly_rate
        string str_document_url
        string sip_document_url
        text bio
        numeric rating
        int total_reviews
        boolean is_verified
        string verification_status
        timestamptz verified_at
        text rejection_reason
        timestamptz created_at
        timestamptz updated_at
    }

    DOCTOR_SCHEDULES {
        uuid id PK
        uuid doctor_id FK
        smallint day_of_week
        time start_time
        time end_time
        smallint max_quota
        boolean is_active
        timestamptz created_at
        timestamptz updated_at
    }

    SERVICE_CATALOGS {
        uuid id PK
        string service_name UK
        string category
        text description
        numeric base_rate
        boolean is_active
        timestamptz created_at
        timestamptz updated_at
    }

    PROVIDER_SERVICES {
        uuid provider_id PK, FK
        uuid service_id PK, FK
        numeric custom_rate
        timestamptz created_at
    }

    USERS ||--o| USER_PROFILES : profile_details
    USERS ||--o| HEALTHCARE_PROVIDERS : provider_credentials
    HEALTHCARE_PROVIDERS ||--o{ PROVIDER_SERVICES : provides
    HEALTHCARE_PROVIDERS ||--o{ DOCTOR_SCHEDULES : defines
    SERVICE_CATALOGS ||--o{ PROVIDER_SERVICES : associates
```

---

### 2.3 Proses Bisnis 2: Reservasi Home Care (Perawat & Fisioterapis)
Mengatur reservasi layanan home care dengan keterikatan ke katalog tindakan medis dan exclusion constraint temporal.

```mermaid
erDiagram
    USERS ||--o{ HOME_CARE_BOOKINGS : places_order
    HEALTHCARE_PROVIDERS ||--o{ HOME_CARE_BOOKINGS : renders_service
    SERVICE_CATALOGS ||--o{ HOME_CARE_BOOKINGS : applies_service
    HOME_CARE_BOOKINGS ||--o| HOME_CARE_ACTION_SUMMARIES : summarizes
    HOME_CARE_BOOKINGS ||--o| PAYMENTS : generates_invoice

    HOME_CARE_ACTION_SUMMARIES {
        uuid id PK
        uuid booking_id FK, UK
        uuid healthcare_provider_id FK
        string blood_pressure
        smallint heart_rate_bpm
        numeric temperature_celsius
        smallint oxygen_saturation
        text clinical_notes
        text recommendations
        timestamptz recorded_at
        timestamptz created_at
        timestamptz updated_at
    }

    HOME_CARE_BOOKINGS {
        uuid id PK
        string booking_code UK
        uuid patient_id FK
        uuid healthcare_provider_id FK
        uuid service_id FK
        tstzrange booking_period
        text service_address
        numeric service_latitude
        numeric service_longitude
        numeric base_price
        numeric total_price
        booking_status_enum status
        timestamptz created_at
        timestamptz updated_at
    }

    PAYMENTS {
        uuid id PK
        string order_id UK
        uuid booking_id FK
        numeric gross_amount
        payment_gateway_status_enum transaction_status
        timestamptz expiry_time
    }
```

---

### 2.4 Proses Bisnis 3: Telekonsultasi Real-Time & Rekam Pesan
Mengelola sesi konsultasi dokter, batas durasi 30 menit, riwayat percakapan, dan resume resep medis.

```mermaid
erDiagram
    USERS ||--o{ CONSULTATIONS : consults_as_patient
    HEALTHCARE_PROVIDERS ||--o{ CONSULTATIONS : consults_as_doctor
    CONSULTATIONS ||--o{ CONSULTATION_MESSAGES : contains_chats
    CONSULTATIONS ||--o| PAYMENTS : generates_invoice

    CONSULTATIONS {
        uuid id PK
        string consultation_code UK
        uuid patient_id FK
        uuid doctor_id FK
        timestamptz scheduled_start
        timestamptz actual_started_at
        timestamptz actual_ended_at
        int max_duration_seconds
        numeric price
        consultation_status_enum status
        text medical_summary
        jsonb prescription_data
        timestamptz created_at
        timestamptz updated_at
    }

    CONSULTATION_MESSAGES {
        uuid id PK
        uuid consultation_id FK
        uuid sender_id FK
        string message_type
        text content
        jsonb payload
        timestamptz sent_at
    }
```

---

### 2.5 Proses Bisnis 4: Logistik Ambulans Tanggap Darurat & Telemetri
Mengalokasikan armada secara atomik via `FOR UPDATE SKIP LOCKED` dan mencatat jejak lokasi terpisah.

```mermaid
erDiagram
    USERS ||--o{ AMBULANCE_FLEETS : driver_assignment
    USERS ||--o{ AMBULANCE_REQUESTS : caller_patient
    AMBULANCE_FLEETS ||--o{ AMBULANCE_TELEMETRY_LOCATIONS : location_stream
    AMBULANCE_FLEETS ||--o{ AMBULANCE_REQUESTS : assigned_vehicle
    AMBULANCE_REQUESTS ||--o| PAYMENTS : generates_bill

    AMBULANCE_FLEETS {
        uuid id PK
        string vehicle_plate_number UK
        string model_name
        uuid driver_id FK, UK
        ambulance_operational_status_enum operational_status
        boolean is_active
        geometry current_location
        numeric latitude
        numeric longitude
        timestamptz last_location_updated_at
        timestamptz created_at
        timestamptz updated_at
    }

    AMBULANCE_TELEMETRY_LOCATIONS {
        uuid id PK
        uuid fleet_id FK
        geometry location
        numeric latitude
        numeric longitude
        timestamptz recorded_at
    }

    AMBULANCE_REQUESTS {
        uuid id PK
        string request_code UK
        uuid patient_id FK
        uuid assigned_fleet_id FK
        text pickup_address
        numeric pickup_latitude
        numeric pickup_longitude
        geometry pickup_geom
        string destination_hospital_name
        numeric destination_latitude
        numeric destination_longitude
        geometry destination_geom
        ambulance_request_status_enum status
        numeric estimated_distance_km
        numeric total_fare
        timestamptz created_at
        timestamptz updated_at
    }

    AMBULANCE_COVERAGE_AREAS {
        uuid id PK
        string area_code UK
        string area_name
        geometry boundary
        numeric base_fare
        numeric per_km_fare
        boolean is_active
        timestamptz created_at
        timestamptz updated_at
    }
```

---

### 2.6 Proses Bisnis 5: Transaksi Pembayaran, Webhook, & Rekonsiliasi Ledger
Memproses transaksi Midtrans, mencatat idempotensi callback, dan mengelola ledger kompensasi pengembalian dana.

```mermaid
erDiagram
    PAYMENTS ||--o{ PAYMENT_WEBHOOK_EVENTS : receives_callbacks
    PAYMENTS ||--o{ FINANCIAL_LEDGER_ENTRIES : creates_ledger_record

    PAYMENTS {
        uuid id PK
        string order_id UK
        uuid booking_id FK
        uuid consultation_id FK
        uuid ambulance_request_id FK
        numeric gross_amount
        string currency
        string payment_type
        payment_gateway_status_enum transaction_status
        string payment_token
        text redirect_url
        timestamptz settlement_time
        timestamptz expiry_time
        timestamptz created_at
        timestamptz updated_at
    }

    PAYMENT_WEBHOOK_EVENTS {
        uuid id PK
        string order_id
        string transaction_status
        string payload_hash
        jsonb raw_payload
        timestamptz processed_at
    }

    FINANCIAL_LEDGER_ENTRIES {
        uuid id PK
        uuid payment_id FK
        string order_id
        ledger_entry_type_enum entry_type
        numeric amount
        numeric balance_after
        string reason_code
        text description
        timestamptz created_at
    }
```

---

## 3. Kamus Data Relasional

### 3.1 Tabel `users`
Menyimpan identitas autentikasi utama dan penentuan peran pengguna.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik akun pengguna |
| `email` | `VARCHAR(100)` | No | - | Unique Index (`INCLUDE`) | Alamat surat elektronik untuk login |
| `password_hash` | `CHAR(60)` | No | - | - | Hash sandi keamanan bcrypt |
| `full_name` | `VARCHAR(100)` | No | - | - | Nama lengkap resmi pengguna |
| `phone_number` | `VARCHAR(20)` | No | - | Unique Index | Nomor telepon aktif format E.164 |
| `role` | `user_role_enum` | No | - | Enum Type | Peran otorisasi hak akses |
| `is_active` | `BOOLEAN` | No | `TRUE` | - | Status keaktifan akses akun |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Stempel waktu pembuatan baris data |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Stempel waktu perubahan terakhir |

---

### 3.2 Tabel `user_profiles`
Tabel ekstensi satu-ke-satu tanpa surrogate ID untuk informasi demografi dan kontak darurat.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `user_id` | `UUID` | No | - | Primary Key, FK `users(id)` | Kunci primer tunggal turunan dari user |
| `date_of_birth` | `DATE` | Yes | - | - | Tanggal lahir pengguna |
| `gender` | `gender_enum` | Yes | - | Enum Type | Jenis kelamin (`MALE`, `FEMALE`) |
| `address_line` | `TEXT` | Yes | - | - | Alamat domisili lengkap |
| `emergency_contact_name` | `VARCHAR(100)` | Yes | - | - | Nama kontak darurat keluarga |
| `emergency_contact_phone` | `VARCHAR(20)` | Yes | - | - | Nomor telepon kontak darurat |
| `medical_notes` | `TEXT` | Yes | - | - | Riwayat alergi atau kondisi khusus |
| `blood_type` | `VARCHAR(5)` | Yes | - | - | Golongan darah dan rhesus pasien |
| `allergies` | `TEXT` | Yes | - | - | Daftar riwayat alergi obat/makanan |
| `chronic_conditions` | `TEXT` | Yes | - | - | Catatan penyakit kronis atau penyerta |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Stempel waktu pembuatan baris |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Stempel waktu perubahan terakhir |

---

### 3.3 Tabel `healthcare_providers`
Menyimpan kredensial profesional tenaga medis.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik mitra medis |
| `user_id` | `UUID` | No | - | FK `users(id)`, Unique | Relasi ke entitas akun induk |
| `str_number` | `VARCHAR(50)` | No | - | Unique Index | Nomor Surat Tanda Registrasi resmi |
| `sip_number` | `VARCHAR(50)` | Yes | - | - | Nomor Surat Izin Praktik |
| `specialization` | `VARCHAR(50)` | No | - | - | Bidang keahlian umum mitra |
| `hourly_rate` | `NUMERIC(12, 2)` | No | - | - | Tarif dasar layanan per jam |
| `str_document_url` | `VARCHAR(512)` | Yes | - | - | Lokasi berkas pindaian STR mitra |
| `sip_document_url` | `VARCHAR(512)` | Yes | - | - | Lokasi berkas pindaian SIP mitra |
| `bio` | `TEXT` | Yes | - | - | Biografi profesional singkat mitra |
| `rating` | `NUMERIC(3, 2)` | No | `0.00` | `CHECK (0..5)` | Nilai ulasan rata-rata mitra |
| `total_reviews` | `INTEGER` | No | `0` | `CHECK (>= 0)` | Jumlah ulasan pasien yang diterima |
| `is_verified` | `BOOLEAN` | No | `FALSE` | Partial Index | Status verifikasi dokumen |
| `verification_status` | `VARCHAR(20)` | No | `'PENDING'` | `CHECK (PENDING/VERIFIED/REJECTED)` | Status alur persetujuan verifikasi |
| `verified_at` | `TIMESTAMPTZ` | Yes | - | - | Waktu persetujuan verifikasi oleh admin |
| `rejection_reason` | `TEXT` | Yes | - | - | Alasan penolakan berkas verifikasi |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu pendaftaran mitra |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Waktu perubahan data mitra |

---

### 3.4 Tabel `service_catalogs`
Katalog master tindakan medis dan perawatan home care.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier master layanan medis |
| `service_name` | `VARCHAR(128)`| No | - | Unique Index | Nama tindakan medis |
| `category` | `VARCHAR(64)` | No | - | Index | Kategori layanan |
| `description` | `TEXT` | Yes | - | - | Deskripsi prosedur tindakan |
| `base_rate` | `NUMERIC(12, 2)`| No | - | - | Tarif acuan dasar tindakan |
| `is_active` | `BOOLEAN` | No | `TRUE` | - | Status ketersediaan layanan |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu pembuatan entri katalog |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Waktu perubahan entri katalog |

---

### 3.5 Tabel `provider_services` (Tabel Pivoting - Tanpa Kolom ID)
Tabel pivoting many-to-many antara mitra medis dan tindakan layanan. Murni menggunakan Composite Primary Key tanpa surrogate ID.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `provider_id` | `UUID` | No | - | PK Bagian 1, FK `healthcare_providers(id)` | Kunci asing mitra medis |
| `service_id` | `UUID` | No | - | PK Bagian 2, FK `service_catalogs(id)` | Kunci asing tindakan layanan |
| `custom_rate` | `NUMERIC(12, 2)`| Yes | - | - | Penyesuaian tarif per mitra |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu asosiasi dibentuk |

*Constraint Khusus:*
- `PRIMARY KEY (provider_id, service_id)`: Menjamin tidak ada entri duplikat tanpa membutuhkan kolom surrogate `id`.

---

### 3.6 Tabel `home_care_bookings`
Mencatat pesanan reservasi paramedis ke rumah dengan proteksi exclusion constraint temporal.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier internal pesanan |
| `booking_code` | `VARCHAR(64)` | No | - | Unique Index | Kode bisnis (`HC-YYYYMMDD-XXXX`) |
| `patient_id` | `UUID` | No | - | FK `users(id)`, Index | Pasien pemesan layanan |
| `healthcare_provider_id`| `UUID` | No | - | FK `healthcare_providers(id)` | Tenaga medis yang ditugaskan |
| `service_id` | `UUID` | Yes | - | FK `service_catalogs(id)` | Tindakan layanan yang dipesan |
| `booking_period` | `TSTZRANGE` | No | - | GiST Exclusion Constraint | Rentang waktu mulai s/d selesai |
| `service_address` | `TEXT` | No | - | - | Alamat tujuan tindakan medis |
| `service_latitude` | `NUMERIC(10, 7)`| No | - | - | Koordinat lintang lokasi pasien |
| `service_longitude` | `NUMERIC(10, 7)`| No | - | - | Koordinat bujur lokasi pasien |
| `base_price` | `NUMERIC(12, 2)`| No | - | - | Biaya layanan dasar |
| `total_price` | `NUMERIC(12, 2)`| No | - | - | Total tagihan wajib bayar |
| `status` | `booking_status_enum`| No | `'CREATED'` | Index | Status tahapan pesanan |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu inisiasi pesanan |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Waktu mutasi status terakhir |

---

### 3.7 Tabel `consultations`
Mengelola sesi telekonsultasi dokter secara real-time.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik sesi telekonsultasi |
| `consultation_code` | `VARCHAR(64)` | No | - | Unique Index | Kode bisnis (`TC-YYYYMMDD-XXXX`) |
| `patient_id` | `UUID` | No | - | FK `users(id)`, Index | Pasien peserta sesi |
| `doctor_id` | `UUID` | No | - | FK `healthcare_providers(id)` | Dokter penyedia telekonsultasi |
| `scheduled_start` | `TIMESTAMPTZ` | Yes | - | - | Waktu reservasi jadwal mulai |
| `actual_started_at` | `TIMESTAMPTZ` | Yes | - | - | Waktu koneksi WebSocket aktif pertama |
| `actual_ended_at` | `TIMESTAMPTZ` | Yes | - | - | Waktu sesi diterminasi sistem |
| `max_duration_seconds` | `INT` | No | `1800` | - | Batas durasi maksimal (30 menit) |
| `price` | `NUMERIC(12, 2)`| No | - | - | Biaya tarif konsultasi dokter |
| `status` | `consultation_status_enum`| No| `'PENDING_PAYMENT'`| Index | Status siklus hidup telekonsultasi |
| `medical_summary` | `TEXT` | Yes | - | - | Ringkasan resume anamnesis dokter |
| `prescription_data` | `JSONB` | Yes | - | - | Struktur resep obat digital |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu inisiasi sesi |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Waktu mutasi status terakhir |

---

### 3.8 Tabel `consultation_messages`
Menyimpan riwayat teks dan metadata frame komunikasi sesi telekonsultasi.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik rekaman pesan |
| `consultation_id` | `UUID` | No | - | FK `consultations(id)` ON DELETE CASCADE | Sesi konsultasi pemilik pesan |
| `sender_id` | `UUID` | No | - | FK `users(id)` | Penulis pesan |
| `message_type` | `VARCHAR(32)` | No | `'TEXT'` | - | Tipe konten (`TEXT`, `FILE`, `SYSTEM`) |
| `content` | `TEXT` | No | - | - | Isi pesan percakapan |
| `payload` | `JSONB` | Yes | - | - | Metadata lampiran atau sinyal |
| `sent_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Index Komposit | Stempel waktu pengiriman pesan |

---

### 3.9 Tabel `ambulance_fleets`
Menyimpan data fisik kendaraan armada ambulans dan status operasional.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik unit ambulans |
| `vehicle_plate_number` | `VARCHAR(32)` | No | - | Unique Index | Nomor plat kendaraan bermotor |
| `model_name` | `VARCHAR(128)`| No | - | - | Tipe dan jenis armada |
| `driver_id` | `UUID` | No | - | FK `users(id)`, Unique | Pengemudi yang ditugaskan |
| `operational_status` | `ambulance_operational_status_enum`| No| `'OFF_DUTY'`| Index | Status operasional ketersediaan |
| `is_active` | `BOOLEAN` | No | `TRUE` | Index | Status kelaikan operasional |
| `current_location` | `GEOMETRY(Point, 4326)`| Yes| - | Spatial Index GIST | Titik koordinat statis terakhir |
| `latitude` | `NUMERIC(10, 7)`| Yes | - | - | Representasi desimal lintang |
| `longitude` | `NUMERIC(10, 7)`| Yes | - | - | Representasi desimal bujur |
| `last_location_updated_at`| `TIMESTAMPTZ` | Yes | - | - | Waktu rekaman posisi terakhir |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu pendaftaran armada |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Waktu perubahan data armada |

---

### 3.10 Tabel `ambulance_telemetry_locations`
Merekam aliran data riwayat posisi koordinat GPS pengemudi tanpa mengunci baris armada.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier log telemetri GPS |
| `fleet_id` | `UUID` | No | - | FK `ambulance_fleets(id)` ON DELETE CASCADE | Unit armada pemancar sinyal |
| `location` | `GEOMETRY(Point, 4326)`| No| - | Spatial Index GIST | Objek spasial titik GPS |
| `latitude` | `NUMERIC(10, 7)`| No | - | - | Koordinat lintang saat pemancaran |
| `longitude` | `NUMERIC(10, 7)`| No | - | - | Koordinat bujur saat pemancaran |
| `recorded_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Index Waktu | Waktu rekaman diterima server |

---

### 3.11 Tabel `ambulance_requests`
Menyimpan transaksi panggilan ambulans darurat dan armada terpilih.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik panggilan darurat |
| `request_code` | `VARCHAR(64)` | No | - | Unique Index | Kode bisnis (`AMB-YYYYMMDD-XXXX`) |
| `patient_id` | `UUID` | No | - | FK `users(id)` | Pasien pemanggil darurat |
| `assigned_fleet_id` | `UUID` | Yes | - | FK `ambulance_fleets(id)` | Unit armada yang dialokasikan |
| `pickup_address` | `TEXT` | No | - | - | Alamat penjemputan |
| `pickup_latitude` | `NUMERIC(10, 7)`| No | - | - | Koordinat lintang penjemputan |
| `pickup_longitude` | `NUMERIC(10, 7)`| No | - | - | Koordinat bujur penjemputan |
| `pickup_geom` | `GEOMETRY(Point, 4326)`| Yes| - | - | Titik spasial jemput |
| `destination_hospital_name`| `VARCHAR(255)`| Yes| - | - | Nama rumah sakit rujukan |
| `destination_latitude` | `NUMERIC(10, 7)`| Yes | - | - | Koordinat lintang rumah sakit |
| `destination_longitude`| `NUMERIC(10, 7)`| Yes | - | - | Koordinat bujur rumah sakit |
| `destination_geom` | `GEOMETRY(Point, 4326)`| Yes| - | - | Titik spasial rumah sakit |
| `status` | `ambulance_request_status_enum`| No| `'SEARCHING_FLEET'`| Index | Status penanganan ambulans |
| `estimated_distance_km`| `NUMERIC(8, 2)` | Yes | - | - | Estimasi jarak tempuh armada |
| `total_fare` | `NUMERIC(12, 2)` | No | `0.00` | `CHECK (>= 0)` | Total tarif layanan ambulans darurat |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu panggilan masuk |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Waktu perubahan status penjemputan |

---

### 3.12 Tabel `payments`
Mencatat tagihan pembayaran, token Midtrans, dan status pelunasan transaksi.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik rekaman pembayaran |
| `order_id` | `VARCHAR(128)`| No | - | Unique Index | Nomor order rujukan payment gateway |
| `booking_id` | `UUID` | Yes | - | FK `home_care_bookings(id)` | Relasi transaksi home care |
| `consultation_id`| `UUID` | Yes | - | FK `consultations(id)` | Relasi transaksi telekonsultasi |
| `ambulance_request_id`| `UUID` | Yes | - | FK `ambulance_requests(id)` | Relasi transaksi ambulans |
| `gross_amount` | `NUMERIC(12, 2)`| No | - | - | Total tagihan wajib bayar |
| `currency` | `VARCHAR(8)` | No | `'IDR'` | - | Mata uang pembayaran |
| `payment_type` | `VARCHAR(64)` | Yes | - | - | Metode bayar |
| `transaction_status`| `payment_gateway_status_enum`| No| `'PENDING'`| Index | Status pembayaran dari gateway |
| `payment_token` | `VARCHAR(255)`| Yes | - | - | Snap Token otorisasi transaksi |
| `redirect_url` | `TEXT` | Yes | - | - | URL antarmuka pembayaran Midtrans |
| `settlement_time`| `TIMESTAMPTZ` | Yes | - | - | Waktu transaksi terverifikasi lunas |
| `expiry_time` | `TIMESTAMPTZ` | No | - | - | Batas waktu pelunasan pembayaran |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu penerbitan tagihan |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Waktu perubahan status pembayaran |

*Constraint Khusus:*
- `chk_payments_single_target`: Memastikan tepat satu dari `booking_id`, `consultation_id`, atau `ambulance_request_id` yang bernilai `NOT NULL`.

---

### 3.13 Tabel `payment_webhook_events`
Mencegah duplicate event processing (idempotensi mutlak) dari payment gateway.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik event webhook |
| `order_id` | `VARCHAR(128)`| No | - | Unique Index Komposit | Order ID pengirim callback |
| `transaction_status`| `VARCHAR(64)` | No | - | Unique Index Komposit | Status transaksi payload callback |
| `payload_hash` | `VARCHAR(128)`| No | - | - | Hash SHA-512 integritas request |
| `raw_payload` | `JSONB` | No | - | - | Salinan mentah payload JSON |
| `processed_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu event berhasil dicatat sistem |

*Constraint Khusus:*
- `uq_webhook_order_status`: Constraint unik pada `(order_id, transaction_status)`.

---

### 3.14 Tabel `financial_ledger_entries`
Mencatat audit mutasi finansial dan rekonsiliasi pengembalian dana berprinsip append-only.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik catatan ledger |
| `payment_id` | `UUID` | Yes | - | FK `payments(id)` ON DELETE SET NULL | Relasi opsional entitas pembayaran |
| `order_id` | `VARCHAR(128)`| No | - | Index | Nomor order rujukan mutasi dana |
| `entry_type` | `ledger_entry_type_enum`| No| - | Enum Type | Sifat mutasi (`DEBIT` atau `CREDIT`) |
| `amount` | `NUMERIC(12, 2)`| No | - | - | Nilai nominal dana transaksi |
| `balance_after` | `NUMERIC(12, 2)`| No | - | - | Saldo buku kas platform pasca mutasi |
| `reason_code` | `VARCHAR(50)` | No | - | - | Kode penyebab transaksi |
| `description` | `TEXT` | Yes | - | - | Penjelasan rinci latar belakang mutasi |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu mutasi dibukukan permanen |

---

### 3.15 Tabel `home_care_action_summaries`
Menyimpan tanda vital pasien dan resume tindakan medis kunjungan home care.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik resume kunjungan |
| `booking_id` | `UUID` | No | - | Unique Index, FK `home_care_bookings(id)` ON DELETE CASCADE | Reservasi home care terkait |
| `healthcare_provider_id` | `UUID` | No | - | Index, FK `healthcare_providers(id)` | Tenaga kesehatan pencatat resume |
| `blood_pressure` | `VARCHAR(20)` | No | - | - | Pengukuran tekanan darah (contoh: `120/80 mmHg`) |
| `heart_rate_bpm` | `SMALLINT` | No | - | `CHECK (1..300)` | Detak nadi per menit |
| `temperature_celsius` | `NUMERIC(4, 1)` | No | - | `CHECK (30.0..45.0)` | Suhu tubuh dalam Celcius |
| `oxygen_saturation` | `SMALLINT` | Yes | - | `CHECK (0..100)` | Saturasi oksigen darah (`SpO2`) |
| `clinical_notes` | `TEXT` | No | - | - | Catatan tindakan medis di rumah pasien |
| `recommendations` | `TEXT` | Yes | - | - | Rekomendasi perawatan lanjutan |
| `recorded_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Stempel waktu pencatatan medis |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Stempel waktu pembuatan baris |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Stempel waktu perubahan terakhir |

---

### 3.16 Tabel `doctor_schedules`
Menyimpan jadwal praktik mingguan dan batas kuota sesi dokter.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik jadwal dokter |
| `doctor_id` | `UUID` | No | - | Index, FK `healthcare_providers(id)` ON DELETE CASCADE | Dokter pemilik jadwal praktik |
| `day_of_week` | `SMALLINT` | No | - | `CHECK (0..6)` | Indeks hari mingguan (`0`=Minggu .. `6`=Sabtu) |
| `start_time` | `TIME` | No | - | Unique Komposit | Jam mulai sesi praktik |
| `end_time` | `TIME` | No | - | `CHECK (end_time > start_time)` | Jam berakhir sesi praktik |
| `max_quota` | `SMALLINT` | No | `10` | `CHECK (> 0)` | Kuota maksimal pasien per jendela |
| `is_active` | `BOOLEAN` | No | `TRUE` | Composite Index | Status keaktifan jadwal |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Stempel waktu pembuatan jadwal |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Stempel waktu perubahan jadwal |

---

### 3.17 Tabel `ambulance_coverage_areas`
Mendefinisikan poligon geospasial area operasional ambulans beserta tarif dasar dan tarif per kilometer.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | `uuid_generate_v4()` | Primary Key | Identifier unik zona cakupan |
| `area_code` | `VARCHAR(30)` | No | - | Unique Index | Kode unik zona layanan |
| `area_name` | `VARCHAR(100)` | No | - | - | Nama wilayah operasional |
| `boundary` | `GEOMETRY(Polygon, 4326)` | No | - | Spatial Index GIST | Poligon batas koordinat layanan terlayani |
| `base_fare` | `NUMERIC(12, 2)` | No | - | `CHECK (>= 0)` | Tarif dasar penjemputan dalam zona |
| `per_km_fare` | `NUMERIC(12, 2)` | No | - | `CHECK (>= 0)` | Tarif jarak per kilometer |
| `is_active` | `BOOLEAN` | No | `TRUE` | - | Status keaktifan area cakupan |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Stempel waktu pembuatan zona |
| `updated_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | Trigger Auto | Stempel waktu perubahan zona |

---

### 3.18 Tabel `uploaded_files`
Menyimpan kepemilikan dan metadata berkas terunggah yang didistribusikan melalui `GET /api/v1/uploads/{id}` terautentikasi.

| Nama Kolom | Tipe Data | Nullable | Nilai Default | Atribut & Constraint | Keterangan Fungsional |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `id` | `UUID` | No | - | Primary Key | Identifier unik berkas |
| `uploader_id` | `UUID` | No | - | FK `users(id)` ON DELETE CASCADE, Index | Pemilik akun pengunggah berkas |
| `stored_filename` | `VARCHAR(64)` | No | - | Unique (`uq_uploaded_files_filename`) | Nama berkas `<uuid>.(pdf/jpg/png)` di disk |
| `mime_type` | `VARCHAR(64)` | No | - | - | Tipe MIME hasil deteksi biner |
| `size_bytes` | `BIGINT` | No | - | `CHECK (> 0)` | Ukuran berkas dalam byte |
| `purpose` | `VARCHAR(30)` | No | `'GENERAL'` | - | Tujuan berkas (`STR`, `SIP`, `CONSULTATION_ATTACHMENT`, `GENERAL`) |
| `created_at` | `TIMESTAMPTZ` | No | `CURRENT_TIMESTAMP` | - | Waktu unggah berkas |

Constraint tambahan migrasi `000010_security_hardening_constraints`:
- Partial unique index `uq_payments_active_booking`, `uq_payments_active_consultation`, dan `uq_payments_active_ambulance` untuk satu pembayaran aktif/lunas per target.
- Partial unique index `uq_financial_ledger_settlement_credit` untuk mencegah duplikasi kredit penyelesaian pada `payment_id` yang sama.
- Partial unique index `uq_ambulance_active_patient` untuk membatasi satu panggilan ambulans aktif per pasien.
- Perluasan constraint GiST `exclude_provider_overlapping_confirmed_bookings` mencakup status `'COMPLETED'`.
- Constraint `CHECK (> 0)` pada kolom moneter (`gross_amount`, `amount`, `base_price`, `total_price`, `price`, `hourly_rate`, `base_rate`, serta `custom_rate IS NULL OR custom_rate > 0`).

---

## 4. Definisi Skrip DDL PostgreSQL 16 Murni

```sql
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS "btree_gist";
CREATE EXTENSION IF NOT EXISTS "postgis";

CREATE TYPE user_role_enum AS ENUM (
    'PATIENT',
    'DOCTOR',
    'NURSE',
    'PHYSIOTHERAPIST',
    'AMBULANCE_DRIVER',
    'DISPATCHER',
    'ADMIN'
);

CREATE TYPE gender_enum AS ENUM (
    'MALE',
    'FEMALE'
);

CREATE TYPE booking_status_enum AS ENUM (
    'CREATED',
    'PENDING_PAYMENT',
    'CONFIRMED',
    'IN_TRANSIT',
    'IN_SERVICE',
    'COMPLETED',
    'CANCELLED',
    'EXPIRED',
    'REQUIRES_REFUND',
    'REFUNDED'
);

CREATE TYPE consultation_status_enum AS ENUM (
    'PENDING_PAYMENT',
    'PAID_WAITING_DOCTOR',
    'ACTIVE',
    'CONSULTATION_ENDED',
    'SUMMARY_FILED',
    'CANCELLED',
    'EXPIRED',
    'REQUIRES_REFUND',
    'REFUNDED'
);

CREATE TYPE ambulance_request_status_enum AS ENUM (
    'SEARCHING_FLEET',
    'FLEET_ASSIGNED',
    'EN_ROUTE_PICKUP',
    'ON_SCENE',
    'EN_ROUTE_HOSPITAL',
    'ARRIVED_HOSPITAL',
    'COMPLETED',
    'CANCELLED',
    'NO_FLEET_AVAILABLE'
);

CREATE TYPE ambulance_operational_status_enum AS ENUM (
    'AVAILABLE',
    'ASSIGNED',
    'DISPATCHED',
    'MAINTENANCE',
    'OFF_DUTY'
);

CREATE TYPE payment_gateway_status_enum AS ENUM (
    'PENDING',
    'SETTLEMENT',
    'CAPTURE',
    'DENY',
    'CANCEL',
    'EXPIRE',
    'REFUND',
    'CHARGEBACK'
);

CREATE TYPE ledger_entry_type_enum AS ENUM (
    'DEBIT',
    'CREDIT'
);

CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    email VARCHAR(100) NOT NULL,
    password_hash CHAR(60) NOT NULL,
    full_name VARCHAR(100) NOT NULL,
    phone_number VARCHAR(20) NOT NULL,
    role user_role_enum NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_users_email UNIQUE (email),
    CONSTRAINT uq_users_phone UNIQUE (phone_number)
);

CREATE TABLE user_profiles (
    user_id UUID PRIMARY KEY,
    date_of_birth DATE,
    gender gender_enum,
    address_line TEXT,
    emergency_contact_name VARCHAR(100),
    emergency_contact_phone VARCHAR(20),
    medical_notes TEXT,
    blood_type VARCHAR(5),
    allergies TEXT,
    chronic_conditions TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_profiles_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
);

CREATE TABLE healthcare_providers (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id UUID NOT NULL,
    str_number VARCHAR(50) NOT NULL,
    sip_number VARCHAR(50),
    specialization VARCHAR(50) NOT NULL,
    hourly_rate NUMERIC(12, 2) NOT NULL,
    str_document_url VARCHAR(512),
    sip_document_url VARCHAR(512),
    bio TEXT,
    rating NUMERIC(3, 2) NOT NULL DEFAULT 0.00 CHECK (rating >= 0 AND rating <= 5.00),
    total_reviews INTEGER NOT NULL DEFAULT 0 CHECK (total_reviews >= 0),
    is_verified BOOLEAN NOT NULL DEFAULT FALSE,
    verification_status VARCHAR(20) NOT NULL DEFAULT 'PENDING' CHECK (verification_status IN ('PENDING', 'VERIFIED', 'REJECTED')),
    verified_at TIMESTAMPTZ,
    rejection_reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_providers_user UNIQUE (user_id),
    CONSTRAINT uq_providers_str UNIQUE (str_number),
    CONSTRAINT fk_providers_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
);

CREATE TABLE service_catalogs (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    service_name VARCHAR(100) NOT NULL,
    category VARCHAR(50) NOT NULL,
    description TEXT,
    base_rate NUMERIC(12, 2) NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_service_catalogs_name UNIQUE (service_name)
);

CREATE TABLE provider_services (
    provider_id UUID NOT NULL,
    service_id UUID NOT NULL,
    custom_rate NUMERIC(12, 2),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (provider_id, service_id),
    CONSTRAINT fk_provider_services_provider FOREIGN KEY (provider_id) REFERENCES healthcare_providers (id) ON DELETE CASCADE,
    CONSTRAINT fk_provider_services_service FOREIGN KEY (service_id) REFERENCES service_catalogs (id) ON DELETE CASCADE
);

CREATE TABLE home_care_bookings (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    booking_code VARCHAR(64) NOT NULL,
    patient_id UUID NOT NULL,
    healthcare_provider_id UUID NOT NULL,
    service_id UUID,
    booking_period TSTZRANGE NOT NULL,
    service_address TEXT NOT NULL,
    service_latitude NUMERIC(10, 7) NOT NULL,
    service_longitude NUMERIC(10, 7) NOT NULL,
    base_price NUMERIC(12, 2) NOT NULL,
    total_price NUMERIC(12, 2) NOT NULL,
    status booking_status_enum NOT NULL DEFAULT 'CREATED',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_bookings_code UNIQUE (booking_code),
    CONSTRAINT fk_bookings_patient FOREIGN KEY (patient_id) REFERENCES users (id),
    CONSTRAINT fk_bookings_provider FOREIGN KEY (healthcare_provider_id) REFERENCES healthcare_providers (id),
    CONSTRAINT fk_bookings_service FOREIGN KEY (service_id) REFERENCES service_catalogs (id),
    CONSTRAINT exclude_provider_overlapping_confirmed_bookings EXCLUDE USING gist (
        healthcare_provider_id WITH =,
        booking_period WITH &&
    ) WHERE (status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE'))
);

CREATE TABLE consultations (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    consultation_code VARCHAR(64) NOT NULL,
    patient_id UUID NOT NULL,
    doctor_id UUID NOT NULL,
    scheduled_start TIMESTAMPTZ,
    actual_started_at TIMESTAMPTZ,
    actual_ended_at TIMESTAMPTZ,
    max_duration_seconds INT NOT NULL DEFAULT 1800,
    price NUMERIC(12, 2) NOT NULL,
    status consultation_status_enum NOT NULL DEFAULT 'PENDING_PAYMENT',
    medical_summary TEXT,
    prescription_data JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_consultations_code UNIQUE (consultation_code),
    CONSTRAINT fk_consultations_patient FOREIGN KEY (patient_id) REFERENCES users (id),
    CONSTRAINT fk_consultations_doctor FOREIGN KEY (doctor_id) REFERENCES healthcare_providers (id)
);

CREATE TABLE consultation_messages (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    consultation_id UUID NOT NULL,
    sender_id UUID NOT NULL,
    message_type VARCHAR(32) NOT NULL DEFAULT 'TEXT',
    content TEXT NOT NULL,
    payload JSONB,
    sent_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_messages_consultation FOREIGN KEY (consultation_id) REFERENCES consultations (id) ON DELETE CASCADE,
    CONSTRAINT fk_messages_sender FOREIGN KEY (sender_id) REFERENCES users (id)
);

CREATE TABLE ambulance_fleets (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    vehicle_plate_number VARCHAR(32) NOT NULL,
    model_name VARCHAR(128) NOT NULL,
    driver_id UUID NOT NULL,
    operational_status ambulance_operational_status_enum NOT NULL DEFAULT 'OFF_DUTY',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    current_location GEOMETRY(Point, 4326),
    latitude NUMERIC(10, 7),
    longitude NUMERIC(10, 7),
    last_location_updated_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ambulance_plate UNIQUE (vehicle_plate_number),
    CONSTRAINT uq_ambulance_driver UNIQUE (driver_id),
    CONSTRAINT fk_ambulance_driver FOREIGN KEY (driver_id) REFERENCES users (id)
);

CREATE TABLE ambulance_telemetry_locations (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    fleet_id UUID NOT NULL,
    location GEOMETRY(Point, 4326) NOT NULL,
    latitude NUMERIC(10, 7) NOT NULL,
    longitude NUMERIC(10, 7) NOT NULL,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_telemetry_fleet FOREIGN KEY (fleet_id) REFERENCES ambulance_fleets (id) ON DELETE CASCADE
);

CREATE TABLE ambulance_requests (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    request_code VARCHAR(64) NOT NULL,
    patient_id UUID NOT NULL,
    assigned_fleet_id UUID,
    pickup_address TEXT NOT NULL,
    pickup_latitude NUMERIC(10, 7) NOT NULL,
    pickup_longitude NUMERIC(10, 7) NOT NULL,
    pickup_geom GEOMETRY(Point, 4326),
    destination_hospital_name VARCHAR(255),
    destination_latitude NUMERIC(10, 7),
    destination_longitude NUMERIC(10, 7),
    destination_geom GEOMETRY(Point, 4326),
    status ambulance_request_status_enum NOT NULL DEFAULT 'SEARCHING_FLEET',
    estimated_distance_km NUMERIC(8, 2),
    total_fare NUMERIC(12, 2) NOT NULL DEFAULT 0.00 CHECK (total_fare >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ambulance_request_code UNIQUE (request_code),
    CONSTRAINT fk_requests_patient FOREIGN KEY (patient_id) REFERENCES users (id),
    CONSTRAINT fk_requests_fleet FOREIGN KEY (assigned_fleet_id) REFERENCES ambulance_fleets (id)
);

CREATE TABLE payments (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    order_id VARCHAR(128) NOT NULL,
    booking_id UUID,
    consultation_id UUID,
    ambulance_request_id UUID,
    gross_amount NUMERIC(12, 2) NOT NULL,
    currency VARCHAR(8) NOT NULL DEFAULT 'IDR',
    payment_type VARCHAR(64),
    transaction_status payment_gateway_status_enum NOT NULL DEFAULT 'PENDING',
    payment_token VARCHAR(255),
    redirect_url TEXT,
    settlement_time TIMESTAMPTZ,
    expiry_time TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_payments_order UNIQUE (order_id),
    CONSTRAINT fk_payments_booking FOREIGN KEY (booking_id) REFERENCES home_care_bookings (id),
    CONSTRAINT fk_payments_consultation FOREIGN KEY (consultation_id) REFERENCES consultations (id),
    CONSTRAINT fk_payments_ambulance FOREIGN KEY (ambulance_request_id) REFERENCES ambulance_requests (id),
    CONSTRAINT chk_payments_single_target CHECK (
        (booking_id IS NOT NULL)::int +
        (consultation_id IS NOT NULL)::int +
        (ambulance_request_id IS NOT NULL)::int = 1
    )
);

CREATE TABLE payment_webhook_events (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    order_id VARCHAR(128) NOT NULL,
    transaction_status VARCHAR(64) NOT NULL,
    payload_hash VARCHAR(128) NOT NULL,
    raw_payload JSONB NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_webhook_order_status UNIQUE (order_id, transaction_status)
);

CREATE TABLE financial_ledger_entries (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    payment_id UUID,
    order_id VARCHAR(50) NOT NULL,
    entry_type ledger_entry_type_enum NOT NULL,
    amount NUMERIC(12, 2) NOT NULL,
    balance_after NUMERIC(12, 2) NOT NULL,
    reason_code VARCHAR(50) NOT NULL,
    description TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_ledger_payment FOREIGN KEY (payment_id) REFERENCES payments (id) ON DELETE SET NULL
);

CREATE TABLE home_care_action_summaries (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    booking_id UUID NOT NULL,
    healthcare_provider_id UUID NOT NULL,
    blood_pressure VARCHAR(20) NOT NULL,
    heart_rate_bpm SMALLINT NOT NULL CHECK (heart_rate_bpm > 0 AND heart_rate_bpm <= 300),
    temperature_celsius NUMERIC(4, 1) NOT NULL CHECK (temperature_celsius >= 30.0 AND temperature_celsius <= 45.0),
    oxygen_saturation SMALLINT CHECK (oxygen_saturation IS NULL OR (oxygen_saturation >= 0 AND oxygen_saturation <= 100)),
    clinical_notes TEXT NOT NULL,
    recommendations TEXT,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_action_summaries_booking FOREIGN KEY (booking_id) REFERENCES home_care_bookings (id) ON DELETE CASCADE,
    CONSTRAINT fk_action_summaries_provider FOREIGN KEY (healthcare_provider_id) REFERENCES healthcare_providers (id)
);

CREATE UNIQUE INDEX idx_action_summaries_booking ON home_care_action_summaries (booking_id);

CREATE TABLE doctor_schedules (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    doctor_id UUID NOT NULL,
    day_of_week SMALLINT NOT NULL CHECK (day_of_week BETWEEN 0 AND 6),
    start_time TIME NOT NULL,
    end_time TIME NOT NULL CHECK (end_time > start_time),
    max_quota SMALLINT NOT NULL DEFAULT 10 CHECK (max_quota > 0),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_doctor_schedule_window UNIQUE (doctor_id, day_of_week, start_time),
    CONSTRAINT fk_doctor_schedules_doctor FOREIGN KEY (doctor_id) REFERENCES healthcare_providers (id) ON DELETE CASCADE
);

CREATE TABLE ambulance_coverage_areas (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    area_code VARCHAR(30) NOT NULL,
    area_name VARCHAR(100) NOT NULL,
    boundary GEOMETRY(Polygon, 4326) NOT NULL,
    base_fare NUMERIC(12, 2) NOT NULL CHECK (base_fare >= 0),
    per_km_fare NUMERIC(12, 2) NOT NULL CHECK (per_km_fare >= 0),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ambulance_coverage_code UNIQUE (area_code)
);

CREATE TABLE uploaded_files (
    id UUID PRIMARY KEY,
    uploader_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    stored_filename VARCHAR(64) NOT NULL,
    mime_type VARCHAR(64) NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0),
    purpose VARCHAR(30) NOT NULL DEFAULT 'GENERAL',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_uploaded_files_filename UNIQUE (stored_filename)
);

CREATE INDEX idx_uploaded_files_uploader ON uploaded_files (uploader_id);
CREATE UNIQUE INDEX uq_payments_active_booking ON payments (booking_id) WHERE booking_id IS NOT NULL AND transaction_status IN ('PENDING', 'SETTLEMENT', 'CAPTURE');
CREATE UNIQUE INDEX uq_payments_active_consultation ON payments (consultation_id) WHERE consultation_id IS NOT NULL AND transaction_status IN ('PENDING', 'SETTLEMENT', 'CAPTURE');
CREATE UNIQUE INDEX uq_payments_active_ambulance ON payments (ambulance_request_id) WHERE ambulance_request_id IS NOT NULL AND transaction_status IN ('PENDING', 'SETTLEMENT', 'CAPTURE');
CREATE UNIQUE INDEX uq_financial_ledger_settlement_credit ON financial_ledger_entries (payment_id) WHERE payment_id IS NOT NULL AND entry_type = 'CREDIT' AND reason_code IN ('PAYMENT_SETTLEMENT', 'LATE_SETTLEMENT_OVERLAP_REFUND');
CREATE UNIQUE INDEX uq_ambulance_active_patient ON ambulance_requests (patient_id) WHERE status IN ('SEARCHING_FLEET', 'FLEET_ASSIGNED', 'EN_ROUTE_PICKUP', 'ON_SCENE', 'EN_ROUTE_HOSPITAL');

CREATE INDEX idx_provider_services_service ON provider_services (service_id);
CREATE INDEX idx_consultation_messages_sender ON consultation_messages (sender_id);
CREATE INDEX idx_ambulance_requests_patient ON ambulance_requests (patient_id);
CREATE INDEX idx_ambulance_requests_fleet ON ambulance_requests (assigned_fleet_id);
CREATE INDEX idx_payments_booking ON payments (booking_id);
CREATE INDEX idx_payments_consultation ON payments (consultation_id);
CREATE INDEX idx_payments_ambulance_request ON payments (ambulance_request_id);
CREATE INDEX idx_financial_ledger_payment ON financial_ledger_entries (payment_id);
CREATE INDEX idx_action_summaries_provider ON home_care_action_summaries (healthcare_provider_id);
CREATE INDEX idx_doctor_schedules_doctor ON doctor_schedules (doctor_id, is_active, day_of_week);
CREATE INDEX idx_ambulance_coverage_boundary ON ambulance_coverage_areas USING GIST (boundary);

CREATE INDEX idx_bookings_patient ON home_care_bookings (patient_id);
CREATE INDEX idx_bookings_provider ON home_care_bookings (healthcare_provider_id);
CREATE INDEX idx_bookings_service ON home_care_bookings (service_id);
CREATE INDEX idx_bookings_status ON home_care_bookings (status);
CREATE INDEX idx_consultations_patient ON consultations (patient_id);
CREATE INDEX idx_consultations_doctor ON consultations (doctor_id);
CREATE INDEX idx_consultations_status ON consultations (status);
CREATE INDEX idx_consultation_messages_lookup ON consultation_messages (consultation_id, sent_at ASC);
CREATE INDEX idx_ambulance_fleets_status ON ambulance_fleets (operational_status, is_active);
CREATE INDEX idx_ambulance_fleets_spatial ON ambulance_fleets USING GIST (current_location);
CREATE INDEX idx_telemetry_fleet_time ON ambulance_telemetry_locations (fleet_id, recorded_at DESC);
CREATE INDEX idx_telemetry_spatial ON ambulance_telemetry_locations USING GIST (location);
CREATE INDEX idx_ambulance_requests_status ON ambulance_requests (status);
CREATE INDEX idx_payments_lookup ON payments (order_id, transaction_status);
CREATE INDEX idx_ledger_order ON financial_ledger_entries (order_id);

CREATE OR REPLACE FUNCTION update_timestamp_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_users_updated_at
BEFORE UPDATE ON users
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_user_profiles_updated_at
BEFORE UPDATE ON user_profiles
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_healthcare_providers_updated_at
BEFORE UPDATE ON healthcare_providers
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_service_catalogs_updated_at
BEFORE UPDATE ON service_catalogs
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_home_care_bookings_updated_at
BEFORE UPDATE ON home_care_bookings
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_consultations_updated_at
BEFORE UPDATE ON consultations
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_ambulance_fleets_updated_at
BEFORE UPDATE ON ambulance_fleets
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_ambulance_requests_updated_at
BEFORE UPDATE ON ambulance_requests
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_payments_updated_at
BEFORE UPDATE ON payments
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_home_care_action_summaries_updated_at
BEFORE UPDATE ON home_care_action_summaries
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_doctor_schedules_updated_at
BEFORE UPDATE ON doctor_schedules
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_ambulance_coverage_areas_updated_at
BEFORE UPDATE ON ambulance_coverage_areas
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();
```
