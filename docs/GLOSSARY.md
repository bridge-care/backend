# Glosarium Teknis Backend

| Istilah | Penjelasan |
| :--- | :--- |
| **Modular Monolith** | Istilah historis untuk arsitektur awal Bridge Care: paket domain terpisah, tetapi berjalan dalam satu layanan Go. Kini Bridge Care menjalankan tujuh layanan dengan database masing-masing. |
| **go-chi** | Router HTTP berkecepatan tinggi yang kompatibel penuh dengan `http.HandlerFunc` standar pustaka bawaan Go. |
| **SKIP LOCKED** | Opsi penguncian baris SQL untuk menghindari hambatan antrian transaksi konkuren. |
| **Lua Scripting** | Eksekusi logika atomik di sisi server Redis tanpa risiko intervensi race condition antar perintah. |
| **TSTZRANGE** | Tipe data rentang waktu berbasis stempel zona waktu pada PostgreSQL untuk validasi irisan jadwal. |
