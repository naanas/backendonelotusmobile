# Katalog endpoint One Lotus API

Dibuat otomatis dari `tools/gen_api.py` — 176 endpoint. Jangan edit manual; ubah generator lalu jalankan ulang.

Legenda peran: ◐ = terbatas (data milik sendiri / sesuai §7), 👁 = baca saja. Semua respons sukses dibungkus `{"data": …}`; daftar menambah `page`.

## Sistem & autentikasi

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/app/config` | Versi minimum, status pemeliharaan, batas unggah | publik | UM-01, UM-02, UM-03 | 0 |
| `POST` | `/v1/auth/staff/login` | Login staf (username + password); kunci 5 menit setelah 5× gagal | publik | UM-04 | 0 |
| `POST` | `/v1/auth/refresh` | Tukar refresh token (rotasi) | staf, pasien | — | 0 |
| `POST` | `/v1/auth/logout` | Cabut refresh token perangkat ini | staf, pasien | UM-11 | 0 |
| `POST` | `/v1/auth/staff/first-login` | Ganti password sementara (langkah 1 UM-05) | staf | UM-05 | 0 |
| `POST` | `/v1/auth/staff/password` | Ubah password; sesi di perangkat lain dicabut | staf | UM-12 | 0 |
| `POST` | `/v1/auth/staff/forgot` | Minta reset ke admin → approval password_reset; respons selalu sama | publik | UM-06 | 0 |
| `POST` | `/v1/auth/patient/otp` | Kirim OTP WhatsApp (ulang ≥60 dtk, maks 5×/jam) | publik | PS-02, PS-20 | 3 |
| `POST` | `/v1/auth/patient/verify` | Verifikasi OTP → token + status penautan data | publik | PS-02 | 3 |
| `POST` | `/v1/patient/link` | Tautkan akun ke data pasien lama (konfirmasi tanggal lahir, maks 3×) | pasien | PS-03 | 3 |
| `POST` | `/v1/patient/register` | Daftar pasien baru dari app | pasien | PS-03 | 3 |
| `GET` | `/v1/me` | Profil staf, peran & cabang, izin efektif | staf | UM-08, UM-11 | 0 |
| `POST` | `/v1/me/devices` | Daftarkan token push FCM perangkat | staf, pasien | UM-05, PS-02 | 0 |
| `GET` | `/v1/me/notification-settings` | Pengaturan notifikasi | staf, pasien | UM-13, PS-17 | 0 |
| `PUT` | `/v1/me/notification-settings` | Simpan pengaturan notifikasi (jenis terkunci diabaikan) | staf, pasien | UM-13, PS-17 | 0 |
| `GET` | `/v1/me/offline-bundle` | Data hari ini untuk mode offline terapis | terapis | TR-01, TR-04 | 1 |

## Notifikasi & pencarian

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/notifications` | Daftar notifikasi (90 hari) | staf, pasien | UM-09, PS-17 | 0 |
| `POST` | `/v1/notifications/{id}/read` | Tandai dibaca | staf, pasien | UM-09 | 0 |
| `POST` | `/v1/notifications/read-all` | Tandai semua dibaca | staf, pasien | UM-09 | 0 |
| `DELETE` | `/v1/notifications/{id}` | Hapus notifikasi (geser) | staf, pasien | UM-09 | 0 |
| `GET` | `/v1/search` | Pencarian global: nama, #nomor, 4 digit HP (sesuai izin) | staf | UM-10 | 0 |

## Pasien

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/patients` | Daftar pasien + filter | terapis◐, kasir, owner | TR-06, KS-03, OW-03 | 1 |
| `POST` | `/v1/patients` 🔑 | Tambah pasien; cek ganda nama+tgl lahir / HP | kasir, owner | KS-04 | 1 |
| `POST` | `/v1/patients/duplicates/check` | Cek kandidat data ganda sebelum simpan | kasir, owner | KS-04, KS-02, ST-08 | 1 |
| `GET` | `/v1/patients/{id}` | Data identitas pasien (kontak disamarkan sesuai peran) | terapis◐, kasir, owner | KS-05, TR-05 | 1 |
| `PATCH` | `/v1/patients/{id}` | Ubah data pasien (If-Match: version) | kasir, owner | KS-04 | 1 |
| `GET` | `/v1/patients/{id}/overview` | Ringkasan klinis: cedera, tren nyeri, paket, program, flag | terapis◐, kasir◐, owner | TR-05, KS-05 | 1 |
| `GET` | `/v1/patients/{id}/sessions` | Riwayat sesi pasien | terapis◐, kasir, owner | TR-05, KS-05 | 1 |
| `GET` | `/v1/patients/{id}/legacy-records` | Catatan lama dari sistem Laravel (baca-saja) | terapis, owner | TR-05 | 1 |
| `POST` | `/v1/patients/{id}/archive` | Arsipkan pasien (bukan hapus) | kasir, owner | KS-04 | 1 |
| `POST` | `/v1/patients/{id}/restore` | Pulihkan dari arsip | owner | OW-03 | 1 |
| `POST` | `/v1/patients/{id}/merge` | Gabungkan pasien ganda ke {id} | owner | OW-03 | 1 |
| `GET` | `/v1/patients/{id}/packages` | Paket milik pasien | kasir, owner, terapis◐ | KS-05, KS-10 | 2 |
| `GET` | `/v1/patients/{id}/points` | Saldo & riwayat poin | kasir, owner | KS-05, KS-10 | 3 |

## Intake QR (WB-01)

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/public/intake/{branch_token}` | Info cabang untuk form intake | publik | WB-01 | 1 |
| `POST` | `/v1/public/intake/uploads` | Signed URL unggah foto rontgen (maks 3) | publik | WB-01 | 1 |
| `POST` | `/v1/public/intake` | Kirim form intake → nomor antrian | publik | WB-01, WB-01b | 1 |
| `GET` | `/v1/intake` | Daftar intake masuk (polling 10 dtk / push) | kasir, owner | KS-02 | 1 |
| `POST` | `/v1/intake/{id}/process` | Buat pasien / tautkan ke pasien lama / tolak | kasir, owner | KS-02, ST-08 | 1 |
| `POST` | `/v1/branches/{id}/intake-token/rotate` | Ganti QR intake cabang | owner | KS-02 | 1 |

## Jadwal & sesi

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/sessions` | Daftar sesi per tanggal/terapis/status | terapis◐, kasir, owner | TR-01, KS-01, OW-02 | 1 |
| `POST` | `/v1/sessions` 🔑 | Buat jadwal / sesi walk-in | kasir, owner | KS-06, KS-01 | 1 |
| `GET` | `/v1/sessions/{id}` | Detail sesi | terapis◐, kasir, owner | TR-08, KS-01 | 1 |
| `PATCH` | `/v1/sessions/{id}` | Pindah jadwal / ganti terapis & ruang (jejak jadwal lama disimpan) | kasir, owner | KS-06, KS-01 | 1 |
| `POST` | `/v1/sessions/{id}/transitions` 🔑 | Ubah status sesi sesuai §6.2 | terapis◐, kasir, owner | TR-01, KS-01, TR-04 | 1 |
| `POST` | `/v1/sessions/{id}/reschedule-requests` | Terapis minta pindah jadwal → notifikasi front desk | terapis | TR-01 | 1 |
| `POST` | `/v1/sessions/bulk-reassign` | Pindah sesi massal (terapis berhalangan) | kasir, owner | KS-08 | 1 |
| `GET` | `/v1/slots` | Slot tersedia (jam buka, durasi, terapis, ruang) | kasir, owner, pasien | KS-06, PS-08, PS-11 | 1 |
| `GET` | `/v1/therapists/{id}/week` | Jadwal minggu, blok, cuti | terapis◐, owner | TR-02, OW-02 | 1 |
| `POST` | `/v1/availability-blocks` | Tandai jam tidak tersedia (sekali/berulang) | terapis | TR-02 | 1 |
| `DELETE` | `/v1/availability-blocks/{id}` | Hapus blok | terapis | TR-02 | 1 |
| `POST` | `/v1/leave-requests` | Ajukan cuti → approval | terapis | TR-03 | 1 |
| `POST` | `/v1/leave-requests/{id}/cancel` | Batalkan pengajuan cuti (selama pending) | terapis | TR-03 | 1 |

## Booking

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/bookings` | Booking masuk | kasir, owner | KS-07 | 2 |
| `POST` | `/v1/bookings/{id}/accept` | Terima booking → sesi dijadwalkan | kasir, owner | KS-07 | 2 |
| `POST` | `/v1/bookings/{id}/propose` | Usulkan jam lain | kasir, owner | KS-07 | 2 |
| `POST` | `/v1/bookings/{id}/reject` | Tolak (alasan wajib; DP dikembalikan otomatis) | kasir, owner | KS-07 | 2 |
| `POST` | `/v1/public/bookings` | Booking dari website (WB-03) | publik | WB-03 | 2 |

## Rekam sesi

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/sessions/{id}/record` | Rekam sesi (prefill dari sesi lalu & intake bila belum ada) | terapis, owner👁, kasir👁ringkasan | TR-04, TR-08 | 1 |
| `PUT` | `/v1/sessions/{id}/record` 🔑 | Simpan rekam sesi (upsert, If-Match: version; boleh dari antrean offline) | terapis | TR-04 | 1 |
| `POST` | `/v1/sessions/{id}/record/send-summary` | Kirim ringkasan ke pasien (tanpa analisa) | terapis | TR-04 | 1 |
| `POST` | `/v1/sessions/{id}/record/addenda` | Tambah addendum setelah 24 jam | terapis | TR-08 | 1 |
| `GET` | `/v1/sessions/{id}/record/revisions` | Riwayat perubahan | terapis, owner | TR-08 | 1 |
| `DELETE` | `/v1/sessions/{id}/record` | Hapus catatan (soft delete; pembuat/admin) | terapis, admin, owner | TR-08 | 1 |
| `GET` | `/v1/body-areas` | Daftar kode area tubuh | staf, pasien | TR-04 | 1 |

## Lampiran

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `POST` | `/v1/uploads` 🔑 | Minta signed upload URL (Supabase Storage) | staf, pasien | TR-04, KS-10, TR-09 | 1 |
| `POST` | `/v1/uploads/{id}/complete` | Konfirmasi unggahan selesai | staf, pasien | TR-04 | 1 |
| `GET` | `/v1/attachments/{id}/url` | Signed download URL (5 menit), dicatat di audit log | sesuai §7 | TR-05, TR-08, KS-15 | 1 |

## Home visit

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/sessions/{id}/home-visit` | Detail home visit | terapis◐, kasir, owner | TR-09 | 1 |
| `POST` | `/v1/sessions/{id}/home-visit/check-in` 🔑 | Check-in GPS (radius cabang) | terapis | TR-09 | 1 |
| `POST` | `/v1/sessions/{id}/home-visit/check-out` 🔑 | Check-out (wajib sebelum tagih) | terapis | TR-09 | 1 |
| `PUT` | `/v1/sessions/{id}/home-visit/checklist` | Simpan checklist alat | terapis | TR-09 | 1 |
| `POST` | `/v1/sessions/{id}/home-visit/cancel` | Batalkan di lokasi (alasan wajib) | terapis | TR-09 | 1 |

## Tagihan & pembayaran

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/invoices` | Daftar tagihan per segmen | kasir, owner, terapis◐ | KS-09, KS-13 | 2 |
| `POST` | `/v1/invoices` 🔑 | Buat tagihan jual paket / manual | kasir, owner | KS-12 | 2 |
| `GET` | `/v1/invoices/{id}` | Detail tagihan + pembayaran | kasir, owner, terapis◐ | KS-09, TR-10 | 2 |
| `PATCH` | `/v1/invoices/{id}` | Ubah item/voucher/diskon/poin (Draft; diskon/poin juga saat Belum bayar) | kasir, owner | KS-09 | 2 |
| `POST` | `/v1/invoices/{id}/issue` | Terbitkan: Draft → Belum bayar (item terkunci) | kasir, owner, terapis◐ | KS-09, TR-10 | 2 |
| `POST` | `/v1/invoices/{id}/cancel` | Batalkan tagihan (alasan wajib) | kasir, owner | KS-09 | 2 |
| `POST` | `/v1/invoices/{id}/payments` 🔑 | Bayar: tunai/QRIS/VA/transfer/paket/poin/link; gabungan dengan beberapa panggilan | kasir, owner, terapis◐ | KS-10, TR-10 | 2 |
| `GET` | `/v1/payments/{id}` | Status pembayaran (polling 5 dtk untuk QRIS) | kasir, owner, terapis◐, pasien◐ | KS-10, PS-09 | 2 |
| `POST` | `/v1/payments/{id}/cancel` | Batalkan QR/VA yang menunggu (buat QR baru) | kasir, owner, terapis◐ | KS-10 | 2 |
| `GET` | `/v1/payments` | Transfer manual menunggu verifikasi | kasir, owner | KS-15 | 2 |
| `POST` | `/v1/payments/{id}/verify` | Setujui / tolak transfer manual (bukan pengunggah) | kasir, owner | KS-15 | 2 |
| `POST` | `/v1/invoices/{id}/payment-link` | Kirim link bayar ke WA pasien | kasir, owner, terapis◐ | KS-10, KS-18, TR-10 | 2 |
| `GET` | `/v1/receipts/{id}` | Isi struk | kasir, owner, terapis◐, pasien◐ | KS-11, PS-15 | 2 |
| `POST` | `/v1/receipts/{id}/send` | Kirim ulang struk ke WhatsApp | kasir, owner, terapis◐ | KS-11, KS-13 | 2 |
| `GET` | `/v1/receipts/{id}/pdf` | Signed URL PDF struk | kasir, owner, pasien◐ | KS-11, PS-15 | 2 |
| `POST` | `/v1/invoices/{id}/refunds` | Ajukan / proses refund (di atas batas → approval) | kasir◐, owner | KS-14 | 2 |
| `GET` | `/v1/refunds` | Daftar refund | kasir, owner | KS-13, OW-04 | 2 |
| `GET` | `/v1/vouchers/validate` | Cek voucher untuk tagihan | kasir, owner, pasien | KS-09, PS-08 | 2 |

## Kas & piutang

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/me/cash` | Kas dibawa terapis (per hari) | terapis | TR-11 | 2 |
| `POST` | `/v1/cash-handovers` | Serahkan kas ke kasir | terapis | TR-11 | 2 |
| `GET` | `/v1/cash-handovers` | Serah terima masuk | kasir, owner | KS-16 | 2 |
| `POST` | `/v1/cash-handovers/{id}/receive` | Terima kas (selisih → catatan + notifikasi owner) | kasir | KS-16 | 2 |
| `GET` | `/v1/cash-closings/preview` | Hitungan tutup kas hari ini | kasir, owner | KS-17 | 2 |
| `POST` | `/v1/cash-closings` | Tutup kas (transaksi hari itu terkunci) | kasir | KS-17 | 2 |
| `GET` | `/v1/receivables` | Piutang (tagihan belum lunas) | kasir👁, owner | KS-18 | 2 |
| `POST` | `/v1/receivables/remind` | Kirim link bayar/pengingat terpilih | kasir, owner | KS-18 | 2 |

## Komisi

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/me/commissions` | Komisi saya | terapis | TR-12 | 2 |
| `GET` | `/v1/commissions` | Rekap komisi semua terapis | owner | OW-07 | 2 |
| `POST` | `/v1/commissions/approve` | Setujui komisi periode | owner | OW-07 | 2 |
| `POST` | `/v1/commissions/mark-paid` | Tandai komisi dibayar | owner | OW-07 | 2 |

## Program latihan

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/exercises` | Pustaka latihan | terapis, owner | TR-13, OW-15 | 3 |
| `POST` | `/v1/exercises` | Tambah latihan (terapis → status proposed) | terapis, owner | OW-15 | 3 |
| `PATCH` | `/v1/exercises/{id}` | Ubah latihan | owner | OW-15 | 3 |
| `POST` | `/v1/patients/{id}/exercise-programs` | Kirim program latihan ke pasien (push + WA) | terapis | TR-13 | 3 |
| `GET` | `/v1/patients/{id}/exercise-programs` | Program latihan pasien | terapis, owner | TR-05 | 3 |

## Owner: laporan & persetujuan

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/reports/summary` | Ringkasan bisnis (cache 5 menit) | owner | OW-01 | 2 |
| `GET` | `/v1/reports/{report}` | Sub-laporan (tabel + grafik) | owner | OW-04 | 2 |
| `POST` | `/v1/exports` | Buat ekspor PDF/Excel (dicatat di audit log) | owner | OW-05 | 2 |
| `GET` | `/v1/exports/{id}` | Status ekspor + URL unduh | owner | OW-05 | 2 |
| `GET` | `/v1/approvals` | Daftar persetujuan | owner | OW-06 | 1 |
| `POST` | `/v1/approvals/{id}/decide` | Setujui / tolak | owner | OW-06 | 1 |
| `GET` | `/v1/audit-logs` | Audit log (baca-saja) | owner | OW-18 | 2 |
| `GET` | `/v1/reconciliation` | Rekonsiliasi gateway per hari | owner | OW-19 | 2 |
| `POST` | `/v1/reconciliation/{id}/check` | Tandai selisih sudah dicek | owner | OW-19 | 2 |
| `POST` | `/v1/campaigns/preview` | Pratinjau penerima pengingat massal | owner | OW-20 | 2 |
| `POST` | `/v1/campaigns` | Kirim pengingat massal (maks 1×/7 hari per pasien) | owner | OW-20 | 2 |

## Owner: pengaturan

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/staff` | Daftar staf | owner | OW-08 | 1 |
| `POST` | `/v1/staff` | Tambah staf | owner | OW-08 | 1 |
| `PATCH` | `/v1/staff/{id}` | Ubah staf | owner | OW-08 | 1 |
| `GET` | `/v1/services` | Daftar layanan & harga | staf | OW-09 | 2 |
| `POST` | `/v1/services` | Tambah layanan & harga | owner | OW-09 | 2 |
| `PATCH` | `/v1/services/{id}` | Ubah layanan & harga | owner | OW-09 | 2 |
| `GET` | `/v1/packages` | Daftar paket | staf | OW-10 | 2 |
| `POST` | `/v1/packages` | Tambah paket | owner | OW-10 | 2 |
| `PATCH` | `/v1/packages/{id}` | Ubah paket | owner | OW-10 | 2 |
| `GET` | `/v1/commission-rules` | Daftar aturan komisi | owner | OW-11 | 2 |
| `POST` | `/v1/commission-rules` | Tambah aturan komisi | owner | OW-11 | 2 |
| `PATCH` | `/v1/commission-rules/{id}` | Ubah aturan komisi | owner | OW-11 | 2 |
| `GET` | `/v1/vouchers` | Daftar voucher | owner | OW-12 | 2 |
| `POST` | `/v1/vouchers` | Tambah voucher | owner | OW-12 | 2 |
| `PATCH` | `/v1/vouchers/{id}` | Ubah voucher | owner | OW-12 | 2 |
| `GET` | `/v1/templates` | Daftar template | staf | OW-14 | 1 |
| `POST` | `/v1/templates` | Tambah template | owner | OW-14 | 1 |
| `PATCH` | `/v1/templates/{id}` | Ubah template | owner | OW-14 | 1 |
| `GET` | `/v1/announcements` | Daftar pengumuman | owner | OW-16 | 2 |
| `POST` | `/v1/announcements` | Tambah pengumuman | owner | OW-16 | 2 |
| `PATCH` | `/v1/announcements/{id}` | Ubah pengumuman | owner | OW-16 | 2 |
| `GET` | `/v1/branches` | Daftar cabang & ruang | staf | OW-17 | 3 |
| `POST` | `/v1/branches` | Tambah cabang & ruang | owner | OW-17 | 3 |
| `PATCH` | `/v1/branches/{id}` | Ubah cabang & ruang | owner | OW-17 | 3 |
| `POST` | `/v1/staff/{id}/deactivate` | Nonaktifkan staf (owner terakhir ditolak) | owner | OW-08 | 1 |
| `POST` | `/v1/staff/{id}/activate` | Aktifkan staf | owner | OW-08 | 1 |
| `POST` | `/v1/staff/{id}/reset-password` | Reset password → sementara (tampil sekali) | owner | OW-08 | 1 |
| `POST` | `/v1/staff/{id}/sign-out-all` | Keluarkan dari semua perangkat | owner | OW-08 | 1 |
| `GET` | `/v1/settings/points` | Aturan poin & referral | owner | OW-13 | 3 |
| `PUT` | `/v1/settings/points` | Simpan aturan poin & referral | owner | OW-13 | 3 |

## Aplikasi pasien

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `GET` | `/v1/patient/home` | Beranda pasien | pasien | PS-05 | 3 |
| `GET` | `/v1/patient/profile` | Profil sendiri | pasien | PS-18 | 3 |
| `PATCH` | `/v1/patient/profile` | Ubah profil (ganti HP butuh OTP) | pasien | PS-18 | 3 |
| `GET` | `/v1/patient/consent` | Status persetujuan & versi kebijakan | pasien | PS-04 | 3 |
| `POST` | `/v1/patient/consent` | Setujui kebijakan | pasien | PS-04 | 3 |
| `GET` | `/v1/patient/addresses` | Alamat tersimpan | pasien | PS-19 | 3 |
| `POST` | `/v1/patient/addresses` | Tambah alamat | pasien | PS-19 | 3 |
| `PATCH` | `/v1/patient/addresses/{id}` | Ubah alamat | pasien | PS-19 | 3 |
| `DELETE` | `/v1/patient/addresses/{id}` | Hapus alamat | pasien | PS-19 | 3 |
| `GET` | `/v1/patient/catalog` | Layanan & paket di cabang | pasien | PS-08, PS-14 | 3 |
| `GET` | `/v1/patient/bookings` | Jadwal saya (mendatang & lalu) | pasien | PS-10 | 3 |
| `POST` | `/v1/patient/bookings` 🔑 | Booking (maks n aktif) | pasien | PS-08 | 3 |
| `POST` | `/v1/patient/bookings/{id}/reschedule` | Ubah jadwal (sebelum batas waktu) | pasien | PS-11 | 3 |
| `POST` | `/v1/patient/bookings/{id}/cancel` | Batalkan jadwal | pasien | PS-11 | 3 |
| `GET` | `/v1/patient/sessions` | Riwayat sesi versi pasien | pasien | PS-12 | 3 |
| `GET` | `/v1/patient/sessions/{id}` | Detail sesi versi pasien (tanpa analisa) | pasien | PS-12 | 3 |
| `GET` | `/v1/patient/exercises` | Program latihan aktif & lalu | pasien | PS-06, PS-07 | 3 |
| `POST` | `/v1/patient/exercise-logs` 🔑 | Centang latihan / catatan untuk terapis | pasien | PS-06, PS-07 | 3 |
| `GET` | `/v1/patient/invoices` | Tagihan & riwayat pembayaran | pasien | PS-13 | 3 |
| `POST` | `/v1/patient/invoices/{id}/pay` 🔑 | Bayar online (QRIS/VA/e-wallet) → URL gateway | pasien | PS-09 | 3 |
| `GET` | `/v1/patient/packages` | Paket saya | pasien | PS-13 | 3 |
| `POST` | `/v1/patient/packages/purchase` 🔑 | Beli/perpanjang paket → tagihan | pasien | PS-14 | 3 |
| `GET` | `/v1/patient/points` | Poin & referral | pasien | PS-16 | 3 |
| `POST` | `/v1/patient/account/deletion` | Minta hapus akun (OTP) | pasien | PS-20 | 3 |

## Webhook & realtime

| Metode | Path | Fungsi | Peran | Layar | Fase |
|---|---|---|---|---|---|
| `POST` | `/v1/webhooks/payments/tripay` | Callback Tripay (verifikasi X-Callback-Signature HMAC-SHA256; idempoten per reference) | gateway | — | 2 |
| `POST` | `/v1/webhooks/whatsapp` | Status kirim pesan WhatsApp | gateway | — | 2 |
| `GET` | `/v1/events` | Server-Sent Events: payment.updated, intake.new, session.updated (opsional; fallback polling) | staf, pasien | KS-02, KS-10, TR-01 | 2 |

🔑 = mendukung/mewajibkan header `Idempotency-Key` (aman diulang dari antrean offline).
