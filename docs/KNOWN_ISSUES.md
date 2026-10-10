# Masalah Diketahui & Catatan Backend (Known Issues)

## ISSUE-B01: Ketergantungan Ekstensi btree_gist pada PostgreSQL 16
- **Deskripsi:** Constraint `exclude_provider_overlapping_confirmed_bookings` membutuhkan ekstensi `btree_gist` yang harus diaktifkan oleh superuser saat bootstrap container.
- **Status Resolusi:** Skrip DDL awal PostgreSQL telah menyertakan instruksi `CREATE EXTENSION IF NOT EXISTS "btree_gist";` sebelum pembuatan tabel.

## ISSUE-B02: Ketiadaan Modul Pembatalan Otomatis Transaksi Menunggu
- **Deskripsi:** Jika webhook Midtrans tidak pernah tiba dan soft-lock Redis kedaluwarsa, status pesanan di basis data tetap berada di `PENDING_PAYMENT`.
- **Status Resolusi:** Background worker terjadwal dikonfigurasi untuk mengeksekusi kueri pembersihan baris `expiry_time < CURRENT_TIMESTAMP` menjadi status `EXPIRED` setiap interval 60 detik.

## ISSUE-B03: Mutasi Telemetri vs Kunci Alokasi Armada
- **Deskripsi:** Query `SELECT ... FOR UPDATE SKIP LOCKED` pada armada ambulans dapat terlewati jika pengemudi mengirim koordinat GPS pada waktu bersamaan.
- **Status Resolusi:** Tabel `ambulance_telemetry_locations` memisahkan entri telemetri dari data armada utama.
