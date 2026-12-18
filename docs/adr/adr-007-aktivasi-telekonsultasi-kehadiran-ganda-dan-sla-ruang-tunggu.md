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

Status `PAID_WAITING_DOCTOR`, kolom `actual_started_at`, sinyal `SESSION_WARNING` pada menit ke-29, pemutusan sesi `SESSION_TERMINATED` dengan `websocket.CloseNormalClosure` (kode 1000) pada menit ke-30, serta mutasi status `EXPIRED` setelah 10 menit sudah tersedia pada `migrations/000001_init_extensions_and_types.up.sql`, `migrations/000003_create_bookings_and_consultations.up.sql`, `internal/domain/consultation/websocket.go`, dan `cmd/worker/main.go` (`reconcileWaitingRoomSLA` baris 76-90 dan `reconcileEndedConsultations` baris 92-155). Kesenjangan teridentifikasi: fungsi `reconcileWaitingRoomSLA` di `cmd/worker/main.go` saat ini baru memutasi status `consultations` menjadi `EXPIRED`, belum otomatis mengubah status pembayaran terkait menjadi `REQUIRES_REFUND`.
