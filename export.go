package main

import (
	"archive/zip"
	"fmt"
	"os"
)

func exportPublic(output string) error {
	files := []string{
		".dockerignore", ".gitignore", "Dockerfile", "README.md", "README.en.md", "repository.yaml", "cameras.example.json", "cameras.empty.json",
		".github/workflows/release.yml", "CHANGELOG.md",
		"compose.yaml", "compose.go2rtc.yaml", "go2rtc.example.yaml", "storage.example.yaml", "go.mod", "go.sum",
		"main.go", "saved_login.go", "saved_login_test.go", "recorder.go", "recorder_test.go", "discovery.go", "discovery_test.go",
		"live.go", "live_retry.go", "live_retry_test.go", "lan.go", "export.go", "camera_store.go", "camera_store_test.go", "storage_paths.go",
		"storage_policy.go", "relay.go", "relay_test.go",
		"users.go", "users_test.go", "index.html", "login.html", "locale.js", "live.js", "users.js", "dashboard.css",
		"playback.go", "playback_test.go", "playback.js",
		"backup.go", "backup_test.go", "backup.js",
		"ai.go", "ai_api.go", "ai_store.go", "ai_mqtt.go", "ai_worker.py", "ai.js", "ai_test.go",
		"weekly_schedule.go", "weekly-schedule.js",
		"telegram.go", "telegram_test.go", "home_assistant.go",
		"compose.ai-intel.yaml", "compose.ai-nvidia.yaml",
		"web_streams.go", "web_streams_test.go", "web_fmp4.go", "web_fmp4_test.go", "web_rtc.go", "watch.html",
		"home-assistant-addon/.gitignore", "home-assistant-addon/repository.yaml",
		"home-assistant-addon/maxsi_nvr/watch.js", "home-assistant-addon/maxsi_nvr/main.go",
		"home-assistant-addon/maxsi_nvr/Dockerfile",
		"home-assistant-addon/maxsi_nvr/config.yaml", "home-assistant-addon/maxsi_nvr/index.html",
		"home-assistant-addon/maxsi_nvr/panel.js", "home-assistant-addon/maxsi_nvr/panel.css",
		"home-assistant-addon/maxsi_nvr/DOCS.md", "home-assistant-addon/maxsi_nvr/main_test.go",
		"compose.ha-backend.yaml",
		"hacs.json", "custom_components/maxsi_nvr/__init__.py", "custom_components/maxsi_nvr/config_flow.py",
		"custom_components/maxsi_nvr/const.py", "custom_components/maxsi_nvr/manifest.json", "custom_components/maxsi_nvr/streams.py",
		"custom_components/maxsi_nvr/strings.json", "custom_components/maxsi_nvr/translations/en.json",
		"custom_components/maxsi_nvr/frontend/maxsi-nvr-card.js", "custom_components/maxsi_nvr/frontend/player.js",
		"custom_components/maxsi_nvr/frontend/detections.js", "custom_components/maxsi_nvr/frontend/live-grid.js",
		"custom_components/maxsi_nvr/brand/icon.png",
		"fonts/inter-v4.1.woff2", "fonts/Inter-OFL.txt",
		"docs/screenshots/dashboard.png", "docs/screenshots/dashboard.en.png",
		"testdata/cameras.json", "testdata/go2rtc.yaml", "testdata/storage-cameras.json",
		"testdata/storage-limit.json", "testdata/storage.yaml",
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	archive := zip.NewWriter(file)
	for _, name := range files {
		data, readErr := os.ReadFile(name)
		if readErr == nil {
			writer, createErr := archive.Create("maxsi-nvr/" + name)
			readErr = createErr
			if readErr == nil {
				_, readErr = writer.Write(data)
			}
		}
		if readErr != nil {
			_ = file.Close()
			_ = os.Remove(output)
			return readErr
		}
	}
	if err := archive.Close(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	fmt.Println(output)
	return nil
}
