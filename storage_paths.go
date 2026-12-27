package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

func recordingParent(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if len(value) > 240 || strings.ContainsFunc(value, unicode.IsControl) {
		return "", errors.New("Nama folder terlalu panjang atau tidak valid")
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." || strings.TrimRight(part, " .") != part ||
			strings.ContainsAny(part, `<>:"\|?*`) {
			return "", errors.New("Pilih folder relatif di dalam disk, misalnya rumah/depan")
		}
	}
	return value, nil
}

func cameraDirectoryName(label string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || unicode.IsControl(r) {
			return '-'
		}
		return r
	}, label)
	name = strings.Trim(name, " .")
	if name == "" {
		return "kamera"
	}
	return name
}

func (r *recorder) pointsToNamedDisk(disk, folder string) bool {
	if disk != "default" {
		return false
	}
	first, _, _ := strings.Cut(folder, "/")
	for _, storage := range r.cfg.Storages {
		if storage.Name != "default" && strings.EqualFold(first, storage.Name) {
			return true
		}
	}
	return false
}

func (r *recorder) prepareCameraDirectory(candidate *camera, access userAccess) error {
	if !r.storageMounted(candidate.Storage) {
		return errors.New("Disk rekaman belum terpasang")
	}
	destination := filepath.ToSlash(filepath.Join(candidate.Folder, filepath.Base(candidate.output)))
	if r.pointsToNamedDisk(candidate.Storage, destination) {
		return errors.New("Pilih disk tersebut dari daftar Disk")
	}
	for _, other := range r.cameras {
		if other.ID == candidate.ID {
			continue
		}
		if strings.EqualFold(other.output, candidate.output) {
			return errors.New("Folder rekaman itu sudah digunakan kamera lain")
		}
		if !access.allows(other.Group) {
			left := strings.ToLower(other.output) + string(filepath.Separator)
			right := strings.ToLower(candidate.output) + string(filepath.Separator)
			if strings.HasPrefix(left, right) || strings.HasPrefix(right, left) {
				return errors.New("Folder rekaman tidak tersedia")
			}
		}
	}
	if !access.Superadmin {
		dir, err := openPlaybackDir(r.storagePath(candidate.Storage), destination)
		if err == nil {
			entries, readErr := dir.ReadDir(-1)
			_ = dir.Close()
			if readErr != nil || slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
				return entry.Type().IsRegular() && playbackMIME(entry.Name()) != ""
			}) {
				return errors.New("Folder berisi rekaman lama. Pilih folder baru atau hubungi superadmin")
			}
		}
	}
	if err := safeDirectory(r.root, candidate.output); err != nil {
		return errors.New("Folder rekaman tidak dapat dibuat atau dibuka")
	}
	return nil
}

func (a *application) listStorageFolders(w http.ResponseWriter, r *http.Request, disk string, access userAccess) {
	parent, err := recordingParent(r.URL.Query().Get("parent"))
	if err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if a.rec.pointsToNamedDisk(disk, parent) {
		sendJSON(w, 400, map[string]string{"error": "Pilih disk tersebut dari daftar Disk"})
		return
	}
	for _, storage := range a.rec.cfg.Storages {
		if storage.Name == disk {
			if !a.rec.storageMounted(disk) {
				sendJSON(w, 503, map[string]string{"error": "Disk belum terpasang"})
				return
			}
			if !access.Superadmin {
				sendJSON(w, 200, a.groupFolders(disk, parent, access))
				return
			}
			root := filepath.Join(a.rec.storagePath(disk), parent)
			resolved, err := filepath.EvalSymlinks(root)
			switch {
			case os.IsNotExist(err):
				sendJSON(w, 404, map[string]string{"error": "Folder tidak ditemukan"})
				return
			case err != nil:
				sendJSON(w, 503, map[string]string{"error": "Folder tidak dapat dibuka"})
				return
			case resolved != root:
				sendJSON(w, 403, map[string]string{"error": "Tautan folder tidak bisa dibuka dari sini"})
				return
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				sendJSON(w, 503, map[string]string{"error": "Daftar isi folder tidak dapat dibaca"})
				return
			}
			folders := make([]string, 0)
			for _, entry := range entries {
				folder := filepath.ToSlash(filepath.Join(parent, entry.Name()))
				if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && !a.rec.pointsToNamedDisk(disk, folder) {
					folders = append(folders, folder)
				}
			}
			sendJSON(w, 200, folders)
			return
		}
	}
	sendJSON(w, 404, map[string]string{"error": "Disk tidak ditemukan"})
}

func (a *application) groupFolders(disk, parent string, access userAccess) []string {
	prefix := parent
	if prefix != "" {
		prefix += "/"
	}
	folders := []string{}
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	for _, camera := range a.rec.cameras {
		if camera.Storage != disk || !access.allows(camera.Group) {
			continue
		}
		remaining, underParent := strings.CutPrefix(camera.Folder, prefix)
		if underParent && remaining != "" {
			child, _, _ := strings.Cut(remaining, "/")
			folder := prefix + child
			if !slices.Contains(folders, folder) {
				folders = append(folders, folder)
			}
		}
	}
	slices.Sort(folders)
	return folders
}
