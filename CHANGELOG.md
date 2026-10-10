# Catatan Perubahan Backend (Changelog)

Seluruh perubahan relevan pada repositori Backend Bridge Care didokumentasikan di berkas ini.

## [Unreleased]

### Ditambahkan
- Inisialisasi struktur dokumentasi teknis domain basis data dan kontrak antarmuka API (`docs/database/ERD.md`, `docs/api/STANDARDIZATION.md`, `docs/api/contracts/`).
- Spesifikasi kontrak endpoint untuk autentikasi, reservasi, telekonsultasi, logistik ambulans, webhook Midtrans, dan audit ledger.
- Skema PostgreSQL 16 lengkap dengan constraint `chk_payments_single_target`, `exclude_provider_overlapping_confirmed_bookings`, dan tabel `ambulance_telemetry_locations`.
- Standarisasi UUID global dan peniadaan kolom ID pada tabel pivoting `provider_services` berbasis Composite Primary Key.
- Master tabel `service_catalogs` untuk katalog tindakan medis home care.
- Berkas panduan operasional agen pada `.agents/AGENTS.md`.
