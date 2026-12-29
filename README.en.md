# MAXsi NVR

[Bahasa Indonesia](README.md) · **English**

MAXsi NVR is a self-hosted network video recorder for IP cameras. It records RTSP streams and provides a browser dashboard for live monitoring, playback, and storage management.

- **[Cameras and Live](#cameras-live-and-recording)** with status filters, previews, groups, full-screen views, and a built-in RTSP relay.
- **[Recording](#cameras-live-and-recording)** to MKV without re-encoding, with independent controls and weekly schedules per camera.
- **[Storage and Playback](#storage-and-playback)** with multiple disks, automatic capacity cleanup, retention, sequential playback, and original downloads.
- **[AI detection](#ai-detection)** supports ONNX model uploads and per-camera object selection and schedules.
- **Home Assistant** displays live streams and a [detection history gallery](#add-a-detection-gallery) on the dashboard. Both use the same integration key.
- **[Accounts, notifications, and backups](#accounts-notifications-and-backups)** include group access, Telegram alerts, and configuration export and restore.

![MAXsi NVR dashboard with camera status filters, an AI detection summary, and a four-column camera list](docs/screenshots/dashboard.en.png)

*Latest dashboard preview with sample data.*

## Install MAXsi NVR

You need Docker with Compose, disk space for recordings, and network access from the recording host to your cameras. Use Docker Engine on Linux or Docker Desktop in Linux containers mode on Windows or macOS.

Find versioned source archives, the Home Assistant integration ZIP, and checksums on [GitHub Releases](https://github.com/herijaya/maxsi-nvr/releases).

1. [Download and extract the source ZIP](https://github.com/herijaya/maxsi-nvr/archive/refs/heads/main.zip), or clone the repository.

   ```sh
   git clone https://github.com/herijaya/maxsi-nvr.git
   cd maxsi-nvr
   ```

2. In the directory containing `compose.yaml`, create an empty camera configuration. On Linux or macOS, run `cp cameras.empty.json cameras.json`. In Windows PowerShell, run `Copy-Item cameras.empty.json cameras.json`.
3. Start MAXsi NVR.

   ```sh
   docker compose up -d --build
   ```

4. Open the [local dashboard](http://localhost:49180), sign in with `admin` / `admin`, and change the password under **Users**. English is the default. You can switch to Bahasa Indonesia on the sign-in page or under **Settings → Display language**.

### Run the prebuilt Docker image

[GitHub Packages](https://github.com/herijaya/maxsi-nvr/pkgs/container/maxsi-nvr) provides a CPU image for **Linux amd64**. Download and extract the release source ZIP and prepare `cameras.json` as in the installation steps above. Create `compose.image.yaml` next to `compose.yaml` with the following contents.

```yaml
services:
  cctv:
    image: ghcr.io/herijaya/maxsi-nvr:v0.2.13
```

Start Compose without building the image locally.

```sh
docker compose -f compose.yaml -f compose.image.yaml up -d --no-build
```

Use the tag that matches the source ZIP version. For the Intel or NVIDIA GPU detection profile, build from source with the corresponding Compose override.

### Add your first camera

Open **Cameras → Add camera**. Enter a name, the **RTSP Record** URL, and the **RTSP Live** URL. Use the main stream for recording and the substream for live preview when your camera provides both. Choose a group, disk, parent folder, and retention period as needed. MAXsi NVR creates a subfolder named after the camera in the selected location.

## Cameras, Live, and recording

- **Camera list**. Add, edit, or delete cameras and set their group and display order. Select a summary card to filter for cameras that are recording, have Live on or detection enabled, or are offline. Use **View** next to **Edit** for a preview. Deleting a camera stops its stream and recording. Existing recordings remain on disk.
- **Live**. Each group has pages of up to six cameras. Select a smaller tile to make it the main view. Open one camera or the whole grid in full screen. The player uses WebRTC or MSE based on compatibility and can fall back to a JPEG preview if video playback fails.
- **Relay**. MAXsi NVR shares a connection to the same RTSP source across viewers. Under **Share**, select **Live** or **Record** to get an RTSP, WebRTC, MSE, or HLS link or copy Home Assistant card YAML. Rotate signed web links with **Rotate web key**.
- **Recording**. New cameras start with **Live OFF** and **Record OFF**. Enable them independently. Video and audio from the Record stream are copied into MKV without re-encoding. Use **Recording schedule** to choose days and times in the NVR time zone. An earlier end time falls on the following day. Use `00:00–00:00` for a full day.
- **Reconnect**. Recording retries with increasing delays after the stream drops. Live has its own retry schedule and stops retrying automatically after several failures. Use **Try again** to retry from the player.

## Storage and playback

By default, recordings are stored in `recordings/`. Segments are about 15 minutes long, with cuts aligned to camera keyframes. To change the default location, create a `.env` file in the project directory and set `CCTV_RECORDINGS` to a path on the recording host.

For multiple disks, create a Compose override like the one below. Create the host directory before starting the container.

```yaml
# compose.storage.yaml
services:
  cctv:
    volumes:
      - type: bind
        source: /mnt/archive-disk/cctv
        target: /recordings/archive
        bind:
          create_host_path: false
```

Add the same disk name to the `storage` list in `cameras.json`, for example `"storage": [{"name": "archive"}]`. Run `docker compose -f compose.yaml -f compose.storage.yaml up -d`, then select **archive** in the camera settings.

### Keep each disk within its capacity targets

1. Open **Storage** and select **Configure** for the disk you want to manage.
2. Set two values. For example, start cleanup at **85%** and stop at **80%**, then save.
3. When usage reaches the upper threshold, MAXsi NVR deletes eligible recordings oldest first until usage falls to the target or there are no eligible files left. Recording continues during cleanup, and files currently being written are skipped.

- **Capacity thresholds** measure usage across the disk's entire filesystem, including space used by other applications. Cleanup deletes recognized recordings in registered camera folders. If other files take up most of the space, cleanup may fall short of the target. A fresh installation with the empty configuration starts with capacity cleanup disabled. Set the upper threshold to **0%** to turn it off again.
- **Retention** is set per camera. MAXsi NVR automatically removes its recordings after the configured number of days. **Unlimited** age-based retention still follows the disk's capacity policy.
- **Legacy recordings** can be included in capacity cleanup if their filenames match a supported legacy pattern and they are in registered camera folders. Add `"prune_legacy_files": true` to the corresponding disk in `cameras.json`, then restart MAXsi NVR.
- **AI snapshots** have their own storage location and retention period. Expired snapshots are removed according to that retention setting.

### Play and download recordings

In **Playback**, browse disks, folders, and files or use the camera picker and date filter. Open a recording in the player dialog. **Previous** and **Next** navigate recordings by time. When a video ends, the player continues with the next newer recording in the same folder and date filter.

Video and audio playback depend on the browser's codec support. **Download** provides the original file for opening in another player.

## Home Assistant dashboard cards

[![Open MAXsi NVR in HACS](https://my.home-assistant.io/badges/hacs_repository.svg)](https://my.home-assistant.io/redirect/hacs_repository/?owner=herijaya&repository=maxsi-nvr&category=integration)

### Install the integration

1. In **HACS → Custom repositories**, add `https://github.com/herijaya/maxsi-nvr` as an **Integration**, then download **MAXsi NVR**. On Home Assistant 2026.11 and later, use **Settings → Marketplace**. For manual installation, download the integration ZIP under **Settings → Home Assistant** in MAXsi NVR and extract it into your Home Assistant configuration directory so that `/config/custom_components/maxsi_nvr/manifest.json` exists.
2. In MAXsi NVR, open **Settings → Home Assistant → Home Assistant integration key**, select **Create key**, and click **Copy**.
3. Restart Home Assistant. Open **Settings → Devices & services → Add integration → MAXsi NVR**, or [open the setup form](https://my.home-assistant.io/redirect/config_flow_start/?domain=maxsi_nvr). Enter the NVR server's LAN address as **MAXsi NVR address** and paste the key into **Integration key**.

### Connect over the LAN

The default installation binds the dashboard to loopback. If Home Assistant runs on another device and your NVR runs on Linux, use the dedicated Home Assistant proxy. Set the following values in `.env`, using your devices' addresses.

```dotenv
CCTV_HA_BIND=192.0.2.10:49180
CCTV_HA_CLIENT=192.0.2.20
```

`CCTV_HA_BIND` is the MAXsi NVR server's LAN address and dashboard port. `CCTV_HA_CLIENT` is the Home Assistant device's IP address. Start the proxy after MAXsi NVR is running.

```sh
docker compose -f compose.ha-backend.yaml up -d
```

In Home Assistant, use the corresponding URL as **MAXsi NVR address**, for example `http://192.0.2.10:49180` for the addresses shown above. If the host firewall is enabled, allow TCP access to that port from the Home Assistant address.

### Add a camera card

1. In MAXsi NVR, select a camera and open **Share**. Choose **Live** or **Record**, then click **Copy Home Assistant YAML**.
2. In the Home Assistant dashboard, open **Edit → Add card → Manual**, paste the YAML, and save.

```yaml
type: custom:maxsi-nvr-card
stream: garage_live
mode: webrtc,mse
```

Find the available aliases under **Settings → Home Assistant → Stream names for dashboard cards**. Automatic mode tries MSE through the Home Assistant proxy first, then falls back to WebRTC when needed. Live streams can fall back to JPEG previews if neither video mode plays. For WebRTC from another device, the browser must be able to reach the advertised MAXsi NVR address on the WebRTC UDP port. The card is available to signed-in Home Assistant users. Dashboard visibility controls which cards and views are shown. If you manage dashboard resources in YAML, add `/maxsi_nvr/maxsi-nvr-card.js?v=0.2.13` as a `module` resource.

### Add a Live Grid card

Add a **Manual** card to show all cameras. Use the group selector on the card to switch groups.

```yaml
type: custom:maxsi-nvr-liveall
```

To dedicate a card to one group, set the group name used in MAXsi NVR.

```yaml
type: custom:maxsi-nvr-liveall
group: sembako
```

The grid shows up to six cameras per page. On phones, each camera gets its own row in both orientations. On desktop, select the upper part of a smaller tile to make it the main camera. Use **Full screen** to expand the grid, or make the grid the only card in a **Panel** view to keep it full width.

### Add a detection gallery

The **Detection history** card displays AI snapshots already saved in MAXsi NVR. Connect the Home Assistant integration and make sure at least one camera has captured a detection snapshot.

1. In the Home Assistant dashboard, select **Edit dashboard → Add card → Manual**.
2. Paste the following YAML and save.

```yaml
type: custom:maxsi-nvr-detections
```

The gallery shows **12 snapshots per page**, newest first. Filter by camera, object, or date and navigate with **Previous** and **Next**. Select a photo to enlarge it. MAXsi NVR stores the snapshots and removes them according to its retention settings.

#### Use a wider gallery on desktop

Select **Full screen** on the card to expand it temporarily. For a permanently wide gallery, select **Edit dashboard**, click the pencil icon on the gallery tab, and set its view type to **Panel (1 card)**. Keep Detection history as the only card in that view. In **Masonry**, a single card still occupies one column. [Home Assistant Panel view guide](https://www.home-assistant.io/dashboards/panel/)

For a YAML-managed dashboard, add this entry to the `views` list.

```yaml
- title: Detection history
  path: detection-history
  type: panel
  cards:
    - type: custom:maxsi-nvr-detections
```

## AI detection

### Upload a model and enable detection

1. Sign in as a superadmin and open **AI Detection → Model and runtime**. To replace a model while detection is active, turn off the **AI Detection System** switch first.
2. Choose an `.onnx` file up to **64 MiB** and select **Upload model**. Use a **COCO-trained YOLOv8 or YOLO11 detection model**, such as **YOLOv8n** or **YOLO11n**. Export the model with raw detection output and embedded NMS disabled (`nms=False`). MAXsi NVR validates the model before saving it.
3. Under **Per-camera detection**, choose a camera, select **Configure detection**, and enable detection. Select at least one object, a snapshot storage location, and a retention period. Enable the weekly schedule to restrict detection to specific days and times.
4. Save the camera settings and make sure **AI Detection System** is on. Open **Detection history** to see saved snapshots.

### Supported objects

Select one or more of the following classes for each camera. The model must use the standard 80-class COCO layout. MAXsi NVR exposes these eight classes in detection settings and history.

| Object | COCO class ID (`class_id`) |
| --- | ---: |
| Person | 0 |
| Bicycle | 1 |
| Car | 2 |
| Motorcycle | 3 |
| Bus | 5 |
| Truck | 7 |
| Cat | 15 |
| Dog | 16 |

### Runtime and notifications

The default Docker profile runs detection on the CPU. For compatible hardware, use `compose.ai-intel.yaml` for Intel OpenVINO or `compose.ai-nvidia.yaml` for NVIDIA CUDA. Choose the backend under **Model and runtime**. **Auto** uses acceleration available in the installation and can fall back to the CPU.

Detection checks for motion before running the model. Detected objects are marked with a box on the snapshot. Browse **Detection history** and filter by camera, object, or date. Save snapshots alongside camera recordings or choose a separate disk and folder.

Enable **Send detections to MQTT** to publish events to your broker. The topic format is `<prefix>/<camera_id>/detection`. With the prefix `maxsi-nvr`, subscribe to `maxsi-nvr/+/detection` for all cameras. The JSON payload includes `camera_id`, `class_id`, `object`, `score`, `timestamp`, and the `snapshot` path.

## Accounts, notifications, and backups

- **User access**. Create accounts under **Users** and grant access to selected groups. Group accounts can see permitted live streams, recordings, and detection history. Superadmins manage cameras, storage, settings, and accounts.
- **Language and sign-in**. The dashboard is available in English and Indonesian. Change the language on the sign-in page or under **Settings**. The sign-in page can remember or clear a saved login and show the password on request.
- **Telegram notifications**. Under **Settings → Telegram notifications**, enter a bot token and chat ID, save, and send a test message. Choose camera offline alerts, AI detection notifications, or both.
- **Configuration backups**. **Backup & Restore** saves cameras, accounts, disk policies, AI settings, and sharing keys in a configuration file. Keep this file private because it can contain credentials. Back up recordings, snapshots, and the ONNX model separately.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| The dashboard does not open | Run `docker compose ps` and `docker compose logs cctv`. Check that port 49180 is available and open the dashboard on the recording host. |
| A camera is offline | Check the RTSP URL, camera credentials, and network access from the MAXsi NVR server. Enable Live or Record for the camera. |
| Home Assistant cannot connect | Check the MAXsi NVR LAN address, proxy status, firewall rule, and integration key under **Configure**. |
| Home Assistant does not recognize the card | Set up the integration and refresh the dashboard. Check the JavaScript resource under **Settings → Dashboards → Resources** if needed. |

Report problems through [GitHub Issues](https://github.com/herijaya/maxsi-nvr/issues). Include the version, symptoms, and relevant log excerpts with sensitive values removed. Keep camera credentials, integration keys, and signed links private.
