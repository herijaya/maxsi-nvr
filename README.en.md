# MAXsi NVR

[Bahasa Indonesia](README.md) · **English**

MAXsi NVR is a self-hosted network video recorder for IP cameras. It records RTSP streams and provides a browser dashboard for live monitoring, playback, and storage management.

- **Live** displays up to six cameras per page and organizes them by camera group.
- **Recording** saves video to MKV without re-encoding. Live and Record can be enabled independently.
- **Playback** lets you browse recordings by disk, camera, and date, and download the original files.
- **[AI detection](#ai-detection)** supports ONNX model uploads and per-camera object selection and schedules.
- **Home Assistant** displays live streams and a [detection history gallery](#add-a-detection-gallery) on the dashboard. Both use the same integration key.

![MAXsi NVR dashboard with camera status filters, an AI detection summary, and a four-column camera list](docs/screenshots/dashboard.en.png)

*Latest dashboard preview with sample data.*

## Install MAXsi NVR

You need Docker with Compose, disk space for recordings, and network access from the recording host to your cameras. Use Docker Engine on Linux or Docker Desktop in Linux containers mode on Windows or macOS.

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

### Add your first camera

Open **Cameras → Add camera**. Enter a name, the **RTSP Record** URL, and the **RTSP Live** URL. Use the main stream for recording and the substream for live preview when your camera provides both. Choose a group, disk, parent folder, and retention period as needed. MAXsi NVR creates a subfolder named after the camera in the selected location.

New cameras start with **Live OFF** and **Record OFF**. Enable the functions you want. The **Order** field controls where the camera appears in the camera list and Live view. Open **Share** on a camera to copy its **RTSP**, **WebRTC**, **MSE**, or **HLS** link, or its Home Assistant card YAML.

Use **Recording schedule** when adding or editing a camera to select recording days and times. When **Record** is on, the camera records during the selected windows in the NVR time zone. An earlier end time falls on the following day. Use `00:00–00:00` for a full day.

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

Under **Storage**, set the usage threshold that triggers cleanup and the target usage for each disk. For example, 85% → 80% removes the oldest eligible recordings when the disk reaches 85% until usage falls to 80%. Recording continues during cleanup. Age-based retention is set per camera, and disk limits can remove older recordings sooner.

To include legacy MKV recordings in registered camera folders, add `"prune_legacy_files": true` to the corresponding disk in `cameras.json`, then restart MAXsi NVR. These recordings become eligible for capacity-based cleanup.

In **Playback**, select a disk and camera, then open a recording. Playback depends on the browser's support for the recording format and codecs. If the browser cannot play a recording, download the original file.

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

Find the available aliases under **Settings → Home Assistant → Stream names for dashboard cards**. The card tries WebRTC and MSE. Live streams can fall back to JPEG previews if neither video mode plays. For WebRTC from another device, the browser must be able to reach the advertised MAXsi NVR address on the WebRTC UDP port. The card is available to signed-in Home Assistant users. Dashboard visibility controls which cards and views are shown. If you manage dashboard resources in YAML, add `/maxsi_nvr/maxsi-nvr-card.js?v=0.2.12` as a `module` resource.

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

The default Docker profile runs detection on the CPU. For compatible hardware, use `compose.ai-intel.yaml` for Intel OpenVINO or `compose.ai-nvidia.yaml` for NVIDIA CUDA. Choose the backend under **Model and runtime**. **Auto** uses acceleration available in the installation and can fall back to the CPU. Publishing detection events over **MQTT** is optional.

## Optional features

- **User access**. Create accounts under **Users** and grant access to selected camera groups. Group accounts can see permitted live streams, recordings, and detection history. Superadmins can manage system settings.
- **Telegram notifications**. Under **Settings → Telegram notifications**, enter a bot token and chat ID, then send a test message. Choose camera offline alerts, AI detection notifications, or both.
- **Configuration backups**. Use **Backup & Restore** to save settings and accounts. Keep backups private because they may contain camera credentials and sharing keys. Video recordings are stored separately.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| The dashboard does not open | Run `docker compose ps` and `docker compose logs cctv`. Check that port 49180 is available and open the dashboard on the recording host. |
| A camera is offline | Check the RTSP URL, camera credentials, and network access from the MAXsi NVR server. Enable Live or Record for the camera. |
| Home Assistant cannot connect | Check the MAXsi NVR LAN address, proxy status, firewall rule, and integration key under **Configure**. |
| Home Assistant does not recognize the card | Set up the integration and refresh the dashboard. Check the JavaScript resource under **Settings → Dashboards → Resources** if needed. |

Report problems through [GitHub Issues](https://github.com/herijaya/maxsi-nvr/issues). Include the version, symptoms, and relevant log excerpts with sensitive values removed. Keep camera credentials, integration keys, and signed links private.
