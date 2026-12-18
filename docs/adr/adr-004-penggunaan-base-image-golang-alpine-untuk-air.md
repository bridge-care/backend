# ADR-004: Penggunaan Base Image golang:alpine untuk Kompatibilitas Air

**Tanggal:** 2026-10-14  
**Status:** Diterima

## Konteks

Alat bantu live reload `air@latest` untuk pengembangan layanan Go membutuhkan versi toolchain Go yang lebih baru daripada versi yang tersedia pada image dasar lama `golang:1.23-alpine`, sehingga proses build kontainer tahap pengembangan gagal saat mengompilasi dependensi `air`.

## Alternatif

1. Mengunci versi `air` ke rilis lawas yang cocok dengan Go 1.23: menahan penggunaan perbaikan pada versi terbaru perkakas live reload.
2. Menggunakan tag `golang:alpine` terbaru dengan konfigurasi `GOPROXY` langsung pada tahap `dev` dan memisahkan image runtime produksi memakai `alpine:3.20` (terpilih).

## Keputusan

Mengadopsi base image `golang:alpine` untuk tahap `dev` dan `builder` di `Dockerfile`, disertai penetapan `ENV GOPROXY=https://proxy.golang.org,direct` serta instalasi `github.com/air-verse/air@latest`, lalu mengemas binary hasil kompilasi ke dalam image akhir `alpine:3.20` pada tahap `production`.

## Konsekuensi

Kompilasi live reload pada kontainer pengembangan berjalan sesuai toolchain Go terbaru sementara image produksi tetap ringkas tanpa menyertakan compiler Go. Sebagai konsekuensi, pembaruan otomatis tag `golang:alpine` dapat menaikkan versi minor Go di tahap `dev` atau `builder` jika belum dipaku ke digest tertentu saat rilis produksi.

## Status Implementasi

Terimplementasi pada `Dockerfile` baris 1-46 (`FROM golang:alpine AS dev`, `ENV GOPROXY=https://proxy.golang.org,direct`, `RUN go install github.com/air-verse/air@latest`, `FROM golang:alpine AS builder`, dan `FROM alpine:3.20 AS production`).
