# Changelog

## 0.2.13

- Start live MSE playback with short MP4 fragments, avoiding the wait for a complete HLS segment.
- Use this faster playback path in the Home Assistant camera card and Live Grid, including named Live and Record streams.
- Show a JPEG preview sooner when the browser cannot play an H.265 Live stream, and distinguish player failures from camera connectivity failures.

## 0.2.12

First tagged release of MAXsi NVR for self-hosted IP camera monitoring.

- **Cameras and Live**. Independent Live and Record RTSP sources, a shared relay, camera groups, clickable status filters, and quick previews. Live supports six cameras per page and full-screen viewing.
- **Recording and storage**. Segmented MKV recording without re-encoding, weekly schedules, retry backoff, per-camera retention, and per-disk cleanup thresholds.
- **Playback**. Browse and download original recordings. Previous, Next, and automatic advancement follow recording time within the selected folder and date filter.
- **AI detection**. Upload a compatible YOLOv8 or YOLO11 COCO ONNX model and select from eight supported objects. Configure per-camera schedules and snapshot retention. MQTT and Telegram notifications are optional.
- **Home Assistant**. View individual cameras, Live Grid, and detection history through the MAXsi NVR integration. The integration ZIP is included for manual installation.

This is the first tagged release and includes the features already available in the project.
