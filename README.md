# MAXsi NVR

**Bahasa Indonesia** · [English](README.en.md)

MAXsi NVR merekam kamera IP melalui RTSP dan menyediakan dashboard untuk memantau siaran, memutar rekaman, serta mengatur penyimpanan. Aplikasi berjalan di komputer Anda dan dapat digunakan melalui browser.

- **Live** menampilkan hingga enam kamera per halaman dan mengelompokkannya berdasarkan grup.
- **Perekaman** menyimpan video ke MKV tanpa enkode ulang. Sakelar Live dan Rekam dapat diatur terpisah.
- **Playback** menelusuri rekaman berdasarkan disk, kamera, dan tanggal, serta menyediakan unduhan file asli.
- **[Deteksi AI](#deteksi-ai)** mendukung unggah model ONNX dan pemilihan objek serta jadwal per kamera.
- **Home Assistant** menampilkan siaran kamera dan [galeri riwayat deteksi](#tambah-galeri-deteksi) di dashboard. Keduanya memakai satu kunci integrasi.

![Dashboard MAXsi NVR dengan filter status kamera, ringkasan deteksi AI, dan daftar kamera empat kolom](docs/screenshots/dashboard.png)

*Pratinjau dashboard terbaru dengan data contoh.*

## Instalasi MAXsi NVR

Siapkan Docker dengan Compose, ruang penyimpanan, dan akses jaringan dari komputer perekam ke kamera. Gunakan Docker Engine di Linux atau Docker Desktop dalam mode Linux containers di Windows dan macOS.

1. [Unduh source ZIP](https://github.com/herijaya/maxsi-nvr/archive/refs/heads/main.zip) dan ekstrak, atau clone repositori.

   ```sh
   git clone https://github.com/herijaya/maxsi-nvr.git
   cd maxsi-nvr
   ```

2. Di folder yang berisi `compose.yaml`, buat konfigurasi kosong. Di Linux dan macOS, jalankan `cp cameras.empty.json cameras.json`. Di Windows PowerShell, jalankan `Copy-Item cameras.empty.json cameras.json`.
3. Jalankan MAXsi NVR.

   ```sh
   docker compose up -d --build
   ```

4. Buka [dashboard lokal](http://localhost:49180), masuk dengan `admin` / `admin`, lalu ganti kata sandi di **Users**. Pilih **Bahasa Indonesia** dari halaman login atau **Settings → Display language** jika diperlukan.

### Tambahkan kamera pertama

Di **Cameras**, klik **Add camera**. Masukkan nama, alamat **RTSP Record**, dan alamat **RTSP Live**. Biasanya stream utama dipakai untuk rekaman dan substream untuk pratinjau. Pilih grup, disk, folder induk, dan masa simpan sesuai kebutuhan. MAXsi NVR membuat subfolder berdasarkan nama kamera di lokasi yang dipilih.

Kamera baru dimulai dengan **Live OFF** dan **Record OFF**. Nyalakan fungsi yang ingin digunakan. Kolom **Urutan** mengatur posisi kamera di daftar dan tampilan Live. Buka **Share** pada kamera untuk menyalin alamat **RTSP**, **WebRTC**, **MSE**, **HLS**, atau YAML kartu Home Assistant.

Gunakan **Jadwal perekaman** saat menambah atau mengedit kamera untuk memilih hari dan jam rekam. Saat **Record ON**, kamera merekam dalam interval yang dipilih menurut zona waktu NVR. Jam selesai yang lebih awal berarti hari berikutnya. Gunakan `00:00–00:00` untuk satu hari penuh.

## Penyimpanan dan playback

Rekaman standar tersimpan di folder `recordings/`. Segmen berdurasi sekitar 15 menit. Batasnya mengikuti keyframe dari kamera. Untuk memindahkan lokasi default, buat file `.env` di folder proyek dan isi `CCTV_RECORDINGS` dengan path yang tersedia di komputer perekam.

Untuk memakai beberapa disk, buat konfigurasi Compose tambahan seperti ini. Pastikan folder host sudah tersedia.

```yaml
# compose.storage.yaml
services:
  cctv:
    volumes:
      - type: bind
        source: /mnt/disk-arsip/cctv
        target: /recordings/arsip
        bind:
          create_host_path: false
```

Tambahkan nama disk yang sama ke daftar `storage` di `cameras.json`, misalnya `"storage": [{"name": "arsip"}]`. Jalankan `docker compose -f compose.yaml -f compose.storage.yaml up -d`, lalu pilih **arsip** di pengaturan kamera.

Di **Storage**, tetapkan persentase mulai memangkas dan target akhirnya untuk setiap disk. Sebagai contoh, setelan 85% → 80% menghapus rekaman terlama saat disk mencapai 85% hingga pemakaian turun ke 80%. Perekaman terus berjalan selama pemangkasan. Setelan masa simpan tanggal berlaku per kamera, sedangkan batas kapasitas dapat memangkas rekaman lebih awal.

Untuk memasukkan rekaman MKV legacy dari folder kamera yang terdaftar, tambahkan `"prune_legacy_files": true` pada disk terkait di `cameras.json`, lalu mulai ulang MAXsi NVR. Rekaman legacy ikut dipangkas berdasarkan batas kapasitas disk.

Di **Playback**, pilih disk dan kamera, lalu buka file yang diinginkan. Pemutaran menggunakan kemampuan browser terhadap format dan codec rekaman. Unduh file asli jika browser tidak dapat memutarnya.

## Kartu dashboard Home Assistant

[![Buka MAXsi NVR di HACS](https://my.home-assistant.io/badges/hacs_repository.svg)](https://my.home-assistant.io/redirect/hacs_repository/?owner=herijaya&repository=maxsi-nvr&category=integration)

### Pasang integrasi

1. Di **HACS → Custom repositories**, tambahkan `https://github.com/herijaya/maxsi-nvr` sebagai **Integration**, kemudian unduh **MAXsi NVR**. Pada Home Assistant 2026.11 ke atas, gunakan **Settings → Marketplace**. Untuk pemasangan manual, unduh ZIP integrasi dari **Pengaturan → Home Assistant** di MAXsi NVR dan ekstrak ke folder konfigurasi Home Assistant sehingga tersedia `/config/custom_components/maxsi_nvr/manifest.json`.
2. Di MAXsi NVR, buka **Pengaturan → Home Assistant → Kunci integrasi Home Assistant**, klik **Buat kunci**, lalu **Salin**.
3. Mulai ulang Home Assistant. Buka **Settings → Devices & services → Add integration → MAXsi NVR** atau [buka formulir konfigurasi](https://my.home-assistant.io/redirect/config_flow_start/?domain=maxsi_nvr). Isi **MAXsi NVR address** dengan alamat LAN server NVR dan **Integration key** dengan kunci tadi.

### Hubungkan server di LAN

Instalasi standar menerbitkan dashboard ke loopback. Jika Home Assistant berada di perangkat lain dan server NVR memakai Linux, gunakan proxy khusus Home Assistant. Tambahkan dua nilai berikut ke `.env`, masing-masing dengan alamat perangkat Anda.

```dotenv
CCTV_HA_BIND=192.0.2.10:49180
CCTV_HA_CLIENT=192.0.2.20
```

`CCTV_HA_BIND` berisi alamat LAN server MAXsi NVR dan port dashboard. `CCTV_HA_CLIENT` berisi alamat IP Home Assistant. Jalankan proxy sesudah layanan MAXsi NVR berjalan.

```sh
docker compose -f compose.ha-backend.yaml up -d
```

Di Home Assistant, masukkan alamat yang sesuai sebagai **MAXsi NVR address**, misalnya `http://192.0.2.10:49180` untuk contoh di atas. Jika firewall host aktif, izinkan TCP ke port tersebut khusus dari alamat Home Assistant.

### Tambahkan kartu kamera

1. Di MAXsi NVR, pilih kamera → **Share**. Pilih **Live** atau **Record**, lalu klik **Copy Home Assistant YAML**.
2. Di dashboard Home Assistant, buka **Edit → Add card → Manual**, tempel YAML, lalu simpan.

```yaml
type: custom:maxsi-nvr-card
stream: garasi_live
mode: webrtc,mse
```

Daftar alias tersedia di **Pengaturan → Home Assistant → Nama stream untuk kartu**. Kartu mencoba WebRTC dan MSE. Stream Live dapat beralih ke pratinjau JPEG jika kedua mode video tidak dapat diputar. Untuk WebRTC dari perangkat lain, alamat yang diiklankan oleh MAXsi NVR harus dapat dijangkau browser pada port UDP WebRTC. Kartu tersedia untuk pengguna yang sudah masuk ke Home Assistant. Opsi visibilitas dashboard mengatur tampilan kartu dan tab. Jika resource dashboard dikelola lewat YAML, tambahkan `/maxsi_nvr/maxsi-nvr-card.js?v=0.2.12` sebagai resource bertipe `module`.

### Tambahkan kartu Live Grid

Tambahkan kartu **Manual** untuk menampilkan semua kamera. Gunakan pemilih grup di kartu untuk berpindah grup.

```yaml
type: custom:maxsi-nvr-liveall
```

Untuk membuat kartu khusus satu grup, tambahkan nama grup yang sama seperti di MAXsi NVR.

```yaml
type: custom:maxsi-nvr-liveall
group: sembako
```

Grid menampilkan maksimal enam kamera per halaman. Di HP, setiap kamera tampil dalam satu baris pada kedua orientasi. Di desktop, klik bagian atas kamera kecil untuk menjadikannya tampilan utama. Gunakan **Layar penuh** untuk memperbesar grid, atau jadikan grid satu-satunya kartu di tab bertipe **Panel** agar selalu tampil lebar.

### Tambah galeri deteksi

Kartu **Riwayat deteksi** menampilkan snapshot AI yang sudah tersimpan di MAXsi NVR. Pastikan integrasi Home Assistant sudah terhubung dan setidaknya satu kamera telah menghasilkan snapshot.

1. Di dashboard Home Assistant, pilih **Edit dashboard → Add card → Manual**.
2. Tempel YAML berikut, lalu simpan.

```yaml
type: custom:maxsi-nvr-detections
```

Galeri menampilkan **12 foto per halaman**, mulai dari deteksi terbaru. Gunakan filter kamera, objek, dan tanggal serta tombol **Sebelumnya** dan **Berikutnya**. Klik atau ketuk foto untuk memperbesar. Snapshot tetap disimpan dan dihapus sesuai masa simpan di MAXsi NVR.

#### Galeri lebar di desktop

Gunakan **Layar penuh** pada kartu untuk memperbesar galeri saat diperlukan. Untuk galeri yang selalu lebar, buka **Edit dashboard**, klik ikon pensil pada tab galeri, lalu pilih **Panel (1 card)** sebagai tipe tab. Sisakan kartu Riwayat deteksi sebagai satu-satunya kartu di tab itu. Di **Masonry**, satu kartu tetap menempati satu kolom. [Panduan Panel Home Assistant](https://www.home-assistant.io/dashboards/panel/)

Jika dashboard dikelola dengan YAML, tambahkan entri ini ke daftar `views`.

```yaml
- title: Riwayat deteksi
  path: riwayat-deteksi
  type: panel
  cards:
    - type: custom:maxsi-nvr-detections
```

## Deteksi AI

### Unggah model dan aktifkan deteksi

1. Masuk sebagai superadmin. Buka **Deteksi AI → Model dan runtime**. Untuk mengganti model saat deteksi aktif, matikan dulu sakelar **Sistem Deteksi AI**.
2. Pilih file `.onnx` berukuran maksimal **64 MiB**, lalu klik **Unggah model**. Gunakan model deteksi **YOLOv8 atau YOLO11 yang dilatih pada COCO**, misalnya **YOLOv8n** atau **YOLO11n**. Ekspor model dengan keluaran deteksi mentah dan tanpa NMS bawaan (`nms=False`). MAXsi NVR memvalidasi model sebelum menyimpannya.
3. Di **Deteksi per kamera**, pilih kamera, klik **Atur deteksi**, dan centang **Aktifkan deteksi**. Pilih minimal satu objek, lokasi penyimpanan snapshot, dan masa simpan. Aktifkan jadwal mingguan jika deteksi hanya perlu berjalan pada hari dan jam tertentu.
4. Simpan pengaturan kamera dan pastikan **Sistem Deteksi AI** menyala. Buka **Riwayat deteksi** untuk melihat snapshot yang telah tersimpan.

### Objek yang didukung

Pilih satu atau beberapa kelas berikut untuk masing-masing kamera. Model harus memakai susunan 80 kelas COCO. MAXsi NVR menyediakan delapan kelas berikut untuk pengaturan dan riwayat deteksi.

| Objek | ID kelas COCO (`class_id`) |
| --- | ---: |
| Manusia | 0 |
| Sepeda | 1 |
| Mobil | 2 |
| Motor | 3 |
| Bus | 5 |
| Truk | 7 |
| Kucing | 15 |
| Anjing | 16 |

### Runtime dan notifikasi

Profil Docker bawaan menjalankan deteksi di CPU. Untuk perangkat yang sesuai, gunakan `compose.ai-intel.yaml` untuk Intel OpenVINO atau `compose.ai-nvidia.yaml` untuk NVIDIA CUDA. Pilih backend di **Model dan runtime**. Backend **Auto** memakai akselerasi yang tersedia pada instalasi dan bisa memakai CPU jika akselerasi tidak tersedia. Pengiriman peristiwa melalui **MQTT** bersifat opsional.

## Fitur opsional

- **Akses pengguna**. Buat akun di **Users** dan beri akses ke grup kamera yang dipilih. Akun grup dapat melihat Live, Playback, dan riwayat deteksi yang diizinkan. Pengaturan sistem tersedia bagi superadmin.
- **Notifikasi Telegram**. Buka **Settings → Telegram notifications**, masukkan token bot dan Chat ID, lalu kirim pesan uji. Pilih notifikasi saat kamera offline, saat AI mendeteksi objek, atau keduanya.
- **Cadangan konfigurasi**. Gunakan **Backup & Restore** untuk menyimpan konfigurasi dan akun. Simpan file backup secara privat karena dapat memuat kredensial kamera dan kunci berbagi. Rekaman video tersimpan terpisah.

## Pemecahan masalah

| Gejala | Yang perlu diperiksa |
| --- | --- |
| Dashboard tidak bisa dibuka | Jalankan `docker compose ps` dan `docker compose logs cctv`. Pastikan port 49180 tersedia dan buka dashboard dari komputer perekam. |
| Kamera offline | Periksa alamat RTSP, kredensial kamera, dan akses jaringan dari server MAXsi. Pastikan fungsi Live atau Rekam sudah diaktifkan. |
| Home Assistant gagal terhubung | Periksa alamat LAN MAXsi NVR, status proxy, aturan firewall, serta kunci integrasi di **Configure**. |
| Kartu Home Assistant tidak dikenali | Pastikan integrasi sudah dikonfigurasi, lalu refresh dashboard. Periksa resource JavaScript di **Settings → Dashboards → Resources** jika diperlukan. |

Laporkan masalah melalui [GitHub Issues](https://github.com/herijaya/maxsi-nvr/issues). Sertakan versi, gejala, dan potongan log yang sudah disamarkan. Simpan kredensial kamera, kunci integrasi, dan tautan bertanda tangan secara privat.
