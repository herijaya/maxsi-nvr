# MAXsi NVR untuk Home Assistant

Add-on ini menampilkan stream MAXsi NVR melalui Ingress Home Assistant. Gunakan Home Assistant OS dengan Supervisor dan akses administrator.

## Pemasangan lokal

1. Ekstrak ZIP. Di Home Assistant OS, instal **Samba share**, atur username dan password di tab **Configuration**, simpan, lalu klik **Start**.
2. Di Windows, buka `\\IP-HOME-ASSISTANT\local_apps` di File Explorer dan ganti IP dengan alamat mesin Home Assistant. Pada versi lama, gunakan share `addons`. Masuk dengan akun Samba dan salin folder hasil ekstrak `maxsi_nvr` ke situ.
3. Di **Settings → Apps → Install app**, pilih **Check for updates**, lalu buka **MAXsi NVR** pada bagian **Local apps**. Pada versi lama, buka **Settings → Add-ons → Add-on Store**.
4. Klik **Install**, lalu isi konfigurasi dan jalankan add-on. Aktifkan **Show in sidebar** untuk membuka pemutar dari sidebar.

## Konfigurasi

`nvr_url` adalah alamat HTTP/HTTPS MAXsi NVR yang bisa dijangkau dari mesin Home Assistant. Ganti alamat contoh dengan IP atau hostname NVR Anda.

Untuk setiap kamera, isi `name` dan URL **WebRTC** dari **Bagikan** di MAXsi NVR. Pilih sumber **Live** atau **Rekam** sebelum menyalin. Contoh struktur:

```yaml
nvr_url: http://nvr.example.com:49180
streams:
  - name: Garasi
    url: SALIN_TAUTAN_WEBRTC_DARI_MAXSI_NVR
```

Tautan berisi kunci akses yang tersimpan di konfigurasi add-on. Jangan bagikan URL lengkapnya ke publik. Ganti tautan pada konfigurasi add-on jika kunci web kamera dirotasi. Untuk cadangan JPEG pada sumber Live, aktifkan pemutar Home Assistant di **Pengaturan** MAXsi NVR.

Pemilih kamera tersedia di halaman add-on. Pemutar mencoba RTC dan MSE. Sumber Live juga mendukung JPEG jika cadangannya tersedia. Signaling, MSE, dan JPEG lewat Ingress Home Assistant. Untuk RTC, browser juga perlu menjangkau alamat dan port ICE yang diiklankan MAXsi NVR. Jika jalur RTC tidak tersambung, pemutar mencoba MSE.

Stream ditampilkan di panel **MAXsi NVR**. Pembuatan entitas `camera.*` di Home Assistant memerlukan integrasi tersendiri.

[Dokumentasi Ingress Home Assistant](https://developers.home-assistant.io/docs/apps/presentation/#ingress)
