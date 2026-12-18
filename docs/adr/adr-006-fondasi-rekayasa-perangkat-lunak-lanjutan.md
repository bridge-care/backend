# ADR-006: Fondasi Rekayasa Perangkat Lunak Lanjutan

**Tanggal:** 2026-10-15  
**Status:** Diterima

## Konteks

Modul klinis dan operasional pada Bridge Care memerlukan kontrol akses terperinci, penelusuran log permintaan lintas layanan, jejak audit aktivitas yang dapat dibaca pada tingkat bisnis, pengiriman notifikasi multi-kanal, unggahan dokumen kredensial tenaga medis yang terlindungi, serta dokumentasi OpenAPI yang dapat diakses langsung dari layanan backend.

## Alternatif

1. Menangani validasi peran, logging, dan penyimpanan berkas secara ad-hoc di dalam masing-masing handler domain: mempercepat penulisan awal per fitur, tetapi menduplikasi logika otorisasi dan menyulitkan penelusuran insiden lintas modul.
2. Membangun paket fondasi bersama di bawah `internal/platform/` sebelum modul bisnis klinis dikembangkan (terpilih).

## Keputusan

Menerapkan enam komponen fondasi terpusat pada layanan backend:

1. Otorisasi ganda: RBAC berbasis izin eksplisit dan ABAC berbasis kepemilikan data serta status verifikasi tenaga kesehatan.
2. Pencatatan log terstruktur JSON memakai `log/slog` yang menyertakan korelasi `X-Request-ID`.
3. Jejak audit naratif tingkat bisnis pada tabel `audit_logs`.
4. Infrastruktur notifikasi terpadu untuk pengiriman FCM Push dan email transaksional melalui SMTP.
5. Penyimpanan berkas lokal pada volume Docker disertai validasi MIME magic bytes.
6. Penyajian dokumentasi OpenAPI Swagger memakai `http-swagger` pada rute `/swagger/*`.

## Konsekuensi

Seluruh domain bisnis memakai mekanisme kontrol akses, korelasi log, audit, notifikasi, dan validasi berkas yang seragam tanpa pengulangan kode. Sebagai konsekuensi, perubahan konfigurasi pada komponen `internal/platform/` berdampak ke banyak domain sekaligus sehingga penyesuaiannya harus diuji lintas paket.

## Status Implementasi

Seluruh modul platform aktif pada `internal/platform/authz/`, `internal/platform/logger/`, `internal/platform/middleware/`, `internal/platform/audit/`, `internal/platform/notification/`, dan `internal/platform/storage/`, serta penyajian Swagger di `cmd/api/main.go` baris 186-192. Catatan konfigurasi email: `internal/platform/config/config.go` baris 69-74 dan `cmd/api/main.go` baris 98-103 memakai parameter `SMTP_HOST` dan `SMTP_PORT` yang generik sehingga dapat mengarah ke server SMTP produksi maupun Mailpit di lingkungan lokal.
