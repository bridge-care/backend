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

Terimplementasi pada berkas migrasi `migrations/000002` sampai `000009` dengan seluruh tabel entitas memakai primary key `UUID` dan tabel pivoting `provider_services` menggunakan `PRIMARY KEY (provider_id, service_id)` (`migrations/000002_create_users_and_auth.up.sql` baris 60). Catatan kondisi skema: migrasi `000002` sampai `000005` dan `000009` menggunakan `uuid_generate_v4()`, sedangkan migrasi `000006` (`audit_logs`) dan `000007` (tabel notifikasi) menggunakan fungsi bawaan PostgreSQL `gen_random_uuid()`.
