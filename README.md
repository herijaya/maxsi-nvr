# MAXsi NVR

Dashboard localhost untuk melihat live kamera RTSP/RTSPS dan merekamnya ke file MKV. Dashboard menampilkan penggunaan disk, status perekaman, dan file terakhir per kamera. Perekaman bisa dimulai, dihentikan, dan dimulai ulang dari browser.

Server, relay RTSP, dan pengelola perekaman ditulis dalam Go. Antarmuka browser memakai HTML, CSS, dan JavaScript. FFmpeg menjalankan perekaman dan menghasilkan gambar Live dari relay internal. go2rtc juga dapat dipakai sebagai sumber opsional.

Untuk menambahkan kamera ke dashboard Home Assistant, pasang [integrasi dan kartu MAXsi NVR](#kartu-dashboard-home-assistant).

[![Buka MAXsi NVR di HACS](https://my.home-assistant.io/badges/hacs_repository.svg)](https://my.home-assistant.io/redirect/hacs_repository/?owner=herijaya&repository=maxsi-nvr&category=integration)

## Instalasi

Butuh Docker dengan Compose dan akses jaringan dari container ke kamera. Gunakan Linux dengan Docker Engine atau Windows/macOS dengan Docker Desktop dalam mode Linux containers. Komputer perekam dan Docker harus tetap menyala selama perekaman.

### Tambah kamera lewat dashboard

Untuk instalasi baru yang kosong, jalankan `CCTV_CONFIG_PATH=./cameras.empty.json docker compose up -d --build`. Buka <http://localhost:49180>, masuk dengan `admin` / `admin`, dan buka **Perekaman → Tambah kamera**. Isi **Nama**, **URL RTSP Record**, dan **URL RTSP Live**, lalu simpan. Gunakan stream utama untuk Record dan substream untuk Live. Misalnya kamera bernama `tamu` tampil dengan jalur `tamu-record` dan `tamu-live`. Kamera lama yang hanya punya satu URL tetap memakai URL lamanya untuk kedua fungsi.

Kamera baru mulai dengan **Rekam OFF** dan **Live OFF**. Di bagian **Penyimpanan rekaman**, pilih disk, lalu klik **Pilih folder** untuk membuka folder dan subfolder yang sudah ada. Untuk membuat folder baru, ketik namanya di **Folder induk**. Untuk kamera `tamu` dengan folder induk `rumah/depan`, dashboard membuat `rumah/depan/tamu/` di disk yang dipilih. Kamera, pilihan folder, dan kedua statusnya disimpan di SQLite pada volume Docker `camera-state`.

Klik **Edit kamera** untuk memuat nama, URL Record, URL Live, dan pengaturan penyimpanan. Pilih **Tampilkan URL** untuk melihat alamat sebelum mengeditnya. Perubahan nama atau folder yang mengubah lokasi penyimpanan berlaku untuk rekaman berikutnya. Rekaman lama tetap di folder asal. **Hapus kamera** meminta konfirmasi, menghentikan Rekam dan Live, lalu menghapus kamera dari daftar. Untuk kamera dari `cameras.json` atau go2rtc, ubah konfigurasi di sumbernya.

Di **Grup kamera**, pilih grup yang sudah ada, **Buat grup baru…**, atau **Tanpa grup**. Pemilih grup pada daftar kamera menyaring kartu dan menentukan kamera yang menerima perintah Rekam grup.

### Daftar kamera dari go2rtc

1. Tambahkan sumber kamera ke konfigurasi go2rtc seperti biasa.
2. Salin `storage.example.yaml` menjadi `storage.yaml`. Isi `api_url` dan `rtsp_url` dengan alamat go2rtc yang bisa dijangkau container. Jika go2rtc sudah berjalan di PC perekam, gunakan IP LAN PC tersebut dengan port API `1984` dan RTSP `8554`. Alamat `127.0.0.1` di container menunjuk kembali ke container.
3. Daftarkan disk secara manual di bagian `storage`. Kamera yang tidak memiliki pemetaan khusus masuk ke `default_storage`. Di bagian `devices`, pakai nama stream go2rtc sebagai kunci untuk menimpa disk, folder, grup, atau jadwal. Mount disk tambahan sesuai contoh di bagian migrasi.
4. Tambahkan pengaturan ini ke `.env`:

   ```dotenv
   CCTV_CONFIG_MODE=go2rtc
   CCTV_CONFIG_PATH=./storage.yaml
   ```

5. Jalankan `docker compose up -d --build` dan buka <http://localhost:49180>. Kalau memakai relay opsional di paket ini, salin juga `go2rtc.example.yaml` ke `go2rtc.yaml` lalu gunakan `docker compose -f compose.yaml -f compose.go2rtc.yaml up -d --build` dengan alamat `go2rtc` seperti contoh.

Daftar kamera dimuat saat dashboard mulai dan dicek ulang setiap 30 detik. Setelah stream baru muncul di go2rtc, kamera itu akan ikut muncul di dashboard dalam siklus berikutnya. Kamera baru default **OFF** dan bisa dinyalakan dari dashboard. Stream dengan nama seperti `pintu-live`, `pintu_live`, atau `pintulive` dipakai sebagai substream Live jika ada pasangan `pintu`. Gunakan `live_stream` untuk nama substream khusus atau `ignore: true` untuk menyembunyikan stream. Untuk perubahan `storage.yaml`, buat ulang container agar pemetaan disk yang baru dipakai.

### Daftar kamera manual

1. Salin `cameras.example.json` menjadi `cameras.json` di folder ini. Hapus pengaturan mode dan path go2rtc dari `.env` jika sebelumnya memakai discovery.
2. Isi `id`, `label`, dan URL RTSP/RTSPS. Perekaman semua kamera berhenti saat aplikasi mulai, kecuali yang sengaja diberi `"auto_start": true`. Contoh yang disertakan menggunakan alamat dokumentasi.
3. Jalankan `docker compose up -d --build` dari folder ini.
4. Buka <http://localhost:49180> dan masuk dengan username `admin` dan password `admin`. **Rekam ON/OFF** mengatur perekaman, sedangkan **Live ON/OFF** mengatur pratinjau saat tampilan Live dibuka. Setiap tombol OFF menghentikan auto-reconnect untuk fungsi tersebut. **Ulang rekam** hanya berlaku pada perekaman yang sudah ON.

Paket ini menjalankan FFmpeg di container. URL dapat mengarah langsung ke kamera atau relay RTSP yang dapat dijangkau dari container. Alamat `127.0.0.1` pada URL RTSP menunjuk ke container tersebut.

## Live

Buka tab **Live**. Setiap halaman menampilkan maksimal enam kamera. Gunakan **Sebelumnya** dan **Berikutnya** untuk pindah halaman. Gunakan **Tambah halaman**, pilih kamera dari daftar, lalu klik **Tambah kamera**. Tombol **Lepas** mengeluarkan kamera dari halaman tanpa mengubah perekamannya. Susunan halaman tersimpan di browser.

Thumbnail Live memutar video tanpa audio dari relay internal. Tiap thumbnail mencoba WebRTC, lalu MSE. Jika kedua jalur video gagal, pratinjau JPEG dibaca dari relay yang sama. Di mode manual, isi `live_url` bila kamera menyediakan substream yang lebih ringan. Jika substream tidak tersedia, Live memakai URL perekaman.

Pilih **Open live player** pada kamera untuk membuka kontrol video bawaan browser dan menampilkan kamera itu dalam layar penuh. Pemutar mencoba WebRTC untuk sumber H.264 dan beralih ke MSE ketika WebRTC gagal. Untuk H.265, relay melengkapi parameter MP4 dari paket kamera dan mengemasnya sebagai `hvc1` tanpa enkode ulang. Jika WebRTC dan MSE video gagal di browser, pemutar Live menampilkan pratinjau JPEG. Gunakan **Full screen grid** untuk memperbesar seluruh halaman kamera Live.

## Login tersimpan

Centang **Remember login in this browser** ketika masuk. Saat kembali ke halaman login, klik **Continue** untuk memakai login tersimpan selama 30 hari sejak penyimpanan. MAXsi NVR memakai token perangkat dan menyimpan sidik token di server. Tombol **Delete** mencabut akses tersimpan untuk browser tersebut. Perubahan pada akun atau pemulihan backup juga membuat token lama kedaluwarsa.

## Bahasa antarmuka

MAXsi NVR memakai English secara bawaan. Pilih **Bahasa Indonesia** di **Settings → Display language** atau dari halaman login. Pilihan disimpan di browser yang digunakan.

## Notifikasi Telegram

Superadmin dapat membuka **Pengaturan → Notifikasi Telegram**, mengisi token bot dari [BotFather](https://t.me/BotFather) dan Chat ID, lalu menyimpan dan mengirim pesan uji. Buka chat bot dengan `/start` atau tambahkan bot ke grup tujuan terlebih dahulu.

Aktifkan sakelar utama dan pilih peringatan kamera offline, hasil deteksi AI, atau keduanya. Pemeriksaan offline memakai relay yang aktif dan memeriksa keterjangkauan RTSP untuk kamera aktif tanpa relay. Satu pesan dikirim setelah dua pemeriksaan gagal. Deteksi mengirim pesan teks dari kejadian AI yang sudah tercatat, maksimal satu per kamera dan jenis objek per menit. Saat sakelar utama OFF, pemeriksaan offline dan pengiriman otomatis berhenti.

## Deteksi AI

Buka **Deteksi AI** sebagai superadmin dan unggah model ONNX YOLOv8n atau YOLO11n deteksi COCO. Paket publik berisi runtime CPU, sedangkan file model disiapkan secara terpisah. Contoh ekspor FP32 dengan output deteksi mentah menggunakan [Ultralytics CLI](https://docs.ultralytics.com/modes/export/).

```sh
yolo export model=yolov8n.pt format=onnx imgsz=640 opset=17 nms=False half=False
```

Buka ikon **Deteksi AI** pada kartu kamera atau pilih kamera dan klik **Atur deteksi** di halaman **Deteksi AI**. Pada modal pengaturan, pilih objek dan masa simpan snapshot dalam hari. Aktifkan deteksi lalu simpan. Secara bawaan, snapshot beranotasi tersimpan di folder `<nama-kamera>-deteksi` di samping folder rekaman kamera. Pilih **Pilih folder sendiri** untuk memakai disk dan folder induk lain. Snapshot terhapus saat mencapai masa simpan, yang diatur terpisah dari video. Superadmin dapat melihat semua riwayat. Pengguna biasa membuka **Riwayat deteksi** dari menu setelah **Playback**, dengan akses berdasarkan grup. Rekaman dan siaran memiliki sakelar masing-masing.

Gunakan sakelar **Sistem Deteksi AI** untuk menghentikan atau melanjutkan seluruh deteksi. Saat OFF, proses AI dan pengiriman MQTT deteksi berhenti. Riwayat tetap bisa dibuka dan mengikuti masa simpan tiap kamera. Saat ON, kamera yang deteksinya diaktifkan kembali diproses sesuai pengaturannya.

Untuk setiap kamera, **Jadwal deteksi** dapat membatasi AI ke hari dan jam yang dipilih. Jadwal memakai zona waktu NVR. Contohnya, Senin 22:00–06:00 berlangsung sampai Selasa pukul 06:00. Isi 00:00–00:00 untuk sepanjang hari. Kamera dengan deteksi ON dan jadwal mingguan OFF dapat mendeteksi kapan saja.

Deteksi membaca substream Live melalui relay internal. Pemeriksaan gerakan mengambil dua frame per detik. Runtime dimuat saat ada gerakan dan dihentikan ketika kamera terakhir yang memakai AI dimatikan. Bekas snapshot tetap tersedia sesuai masa simpan.

Profil `Otomatis` mencoba GPU yang dipasang sebelum CPU. Untuk Intel, host memerlukan driver yang menyediakan `/dev/dri`. Untuk NVIDIA, host memerlukan driver dan NVIDIA Container Toolkit. Tambahkan `-f compose.override.yaml` pada perintah yang sesuai jika instalasi memakai override lokal untuk mount disk.

```sh
docker compose -f compose.yaml -f compose.ai-intel.yaml up -d --build
docker compose -f compose.yaml -f compose.ai-nvidia.yaml up -d --build
```

Pada perangkat NVIDIA yang mendukung TensorRT 10.9, tambahkan `CCTV_NVIDIA_AI_RUNTIME=nvidia-tensorrt` sebelum perintah profil NVIDIA untuk memasang backend tersebut. Pilih backend yang tersedia dari dashboard.

MQTT opsional. Setelah broker diatur, aplikasi menerbitkan JSON berisi kamera, kelas objek, skor, waktu, dan URL snapshot relatif pada `<awalan>/<id-kamera>/detection` dengan QoS 1. URL snapshot mengikuti izin akun dashboard. Snapshot tetap tersimpan jika broker tidak terjangkau.

Backup konfigurasi mencakup pengaturan AI dan MQTT. Semua sakelar deteksi kembali OFF setelah restore. Model dan snapshot perlu disalin terpisah ketika migrasi.

## Konfigurasi lokal

- Rekaman disimpan di `recordings/<id>/` secara default. Untuk menggunakan disk lain, buat file `.env` di folder ini, misalnya `CCTV_RECORDINGS=/mnt/disk/cctv` atau `CCTV_RECORDINGS=D:/CCTV`. Pastikan disk terpasang dan folder tersedia sebelum menjalankan aplikasi.
- Jika port bentrok, tambahkan misalnya `CCTV_PORT=49182` di `.env`. Dashboard hanya menerima akses dari browser di PC perekam.

Klik ikon **Bagikan** pada kartu kamera untuk menyalin alamat RTSP **Rekam** atau **Live**. Alamat dilindungi dengan kredensial per keluaran. Rekam OFF atau Live OFF memutus klien pada keluaran yang bersangkutan. Relay menerima RTSP melalui TCP.

Docker memublikasikan RTSP pada `127.0.0.1:49181` secara default. Untuk perangkat di LAN, atur `CCTV_RELAY_BIND` dan `CCTV_RELAY_HOST` ke IP LAN PC perekam dalam `.env`. Gunakan `CCTV_RELAY_PORT` jika port publik perlu diganti.
- Setel `CCTV_USERNAME` dan `CCTV_PASSWORD` di `.env` untuk menentukan akun superadmin saat database pertama kali membuat akun. Setelah itu, kelola akun dan kata sandi dari menu **Pengguna**.

Di menu **Pengguna**, superadmin dapat menambah atau menonaktifkan akun dan memilih grup kamera untuk tiap akun. Akun grup hanya bisa membuka **Live** dan **Playback** untuk kamera yang ditugaskan. Superadmin mengelola kamera, penyimpanan, dan tautan Bagikan.

Di modal **Bagikan**, pilih sumber **Live** atau **Rekam** untuk melihat alamat RTSP, WebRTC, MSE, dan playlist HLS. Pilihan Rekam menayangkan sumber perekaman saat ini. Untuk file lama, buka menu **Playback**. WebRTC memerlukan sumber H.264. MSE dan HLS menggunakan segmen video fMP4 dari relay yang sama. Untuk WebRTC lewat LAN, isi `CCTV_WEBRTC_IP` dengan IP host yang dapat dijangkau browser dan buka UDP `49183` pada jaringan yang dipakai. Port dapat disetel lewat `CCTV_WEBRTC_PORT`. Tautan web memuat kunci akses siaran.

Klik **Ganti kunci web** untuk mencabut tautan WebRTC, MSE, dan HLS lama dari sumber yang dipilih. Kunci baru tersimpan di database. Alamat RTSP dan kunci sumber lainnya tetap bisa dipakai.

## Kartu dashboard Home Assistant

Menu **Settings → Apps → MAXsi NVR** adalah halaman add-on panel sidebar. Untuk memasang kartu dashboard, mulai dari HACS atau Marketplace.

1. Buka badge HACS di atas, atau tambahkan `https://github.com/herijaya/maxsi-nvr` di **HACS → ⋮ → Custom repositories** sebagai **Integration**. Di Home Assistant 2026.11 ke atas, gunakan **Settings → Marketplace**. Klik **Download** untuk **MAXsi NVR**. Untuk pemasangan manual, salin `custom_components/maxsi_nvr/` ke folder konfigurasi Home Assistant sampai `/config/custom_components/maxsi_nvr/manifest.json` tersedia.
2. Mulai ulang Home Assistant. Buka **Settings → Devices & services → Add integration → MAXsi NVR**, atau [buka formulir konfigurasi MAXsi NVR](https://my.home-assistant.io/redirect/config_flow_start/?domain=maxsi_nvr). Isi alamat LAN NVR di **MAXsi NVR address**. Jika NVR hanya mendengarkan di loopback, jalankan `compose.ha-backend.yaml` dengan `CCTV_HA_BIND` berisi alamat LAN NVR dan port `49180`, serta `CCTV_HA_CLIENT` berisi IP Home Assistant.
3. Di **Named streams**, masukkan pemetaan nama ke tautan lengkap **WebRTC** dari **Bagikan**. Pilih **Live** atau **Rekam** saat menyalin tautan. Contohnya `maxsics_live: "TAUTAN_WEBRTC_LIVE"` dan `maxsics_record: "TAUTAN_WEBRTC_REKAM"`. Nama itu bisa dipakai ulang di beberapa kartu.
4. Di dashboard Home Assistant, buka mode edit, tambah kartu **Manual**, lalu masukkan YAML berikut.

```yaml
type: custom:maxsi-nvr-card
stream: maxsics_live
mode: webrtc,mse
```

Gunakan `mode: webrtc` atau `mode: mse` untuk memilih satu protokol. Kartu memakai relay MAXsi dengan autentikasi Home Assistant dan tersedia untuk administrator. Tautan bertanda tangan disimpan di setelan integrasi. Jika resource dashboard dikelola lewat YAML, tambahkan `/maxsi_nvr/maxsi-nvr-card.js` sebagai resource bertipe `module`.

[Add-on panel sidebar MAXsi NVR](home-assistant-addon/maxsi_nvr/DOCS.md) juga tersedia untuk instalasi yang memakai Ingress.

Untuk pemutar otomatis di Home Assistant, buka **Pengaturan → Home Assistant**, isi alamat Home Assistant (misalnya `http://192.168.1.20:8123`), lalu aktifkan dan simpan. Di modal **Bagikan**, pilih **Live** dan salin tautan **Home Assistant (Otomatis)** ke kartu **Webpage** di Home Assistant. Pemutar memakai relay MAXsi NVR dan mencoba RTC, MSE, lalu JPEG. Jika Home Assistant diakses lewat HTTPS, tautan MAXsi NVR juga harus memakai HTTPS. Penggantian kunci web Live juga mencabut tautan Home Assistant lama.

Untuk kartu **WebRTC Camera**, pilih sumber **Live** atau **Rekam** di modal **Bagikan** dan buka **Home Assistant · WebRTC Camera**. Gabungkan entri stream dari cuplikan **Konfigurasi go2rtc.yaml** ke bagian `streams` pada server go2rtc yang digunakan oleh [integrasi WebRTC Camera](https://github.com/AlexxIT/WebRTC). Muat ulang server go2rtc. Jika go2rtc dikelola integrasi tersebut, restart Home Assistant agar konfigurasi dibaca. Tambahkan kartu **Manual** di dashboard dan tempel **YAML kartu WebRTC Camera**. Jika kedua sumber dipakai, daftarkan keduanya dengan nama berbeda seperti `homegarasi_live` dan `homegarasi_record`. Aktifkan opsi cadangan MJPEG jika FFmpeg tersedia di mesin go2rtc. Kredensial relay ada di konfigurasi go2rtc saja.

Buka menu **Playback**, lalu telusuri disk dan folder atau pilih kamera untuk membuka folder rekamannya. Filter **Tanggal** menyaring berdasarkan tanggal di nama file, atau waktu perubahan file jika nama tidak memuat tanggal rekaman. Video dibuka di pemutar bawaan browser dengan tombol **Download** untuk menyimpan file asli. Akun grup hanya bisa membuka file dari folder kamera yang ditugaskan.

Menu **Backup & Restore** untuk superadmin menyediakan file JSON berisi konfigurasi kamera, akun, kebijakan disk, dan kunci berbagi. Simpan file itu secara privat karena memuat kredensial kamera dan kunci akses. Pulihkan file pada instalasi tujuan dan gunakan nama mount penyimpanan yang sesuai. Docker menjalankan ulang aplikasi setelah pemulihan. Semua kamera mulai OFF dan akun login mengikuti isi backup. File rekaman dan pengaturan host di `.env` disalin terpisah.
- `segment_seconds` menentukan target durasi tiap file. Saat video disalin tanpa encoding ulang, batas segmen mengikuti keyframe kamera.
- Jika `prune_start_percent` diisi angka, dashboard memeriksa pembersihan tiap 30 detik. Setelah pemakaian mencapai pemicu tersebut, segmen lama dipangkas menuju `prune_stop_percent`. Rekaman tetap berjalan dan segmen yang aktif dilindungi. File di luar folder kamera terdaftar tetap tersimpan. `null` atau `0` menonaktifkan pemangkasan berbasis kapasitas.
- **Simpan rekaman (hari)** berlaku per kamera. Nilai `0` berarti tanpa penghapusan berdasarkan umur. Batas kapasitas tetap bisa memangkas rekaman lebih awal. Rekaman dashboard yang kedaluwarsa diperiksa tiap jam. Untuk kamera dari file konfigurasi, gunakan `retention_days`.
- Buka menu **Penyimpanan**, lalu klik **Atur** pada disk untuk menentukan persentase mulai dan berhenti memangkas. Setelan dari dashboard tersimpan di SQLite dan menggantikan ambang di file konfigurasi untuk disk tersebut. Batas atas `0` menonaktifkan pemangkasan kapasitas pada disk itu. Aturan umur rekaman per kamera tetap berlaku.
- Untuk melihat perkiraan penghapusan, jalankan `docker compose exec cctv maxsi-nvr prune --dry-run`. Gunakan `prune --apply` untuk menjalankan pembersihan manual dengan ambang yang dikonfigurasi.
- Setelah mengedit konfigurasi, jalankan `docker compose up -d --force-recreate`. Untuk kamera dari file konfigurasi, `auto_start` mengatur perekaman awal dan `live_auto_start` mengatur Live awal. Keduanya default OFF. Untuk kamera dari formulir, kedua pengaturan dipertahankan saat restart.
- Status “Merekam” berarti sesi FFmpeg sudah menulis sebuah segmen. Log perekaman dan pruning bisa dibaca lewat `docker compose logs cctv`. Docker merotasi log tersebut secara otomatis.

## Migrasi dari instalasi lama

Jika sudah memakai go2rtc, arahkan `url` dan `live_url` ke relay yang dapat dijangkau container. Alternatifnya, gunakan layanan go2rtc opsional di paket ini. Salin `go2rtc.example.yaml` ke `go2rtc.yaml` lalu masukkan konfigurasi stream lokal. Di `cameras.json`, gunakan misalnya `rtsp://go2rtc:8554/pintu` dan `rtsp://go2rtc:8554/pintu-live`. Jalankan:

```sh
docker compose -f compose.yaml -f compose.go2rtc.yaml up -d --build
```

Atur `timezone` sesuai jadwal lama, misalnya `Asia/Jakarta`. Gunakan `group` untuk menamai grup kamera. Isikan `off_hours` untuk jadwal mati harian. Contoh `[{"from":"18:30","to":"07:00"}]` berlaku lintas tengah malam. Kamera yang ON kembali merekam di luar jam mati. Tombol OFF tetap menahan kamera sampai dinyalakan lagi atau aplikasi dimulai ulang.

Untuk beberapa disk, setel `storage` sebagai daftar disk. Urutan daftar menentukan prioritas pruning. Contoh konfigurasi:

```json
"storage": [
  {"name":"default","prune_start_percent":85,"prune_stop_percent":80},
  {"name":"arsip","prune_start_percent":85,"prune_stop_percent":80}
]
```

Gunakan `"storage":"arsip"` pada kamera yang menyimpan rekaman ke disk kedua. Untuk folder grup di disk tersebut, tambahkan misalnya `"folder":"toko"` pada kamera. Mount disk tambahan melalui `compose.storage.yaml`:

```yaml
services:
  cctv:
    volumes:
      - type: bind
        source: /mnt/disk-arsip/cctv
        target: /recordings/arsip
        bind:
          create_host_path: false
```

Jalankan dengan `docker compose -f compose.yaml -f compose.storage.yaml up -d --build`. Tambahkan juga `-f compose.go2rtc.yaml` bila menggunakan relay bawaan. Pastikan setiap disk host sudah terpasang sebelum menyalakan container. Pada storage bernama, recorder menunggu bila mount di dalam container tidak ada.

Nama rekaman lama seperti `pintu_2026-12-26_08-00-00.mkv` dikenali jika ID dan folder kamera sama. File lama ikut dihapus oleh pruning hanya jika disk disetel dengan `"prune_legacy_files":true`. Uji dahulu dengan folder uji dan satu atau dua kamera sebelum memindahkan perekaman atau penyimpanan produksi.

## Paket untuk repository publik

Jalankan `go run . export maxsi-nvr.zip` dari folder ini. Arsip dibuat dari daftar file aplikasi dan menyertakan konfigurasi contoh. Ekstrak ZIP dan gunakan folder `maxsi-nvr` sebagai root repository Git baru. Simpan `cameras.json`, `storage.yaml`, `go2rtc.yaml`, `.env`, dan rekaman di instalasi lokal.

Jika memperbarui instalasi dengan proyek Compose lama bernama `portable`, tambahkan `COMPOSE_PROJECT_NAME=portable` ke `.env` untuk memakai kembali volume database lama.
