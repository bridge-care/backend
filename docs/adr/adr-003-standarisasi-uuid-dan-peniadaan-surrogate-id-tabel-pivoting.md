# ADR-003: Standarisasi UUID Global dan Peniadaan Surrogate ID pada Tabel Pivoting

**Tanggal:** 2026-10-10  
**Status:** Diterima

## Konteks

Penggunaan bilangan bulat berurutan sebagai primary key API berisiko membuka celah enumerasi pengenal sumber daya oleh klien yang tidak berwenang. Selain itu, penambahan kolom `id` surrogate pada tabel relasi many-to-many menimbulkan redundansi struktur dan memungkinkan munculnya baris pasangan relasi ganda bila kunci utama tidak mengikat pasangan foreign key terkait.

## Alternatif

1. Menggunakan `BIGSERIAL` berurutan di seluruh tabel: ukuran indeks lebih kecil, tetapi mengekspos urutan pembuatan data dan jumlah rekaman pada URL maupun payload API.
2. Menggunakan `UUID` untuk entitas independen dan Composite Primary Key murni tanpa kolom `id` surrogate untuk tabel pivoting (terpilih).

## Keputusan

Menetapkan tipe `UUID` sebagai primary key pada seluruh tabel entitas independen. Pada seluruh tabel pivoting relasi many-to-many seperti `provider_services`, kolom `id` dilarang digunakan dan kunci utama wajib berbentuk Composite Primary Key dari pasangan kolom foreign key terkait.

## Konsekuensi

Pengenal entitas pada API terlindungi dari tebakan urutan numerik, sedangkan tabel perantara mencegah duplikasi pasangan relasi secara langsung di tingkat skema basis data. Sebagai konsekuensi, ukuran indeks kunci asing sedikit lebih besar dibandingkan tipe integer 64-bit dan kueri pada tabel pivoting selalu mengacu pada pasangan foreign key.

## Status Implementasi

Migrasi gabungan lama tersedia pada commit `69e7ff5`. Skema aktif kini mengikuti migrasi per layanan; tabel `provider_services` di booking tetap memakai `PRIMARY KEY (provider_id, service_id)`.
