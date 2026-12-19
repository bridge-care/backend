# ADR-008: Spesifikasi Spec-First OpenAPI 3.1 dan Penjadwal Redis ZSET 1 Detik

**Tanggal:** 2026-12-19  
**Status:** Diterima

## Konteks

Dua keterbatasan operasional muncul seiring pertumbuhan modul backend Bridge Care. Pertama, generator dokumentasi otomatis swaggo memaksa penulisan komentar anotasi di kode sumber Go dan hanya menghasilkan OpenAPI 2.0 yang tidak kompatibel penuh dengan generator tipe TypeScript modern pada frontend serta aturan larangan komentar dalam kode sumber proyek. Kedua, mekanisme pemindaian batas durasi telekonsultasi memakai kueri SQL penuh setiap 30 detik menimbulkan pergeseran hingga puluhan detik saat memutus sesi 30 menit dan membebani basis data utama tanpa perlu.

## Alternatif

1. Mempertahankan komentar anotasi swaggo dengan penyajian `/swagger/*` selalu aktif, serta menurunkan interval SQL polling ke 1 detik: tetap mencemari kode sumber Go dengan komentar anotasi dan membanjiri PostgreSQL dengan kueri setiap detik.
2. Menyusun kontrak tunggal Spec-First OpenAPI 3.1 dengan saklar konfigurasi `SWAGGER_ENABLED` dan memindahkan pengatur waktu telekonsultasi ke Redis Sorted Set berinterval 1 detik dengan rekonsiliasi basis data setiap 60 detik (terpilih).

## Keputusan

Menetapkan dua standar arsitektur operasional berikut pada repositori backend:

1. Berkas tunggal `docs/openapi/openapi.yaml` berformat OpenAPI 3.1.0 menjadi sumber kebenaran kontrak API yang divalidasi memakai `@redocly/cli lint`. Rute `/swagger/*` dikendalikan oleh variabel lingkungan `SWAGGER_ENABLED` yang bernilai default `false` ketika `APP_ENV=production` sehingga mengembalikan HTTP `404`.
2. Hub WebSocket telekonsultasi menuliskan tenggat peringatan 29 menit dan terminasi 30 menit ke Redis ZSET (`consultation:schedule:warnings` dan `consultation:schedule:terminations`) segera setelah aktivasi `ACTIVE`. Proses `cmd/worker` menjalankan loop Lua ZSET setiap 1 detik untuk melepaskan event tepat waktu serta loop rekonsiliasi setiap 60 detik guna pemulihan pasca mulai ulang Redis, penandaan transaksi `PENDING` kedaluwarsa, dan penegakan SLA ruang tunggu 10 menit.

## Konsekuensi

Kode sumber Go bersih dari komentar anotasi dokumentasi dan tim frontend dapat langsung menurunkan tipe klien dari satu berkas OpenAPI 3.1 yang tervalidasi. Penutupan sesi WebSocket dan sinyal peringatan berpresisi detik dengan beban kueri basis data yang minimal, sementara ketahanan terhadap hilangnya memori Redis dijaga oleh tugas sinkronisasi rekonsiliasi periodik setiap 60 detik.

## Status Implementasi

Saklar `SWAGGER_ENABLED` dan rute OpenAPI 3.1 aktif di `internal/platform/config/config.go` serta `cmd/api/main.go`. Spesifikasi kontrak lengkap berada di `docs/openapi/openapi.yaml`, sedangkan penjadwal ZSET 1 detik dan rekonsiliasi 60 detik berjalan melalui `internal/worker/scheduler.go`, `internal/worker/reconciler.go`, dan `cmd/worker/main.go`.
