# ADR-002: Pemisahan Binary API Server dan Background Worker

**Tanggal:** 2026-10-10  
**Status:** Diterima

## Konteks

Backend perlu melayani permintaan HTTP/WebSocket pengguna dengan latensi rendah sekaligus menjalankan tugas rekonsiliasi berkala di latar belakang seperti pemindaian batas waktu reservasi, batas waktu ruang tunggu telekonsultasi, dan pemutusan sesi aktif pada menit ke-30. Menjalankan loop pekerja latar belakang di dalam proses API server berisiko mengganggu responsivitas API serta menyulitkan pengaturan jumlah replika secara terpisah.

## Alternatif

1. Menjalankan pekerjaan latar belakang sebagai goroutine di dalam proses server API: menyederhanakan deployment tunggal, tetapi menggandakan eksekusi ticker saat kontainer API diskalakan ke beberapa replika dan mencampur penggunaan sumber daya CPU/memori.
2. Memisahkan binary backend dari satu basis kode menjadi entrypoint server API dan entrypoint worker independen (terpilih).

## Keputusan

Mengompilasi dua binary proses runtime utama dari satu basis kode yang sama: `cmd/api/main.go` sebagai server HTTP/WebSocket dengan router `github.com/go-chi/chi/v5`, serta `cmd/worker/main.go` sebagai proses pekerja latar belakang untuk pemindaian timer sesi dan rekonsiliasi status transaksi.

## Konsekuensi

Kontainer server API dan pekerja latar belakang dapat dijalankan, dipantau, dan diskalakan secara independen melalui orkestrasi Docker Compose sambil tetap berbagi paket domain dan repositori yang sama. Sebagai konsekuensi, setiap penambahan entri pekerja atau perubahan kontrak skema menuntut pembangunan ulang kedua binary dalam proses rilis.

## Status Implementasi

Terimplementasi pada `cmd/api/main.go` dan `cmd/worker/main.go` dengan target kompilasi terpisah pada `Dockerfile` baris 29-30. Catatan perkembangan terkini: repositori kini juga menyertakan binary CLI ketiga pada `cmd/seed/` (`Dockerfile` baris 31) khusus pengisian data awal transaksional, sementara proses runtime layanan tetap terpisah antara `api` dan `worker`.
