# ADR-009: Evolusi ke Microservices

**Tanggal:** 2026-12-31  
**Status:** Diterima, menggantikan [ADR-001](adr-001-isolasi-domain-modular-monolith.md)

## Konteks

Backend v0.1.0 berjalan sebagai modular monolith. Batas paket domain sudah ada, tetapi data belum terpisah: webhook pembayaran mengubah pembayaran, pesanan, dan ledger dalam satu transaksi, modul admin membaca tabel semua domain, dan tabel pembayaran memiliki foreign key ke tiga tabel pesanan.

Proyek ini ditujukan untuk pembelajaran dan portofolio. Pemisahan layanan dipilih untuk mempelajari dan menunjukkan kepemilikan data, saga, dan operasi sistem terdistribusi.

## Alternatif

1. Mempertahankan modular monolith: paling sederhana dioperasikan, tetapi tidak memenuhi tujuan pembelajaran.
2. Mengeluarkan layanan satu per satu dengan sinkronisasi dua arah: layanan pertama cepat terlihat, tetapi monolith dan layanan baru menulis data yang sama selama peralihan.
3. Menulis ulang semua layanan sekaligus: struktur akhir langsung tercapai, tetapi sistem tidak dapat dijalankan sampai semuanya selesai.
4. Memisahkan data dan logika di dalam monolith lebih dahulu, lalu memberi tiap modul proses sendiri (terpilih).

## Keputusan

1. Backend dibagi menjadi tujuh layanan: identity, booking, consultation, ambulance, payment, notification, dan reporting. Kodenya tetap dalam satu repositori dan satu Go module.
2. Setiap layanan memiliki database, role, dan migrasi sendiri pada satu server PostgreSQL. Akses ke tabel milik layanan lain dilarang.
3. Data lintas layanan disalin lewat event NATS JetStream. gRPC hanya dipakai saat layanan pesanan meminta transaksi pembayaran.
4. Event ditulis ke tabel `outbox` dalam transaksi yang sama dengan perubahan datanya. Satu relay aktif mengirimkannya, dijaga advisory lock PostgreSQL.
5. Penerima mencatat ID event di tabel `inbox` dalam transaksi yang sama dengan perubahannya, sehingga event yang terkirim ulang tidak diproses dua kali.
6. Event yang gagal diproses 10 kali dicatat di tabel `dead_events`. Bila broker tidak tersambung, event menunggu di `outbox` tanpa mengurangi jatah percobaan.
7. Subjek event berformat `bridgecare.<layanan>.<event>.v1`. Data medis dilarang masuk event. Event identity disimpan paling lama 7 hari, sedangkan event lain 30 hari.
8. Bila alamat NATS kosong, relay meneruskan event langsung ke penerima dalam proses yang sama. Dengan cara ini monolith tetap berjalan selama peralihan.
9. Konteks trace OpenTelemetry ikut disimpan bersama event, sehingga satu alur dapat ditelusuri lintas layanan.

## Konsekuensi

- Pembayaran lunas dan konfirmasi pesanan tidak lagi terjadi dalam satu transaksi. Ada jeda singkat, dan kegagalan konfirmasi ditangani lewat refund.
- Salinan data dapat tertinggal dari pemiliknya. Penerima membandingkan versi event agar data lama tidak menimpa data baru.
- Urutan event tidak dijamin ketika terjadi percobaan ulang, sehingga penerima tidak boleh bergantung pada urutan kedatangan.
- Operasi bertambah: broker, tujuh proses, tujuh database, dan pelacakan terdistribusi.
- PostgreSQL, Redis, dan NATS masing-masing tetap satu server dan menjadi titik gagal bersama. Risiko ini diterima untuk lingkungan lokal.

## Status Implementasi

Fondasi event berada di `internal/platform/events/`, pelacakan di `internal/platform/tracing/`, dan tabelnya pada migrasi `000011_create_event_tables`. Domain belum memakai fondasi ini, dan API masih berjalan sebagai monolith.
