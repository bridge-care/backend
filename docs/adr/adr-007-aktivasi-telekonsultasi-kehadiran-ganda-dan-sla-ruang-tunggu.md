# ADR-007: Aktivasi Sesi Telekonsultasi Berbasis Kehadiran Ganda dan SLA Ruang Tunggu

**Tanggal:** 2026-10-16  
**Status:** Diterima

## Konteks

Memulai hitung mundur durasi sesi telekonsultasi 30 menit saat pasien baru masuk sendirian akan memotong hak waktu konsultasi pasien ketika dokter terlambat bergabung dan memicu sengketa pengembalian dana. Sebaliknya, membiarkan status ruang tunggu tanpa batas waktu berisiko menahan transaksi pasien secara permanen.

## Alternatif

1. Menghitung durasi 30 menit sejak pasien membuka koneksi ruang konsultasi: mengorbankan durasi konsultasi pasien saat dokter terlambat masuk.
2. Menunggu kehadiran dokter tanpa batas waktu otomatis: membiarkan sesi menggantung tanpa kepastian status maupun pemicu pengembalian dana.
3. Aktivasi berbasis kehadiran ganda disertai batas toleransi ruang tunggu 10 menit oleh pekerja latar belakang (terpilih).

## Keputusan

Menetapkan siklus hidup ruang tunggu dan sesi telekonsultasi sebagai berikut:

1. Sesi diawali pada status `PAID_WAITING_DOCTOR` ketika pasien memasuki ruang telekonsultasi lebih dahulu.
2. Kolom `actual_started_at = NOW()` dan perubahan ke status `ACTIVE` baru dicatat ketika dokter dan pasien sama-sama terhubung aktif di ruangan WebSocket, menandai dimulainya hitungan durasi 1.800 detik (30 menit).
3. Pekerja latar belakang memantau batas toleransi tunggu dokter selama 10 menit; jika dokter tidak hadir melewati batas waktu tersebut, status sesi diubah menjadi `EXPIRED` dengan mekanisme kompensasi pengembalian dana `REQUIRES_REFUND`.
4. Durasi 1.800 detik dipantau terus-menerus berdasarkan `actual_started_at`, mengirim sinyal `SESSION_WARNING` pada sisa 60 detik, dan memutus koneksi dengan sinyal `SESSION_TERMINATED` serta frame penutup normal RFC 6455 kode 1000 saat batas waktu 30 menit tercapai.

## Konsekuensi

State machine konsultasi antara dokter dan pasien tersinkronisasi, pasien memperoleh waktu interaksi medis utuh selama 30 menit, dan ketidakhadiran dokter memiliki batas SLA yang tegas. Penerapan ini membutuhkan koordinasi keandalan WebSocket gateway serta penjadwalan periodik pekerja latar belakang.

## Status Implementasi

Seluruh alur telah aktif dan terintegrasi pada modul produksi maupun worker latar belakang:

1. Aktivasi kehadiran ganda pasien serta dokter menuju status `ACTIVE`, penulisan `actual_started_at`, serta pendaftaran batas waktu 1.740 detik dan 1.800 detik ke Redis Sorted Set tersedia pada `internal/domain/consultation/service.go`, `internal/domain/consultation/repository.go`, dan `internal/domain/consultation/websocket.go`.
2. Penjadwal Redis ZSET berinterval 1 detik pada `internal/worker/scheduler.go` menerbitkan `SESSION_WARNING` tepat satu kali melalui kunci penjaga `SET NX` dan memutuskan sesi pada batas durasi menjadi `CONSULTATION_ENDED` disertai sinyal `SESSION_TERMINATED` dan penutupan WebSocket RFC 6455 kode `1000`.
3. Rekonsiliasi periodik 60 detik pada `internal/worker/reconciler.go` memulihkan sesi aktif ke ZSET pasca mulai ulang Redis dan mengubah sesi `PAID_WAITING_DOCTOR` yang melewati batas tunggu 10 menit menjadi `REQUIRES_REFUND` disertai pencatatan entri buku besar `CREDIT` berantai (`WAITING_ROOM_SLA_TIMEOUT`) di bawah penguncian penasihat PostgreSQL.
