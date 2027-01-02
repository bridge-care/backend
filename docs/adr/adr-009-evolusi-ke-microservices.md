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
4. Event ditulis ke tabel `outbox` dalam transaksi yang sama dengan perubahan datanya. Panggil `Append` setelah semua perubahan pada agregat selesai. Kunci transaksi per agregat memastikan `seq` mengikuti urutan commit. Transaksi yang menyentuh beberapa agregat harus mengambil kunci agregat dalam urutan tetap untuk mencegah deadlock. Saat pindah ke database per layanan, lanjutkan sequence `outbox` dari nilai lama, jangan mulai lagi dari 1. Satu relay aktif mengirimkan event, dijaga advisory lock PostgreSQL.
5. Penerima mencatat ID event di tabel `inbox` dalam transaksi yang sama dengan perubahannya, sehingga event yang terkirim ulang tidak diproses dua kali.
6. Jika pemrosesan gagal 10 kali, penerima mencatat event di `dead_events` dan `inbox` dalam satu transaksi. Untuk memproses ulang, operator harus menghapus kedua baris untuk pasangan `consumer` dan `event_id` dalam satu transaksi sebelum menjalankan perintah `republish`. Relay tetap mencoba menerbitkan event yang gagal dikirim. Saat koneksi broker putus, relay tidak menambah jumlah percobaan.
7. Subjek event berformat `bridgecare.<layanan>.<event>.v1`. Data medis dilarang masuk event. Batas 7 hari sejak `occurred_at` berlaku untuk data kontak di penyimpanan event. Tabel salinan menyimpan keadaan kontak yang dipakai dalam operasi domain.
8. Hanya `cmd/api` yang boleh memakai relay lokal bila `NATS_URL` kosong. Binary layanan memerlukan NATS JetStream. Monolith dan layanan terpisah tidak boleh memakai broker yang sama: nama durable sengaja dipertahankan, sehingga kedua proses akan berebut pesan dan dapat mengakuinya sebelum data masuk ke database yang dituju.
9. Konteks trace OpenTelemetry ikut disimpan bersama event, sehingga satu alur dapat ditelusuri lintas layanan.
10. Identity menandatangani token akses dan refresh dengan satu kunci Ed25519 (`EdDSA`) dan memverifikasinya dengan kunci publik lokal, baik di monolith maupun binary mandiri. Layanan lain memverifikasi token lewat `GET /.well-known/jwks.json` tanpa memiliki kunci privat. Token HS256 lama tidak diterima.
11. Identity menerbitkan `identity.user_changed`, `identity.provider_changed`, dan `identity.file_uploaded` dari transaksi perubahan sumber. Payload berisi keadaan terakhir untuk baris tersebut. Payload tidak memuat profil pasien, alamat, data medis, nomor SIP, atau URL dokumen.
12. Konsumen mengisi `booking_users`, `booking_providers`, `consultation_users`, `consultation_providers`, `consultation_files`, dan `ambulance_users`. Versi event harus lebih tinggi dari versi di salinan. Migrasi `000012` mengisi salinan memakai batas sequence `outbox` saat tabel sumber dikunci, atau 0 jika sequence belum pernah dipakai. Verifikasi nakes dan metrik admin masih membaca tabel asal sampai rute admin dipisah menurut pemilik data dan reporting memakai proyeksi. FK lama tetap berlaku sampai FK lintas layanan dilepas.

13. Payment mencatat uang masuk dalam ledger dan menerbitkan `payment.settled`, `payment.closed`, atau `payment.refunded` dari transaksi pembayaran. Booking, consultation, dan ambulance menerbitkan satu snapshot `order_changed` per perubahan status. Snapshot ini menggantikan `order.confirmed` dan `order.refund_required` agar payment dan reporting dapat membaca status dari proyeksi tanpa mengakses tabel pesanan.
14. Refund manual menunggu `REQUIRES_REFUND` muncul di `payment_orders`. Booking yang bertabrakan saat konfirmasi tetap memiliki kredit pembayaran, lalu beralih ke `REQUIRES_REFUND`. Penagihan ambulans disimpan saat tiba di rumah sakit dan API menerbitkan ulang bila percobaan awal gagal. Worker hanya menulis outbox, termasuk pengiriman ulang settlement bila balasan belum tiba.

15. Salinan `order_changed` menyertakan `paid_at` sebagai bukti settlement telah diterapkan. Worker mengirim ulang `SETTLEMENT` atau `CAPTURE` jika bukti itu belum ada. Jeda mulai dari 2 menit, berlipat dua hingga 24 jam, dan setiap pengiriman ulang dicatat sebagai galat. Settlement ambulans yang masih dalam perjalanan tetap ditolak sampai statusnya memungkinkan. Setelah settlement diterapkan, percobaan tagihan ambulans dihentikan. Pada migrasi, booking `CONFIRMED` yang dibatalkan oleh kode lama sudah menjadi `REQUIRES_REFUND`, bukan `CANCELLED`. Konsultasi hanya bisa dibatalkan saat `PENDING_PAYMENT`, dan ambulans tidak bisa dibatalkan dari `ARRIVED_HOSPITAL` atau `COMPLETED`. Status `CANCELLED` saja tidak membuktikan bahwa settlement telah diterapkan.
16. Tagihan Snap berlaku 15 menit untuk booking dan konsultasi, serta 24 jam untuk ambulans. Waktu awal dan durasi dikirim melalui [objek expiry Snap](https://docs.midtrans.com/reference/json-objects#expiry-object). Penerbitan ulang tagihan ambulans setelah 24 jam tidak didukung.

### Retensi dan pemulihan

- Stream identity menyimpan event selama 3 hari; stream lain 30 hari. Relay menghapus event identity dari `outbox` setelah 3 hari sejak `occurred_at`, termasuk yang belum terkirim, dan mencatat jumlah event kedaluwarsa yang belum terkirim. Event lain dihapus dari `outbox` setelah 30 hari sejak `published_at`.
- Di `dead_events`, event identity dihapus setelah 6 hari sejak `occurred_at`, sebagai jarak sebelum batas 7 hari; event lain setelah 30 hari sejak `failed_at`. `inbox` hanya menyimpan penanda deduplikasi selama 60 hari sejak `processed_at`, tanpa payload. Penanda dipertahankan lebih lama bila event-nya masih menunggu di `outbox`.
- Pemulihan menggunakan perintah `republish` agar pengiriman ulang dilakukan setelah penyebab kegagalan diperbaiki dan tidak bergantung pada riwayat stream. Event identity yang sudah kedaluwarsa tidak dikirim ulang; bila perlu sinkronisasi, buat event baru dari data terkini di identity.

## Konsekuensi

- Pembayaran lunas dan konfirmasi pesanan tidak lagi terjadi dalam satu transaksi. Ada jeda singkat, dan kegagalan konfirmasi ditangani lewat refund.
- Salinan data dapat tertinggal dari pemiliknya. Penerima membandingkan versi event agar data lama tidak menimpa data baru. Booking dan konsultasi dapat terlambat melihat pencabutan verifikasi nakes hingga event diproses, dan jeda ini diterima.
- Urutan event tidak dijamin ketika terjadi percobaan ulang, sehingga penerima tidak boleh bergantung pada urutan kedatangan.
- Operasi bertambah: broker, tujuh proses, tujuh database, dan pelacakan terdistribusi.
- PostgreSQL, Redis, dan NATS masing-masing tetap satu server dan menjadi titik gagal bersama. Risiko ini diterima untuk lingkungan lokal.

## Status Implementasi

Monolith telah dihapus, termasuk empat biner lama, migrasi gabungan di root, konfigurasi Air, dan target Docker lama. Tujuh layanan kini berjalan dari `services/` dengan database dan migrasi masing-masing serta NATS JetStream. Skema gabungan di `internal/testutil/testdata/migrations` hanya untuk tes. Lihat [README backend](../../README.md) untuk perintah aktif dan [panduan CLI](../CLI_CHEATSHEET.md#pemindahan-data-dari-skema-lama) untuk mengambil migrasi sumber dari commit `69e7ff5`.

### Riwayat implementasi selama peralihan

Catatan berikut menggambarkan keadaan saat tiap layanan dipisahkan. Perintah dan konfigurasi monolith di bagian ini tidak lagi tersedia.

Rute admin mengikuti domain pemilik data. Reporting menyimpan `reporting_orders`, `reporting_providers`, `reporting_fleets`, dan `reporting_ledger`, dengan versi outbox untuk mengabaikan snapshot lama. Armada menerbitkan snapshot lewat trigger saat status operasional atau `is_active` berubah, termasuk penugasan, pelepasan, dan seed. Trigger memakai advisory lock agregat yang sama dengan `events.Append`; `trace_context` tetap kosong. Saldo diterbitkan di bawah kunci ledger. Audit menyimpan satu baris per ID event dengan waktu kejadian; payload tidak memuat nama, kontak, lokasi, atau data medis. Tagihan ambulans lama yang belum pernah diaudit tidak dibuatkan catatan susulan karena log audit hanya memuat kejadian yang direkam saat terjadi.

API menjalankan pengirim notifikasi terpisah dari relay. Konsumen mencegah duplikasi berdasarkan pesanan, kejadian, dan kanal; snapshot republish tidak membuat antrean baru. Event berumur lebih dari 24 jam dilewati. Pengirim mencoba ulang kegagalan sampai delapan kali. Pengiriman bersifat minimal sekali: pesan dapat terkirim lagi jika proses berhenti atau koneksi putus setelah penyedia menerima pesan tetapi sebelum hasilnya tercatat. Push yang berhasil dicatat per perangkat agar percobaan ulang perangkat lain tidak mengirim ulang pesan tersebut.

API masih berjalan sebagai monolith. Identity sudah memakai fondasi event di `internal/platform/events/` dan migrasi `000011_create_event_tables`. Relay API mengisi salinan identity dan `payment_orders` serta menjalankan saga pembayaran saat `NATS_URL` kosong maupun saat broker dikonfigurasi. Worker tidak menjalankan relay. `cmd/republish` membaca keadaan identity saat ini dan menerbitkan event baru untuk memulihkan salinan; perintah ini tidak mengirim ulang event lama. Target `orders`, `fleets`, dan `ledger` membangun ulang proyeksi reporting.

Migrasi melepas 16 FK lintas layanan dan mempertahankan FK serta indeks yang sudah ada di dalam layanan. Penulisan memeriksa referensi pada salinan milik layanan di transaksi yang sama; event mengisi salinan dan membawa perubahan status antarlayanan. Log audit dan notifikasi menyimpan ID historis tanpa bergantung pada akun sumber. Rollback memasang kembali FK sebagai `NOT VALID` dengan aturan `ON DELETE` semula, sehingga data yang masuk setelah FK lintas layanan dilepas tidak perlu dibuang.

Notification dan reporting berpindah ke `services/<layanan>/internal/`. `cmd/api` dan binary layanan memakai perakit yang sama dari `services/<layanan>`. `internal/platform/servicehost` membuka koneksi, menerapkan migrasi, dan menjalankan HTTP, event, serta pekerjaan latar. Saat berhenti, HTTP ditutup lebih dahulu, disusul relay dan konsumen, pekerjaan latar, tracing, lalu pool PostgreSQL. Binary tiap layanan memuat migrasi untuk tabel milik layanan tersebut dan tabel event. Nama versi mencantumkan pemilik. Migrator memeriksa riwayat sebelum menjalankan DDL dan menolak versi yang tidak dikenali. Monolith tetap membaca `migrations/` sampai API lama dihapus. Untuk membangun ulang proyeksi, `cmd/republish -relay` dapat menjalankan relay sumber tanpa ikut mengonsumsi event layanan terpisah.

Reporting memakai JWKS identity dan Redis bersama. Redis yang gagal diperiksa menyebabkan penolakan akses. Jika JWKS belum tersedia saat layanan menyala, layanan tetap berjalan dan menolak token yang belum dapat diverifikasi. Cache JWKS disegarkan setelah 5 menit, termasuk saat `kid` sudah dikenal. Selama penyegaran atau ketika identity tidak dapat dihubungi, kunci lama hanya dapat dipakai hingga 15 menit sejak pengambilan terakhir yang berhasil. Respons JWKS yang berhasil mengganti seluruh daftar kunci, termasuk bila daftar kosong. Identity tetap memeriksa `users.is_active` di PostgreSQL saat login dan refresh. Backend belum memiliki alur pengaktifan atau penonaktifan akun. Untuk penonaktifan langsung oleh operator, set `inactive:user:<uuid>` tanpa TTL di database Redis identity sebelum menonaktifkan akun di PostgreSQL. Saat mengaktifkannya kembali, pastikan sesi lama sudah dicabut sebelum melepas penanda Redis. Perubahan langsung di PostgreSQL tidak menyinkronkan penanda Redis.


### Payment mandiri

`services/payment` memiliki tabel payment dan tabel event. Prosesnya memakai `servicehost` untuk HTTP dan event, serta mendaftarkan listener gRPC pada siklus hidup yang sama. HTTP dan pekerjaan latar berhenti sebelum gRPC dan relay ditutup, lalu pool ditutup. `ExpirePending` dan `ReannounceSettlements` dijalankan oleh payment. Dalam mode monolith keduanya berjalan di API; worker tetap merekonsiliasi pesanan dan SLA ruang tunggu. Dalam mode terpisah API tidak memasang rute, langganan, atau pekerjaan latar payment.

`CreateSnapTransaction` membawa nominal rupiah bulat sebagai `int64` dan satu target sebagai `oneof`. Token per pemanggil hanya berlaku untuk targetnya, dibandingkan dengan waktu konstan, dan tidak dicatat dalam log atau trace. Proses di luar development dan test menolak token kosong. gRPC hanya dibuka pada jaringan internal Compose atau kind tanpa TLS. Token dan data checkout dikirim tanpa enkripsi pada jaringan tersebut. Jangan membuka port itu ke internet atau jaringan bersama; gunakan TLS dan autentikasi antarlayanan sebelum melewati batas jaringan tersebut. Di host, listener terikat ke `127.0.0.1` secara bawaan.

Klien membatasi panggilan menjadi 20 detik atau deadline konteks yang lebih pendek. Klien menunggu transport tersambung sebentar dan hanya membolehkan retry transparan gRPC sebelum handler memproses permintaan. Respons yang hilang setelah tagihan terbit tidak memicu retry otomatis. Jika pemanggil mengirim permintaan lagi dengan order yang sama, payment mengembalikan token yang telah disimpan. API tetap membatalkan checkout booking atau konsultasi saat payment gagal; ambulans menyimpan penagihan tertunda dan mencobanya kembali. Kode dan pesan HTTP publik tidak berubah.

Saat memindahkan ledger, hitung saldo pembuka dari seluruh riwayat yang disalin (kredit dikurangi debit). Simpan waktu entri terakhir sebagai batas, tanpa menulis ulang saldo historis. `payment republish ledger` menerbitkan saldo tanpa entri ledger baru. Perintah republish `orders` tetap dijalankan dari pemilik pesanan dan mengisi `payment_orders` melalui JetStream. Lanjutkan sequence outbox sebelumnya sebelum menerbitkan event untuk proyeksi lama.

### Ambulans mandiri

`services/ambulance.New` merakit rute, konsumen identity dan payment, pekerjaan billing, serta hub telemetri untuk API monolith dan binary mandiri. Binary mandiri memeriksa token lewat JWKS identity dan status sesi di Redis, lalu memanggil payment lewat gRPC dengan token ambulans. Saat payment tidak tersedia, klaim tagihan tetap tertunda di PostgreSQL. Baris yang sedang diklaim dilewati oleh penagih lain; setelah tagihan tersimpan, job mengumumkan hasil melalui broker Redis. API dan binary mandiri menjalankan satu salinan pekerjaan per proses dan menunggu pekerjaan serta hub berhenti sebelum menutup dependensi.

Database milik ambulans memuat PostGIS untuk area cakupan, pencarian armada, dan telemetri. Perubahan status armada atau `is_active` tetap menulis snapshot reporting melalui trigger outbox. Replika memakai Redis yang sama untuk tiket WebSocket dan distribusi telemetri. Perintah `republish orders` dan `republish fleets` tersedia pada binary ambulans dan menggunakan database pemilik data; CLI monolith mendelegasikan kedua operasi ke paket yang sama. Monolith tidak memiliki sakelar untuk melepas ambulans; jangan memakai dua pemilik durable consumer yang sama dengan database berbeda.

### Konsultasi mandiri

`services/consultation.New` merakit rute, konsumen identity dan payment, hub, serta penjadwal untuk `cmd/api` maupun binary konsultasi. Binary mandiri memverifikasi token pengguna lewat JWKS dan status sesi di Redis. Checkout memanggil payment lewat gRPC dengan `PAYMENT_CONSULTATION_TOKEN`.

Kehadiran pasien dan dokter dicatat di Redis per koneksi selama 15 detik dan diperbarui setiap 5 detik. Putus normal melepas koneksi itu; kegagalan proses mengandalkan kedaluwarsa. Redis yang gagal diperiksa tidak memicu aktivasi. Perubahan atomik `PAID_WAITING_DOCTOR` ke `ACTIVE` memilih satu transaksi meskipun dua replika melihat kedua pihak hadir. Penjadwal memulihkan ZSET dari konsultasi aktif. Pengambilan jadwal atomik di Redis, penjaga peringatan, dan transisi SQL mencegah pengiriman ganda saat dua replika berjalan.

Skema mandiri memiliki tabel konsultasi, salinan identity, dan tabel event. Event pesanan membawa snapshot status dan metadata operasi. Isi chat, berkas lampiran, dan resume tidak masuk outbox; hub tetap mengirim chat melalui kanal privat Redis untuk WebSocket. Binary konsultasi tidak membaca tabel identity atau berkas fisik. Identity memeriksa izin unduh dari salinan lokal yang diisi event konsultasi. Tidak ada sakelar konsumsi konsultasi di API: dua pemilik dengan database berbeda tidak boleh berbagi durable consumer yang sama. `consultation republish orders` dan `consultation republish attachments` berjalan di pemilik data aktif.

### Booking mandiri

`services/booking.New` merakit rute, konsumen identity dan payment, serta pekerjaan kedaluwarsa untuk `cmd/api` maupun binary booking. Binary memverifikasi token pengguna lewat JWKS dan memeriksa sesi di Redis. Checkout memanggil payment lewat gRPC dengan `PAYMENT_BOOKING_TOKEN`. `cmd/worker` tetap ada untuk Compose lama dan tidak menjalankan pekerjaan latar.

Database booking memiliki katalog, data booking, salinan identity, dan tabel event. Constraint `btree_gist` sama dengan monolith dan menolak irisan slot untuk `CONFIRMED`, `IN_TRANSIT`, `IN_SERVICE`, dan `COMPLETED`. Saat beralih, jalankan `booking republish orders` pada pemilik data aktif. Pemilik lama dan baru tidak boleh mengonsumsi event booking bersamaan dengan database berbeda.

Refund penuh dari dasbor Midtrans mengubah booking `CONFIRMED` dan konsultasi `PAID_WAITING_DOCTOR` menjadi `REFUNDED` dengan alasan `GATEWAY_REFUND` jika belum ada alasan. Slot booking kembali tersedia. Pesanan yang sedang dilayani atau sudah selesai tidak berubah. Jika event refund tiba sebelum settlement, konsumen mencatat alasan pada pesanan tanpa mengubah status; settlement berikutnya menyelesaikan refund tanpa masuk ke `REQUIRES_REFUND`. Refund admin tetap memakai alasan yang sudah dicatat pada pesanan.

### Identity mandiri

`services/identity.New` merakit rute autentikasi, unggahan, verifikasi nakes, JWKS, dan konsumen izin lampiran untuk monolith serta binary `services/identity/cmd`. Identity memiliki data pengguna, nakes, metadata dan berkas unggahan, izin lampiran, dan tabel event. Binary memakai HTTP `127.0.0.1:28496` secara bawaan, menerapkan migrasi identity, dan tidak menghubungi payment. Hanya proses pemilik identity memegang kunci privat JWT. Status sesi dan pembatasan laju tetap memakai Redis; layanan pemverifikasi memeriksa sesi pada database logis Redis yang sama agar pencabutan sesi berlaku lintas layanan. Monolith dan identity memakai `SWAGGER_ENABLED` untuk menyajikan kontrak OpenAPI yang sama.

Konsultasi menulis `consultation.attachment_shared` ke outbox dalam transaksi penyimpanan pesan. Event hanya membawa ID berkas, konsultasi, pasien, dan pengguna dokter. Konsumen identity mencatat izin di `identity_attachment_grants` dan mengabaikan pengiriman ganda. Pengunggah dan admin tetap boleh mengunduh. Untuk pengguna lain, pemeriksaan izin membatasi akses pada pasien dan dokter yang terdaftar untuk konsultasi, tanpa mengikatnya pada status konsultasi, seperti pemeriksaan lama. Identity menunggu hingga 700 ms bila izin belum tiba. Dokumen STR/SIP tidak mendapat izin berbagi; pemeriksaan unduh juga menolak akses lewat izin lampiran jika berkas ditandai sebagai STR/SIP setelah dibagikan.

Migrasi monolith `000016` menandai berkas yang sudah dirujuk sebagai STR/SIP dan mengisi izin dari pesan lama. Monolith dan binary mandiri sama-sama membaca izin dari database identity. Untuk database terpisah, `consultation republish attachments` menerbitkan lagi izin dari pesan yang tersimpan. `identity republish users,providers,files` menerbitkan snapshot data sumber untuk memulihkan salinan di layanan lain; perintah ini tidak menyalin berkas fisik. Saat memindahkan data, pindahkan direktori unggahan bersama metadata dan lanjutkan sequence outbox dari batas sumber.

`cmd/seed` tetap mengisi monolith. Binary identity, booking, consultation, dan ambulance menerima perintah `seed` untuk data milik masing-masing. Seed memakai ID yang sama dengan monolith, dapat diulang, hanya berjalan di `development` dan `test`, serta tidak mencetak kata sandi.
