# ADR-001: Isolasi Domain Modular Monolith

**Tanggal:** 2026-10-10  
**Status:** Diterima

## Konteks

Layanan backend Bridge Care mencakup beberapa domain bisnis yang saling berkaitan erat seperti autentikasi, pemesanan layanan, telekonsultasi, pengiriman ambulans, dan pembayaran. Pemecahan langsung menjadi layanan mikro sejak awal menambah latensi jaringan antarlayanan, kompleksitas transaksi terdistribusi, serta beban pengelolaan operasional, sementara struktur kode datar tanpa batas modul berisiko memicu ketergantungan silang yang sulit dipelihara.

## Alternatif

1. Arsitektur microservices sejak tahap awal: mengisolasi proses dan basis data per domain, tetapi memaksa komunikasi lewat jaringan dan koordinasi transaksi terdistribusi untuk alur lintas domain seperti pembayaran dan pemesanan.
2. Struktur paket datar tanpa pemisahan batas domain: mudah dibuat pada tahap awal, tetapi rentan menimbulkan dependensi siklik antarmodul dan mengaburkan kepemilikan data.
3. Arsitektur modular monolith dengan isolasi paket domain di dalam satu layanan Go (terpilih).

## Keputusan

Mengorganisasi kode Go dalam pola modular monolith di bawah direktori `internal/domain/` dengan memisahkan setiap domain bisnis ke paket mandiri (`ambulance`, `auth`, `booking`, `consultation`, dan `payment`), sedangkan utilitas lintas domain ditempatkan pada `internal/platform/`. Ketergantungan siklik antarmodul dilarang dan interaksi antardomain dilakukan melalui kontrak antarmuka Go yang eksplisit.

## Konsekuensi

Layanan tetap dapat menjalankan transaksi PostgreSQL secara atomik lintas tabel dalam satu proses tanpa latensi RPC, sementara batas tanggung jawab bisnis tiap paket tetap terjaga. Sebagai konsekuensi, disiplin pemisahan antarmuka antarmodul wajib dijaga saat peninjauan kode agar paket domain tidak saling mengimpor struktur internal secara langsung.

## Status Implementasi

Terimplementasi pada `internal/domain/` (`ambulance`, `auth`, `booking`, `consultation`, dan `payment`), lapisan infrastruktur bersama pada `internal/platform/` (`audit`, `authz`, `config`, `database`, `logger`, `middleware`, `notification`, `realtime`, `redis`, `response`, dan `storage`), serta paket pendukung pengujian pada `internal/e2e/` dan `internal/testutil/`.
