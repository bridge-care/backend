# ADR-005: Penerapan Linter Statis golangci-lint dan Formatter gofmt

**Tanggal:** 2026-10-14  
**Status:** Diterima

## Konteks

Pengembangan layanan Go lintas beberapa domain bisnis membutuhkan standar pemformatan seragam, deteksi dini error yang terabaikan, pemeriksaan kerentanan keamanan statis, dan konsistensi penulisan kode sebelum perubahan diajukan ke dalam repositori.

## Alternatif

1. Hanya mengandalkan `gofmt` dan `go vet` bawaan Go: cukup menjaga gaya dasar dan kesalahan kompilasi umum, tetapi belum mencakup pemeriksaan error tidak tertangani maupun audit pola keamanan seperti `gosec`.
2. Menerapkan konfigurasi terpadu `.golangci.yml` bersama `gofmt -s -w .` dan `go vet ./...` sebelum commit (terpilih).

## Keputusan

Menetapkan konfigurasi `.golangci.yml` (versi konfigurasi 2) dengan mengaktifkan tujuh linter: `govet`, `errcheck`, `staticcheck`, `unused`, `ineffassign`, `gosec`, dan `misspell`, serta mewajibkan eksekusi `gofmt -s -w .`, `go vet ./...`, dan `golangci-lint run` sebelum pengajuan commit.

## Konsekuensi

Seluruh paket Go memiliki format konsisten dan terhindar dari kesalahan dasar seperti nilai kembalian galat yang terlewat atau pemakaian fungsi berisiko. Sebagai konsekuensi, setiap kontributor perlu memasang `golangci-lint` di lingkungan lokal serta mengelola pengecualian terarah di `.golangci.yml` apabila ada aturan yang bertentangan dengan pola kode tertentu.

## Status Implementasi

Terimplementasi pada `.golangci.yml` baris 1-49 dengan tujuh linter aktif pada baris 9-16 dan daftar pengecualian terarah per jalur berkas pada baris 33-49.
