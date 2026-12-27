package main

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

const playbackFileURL = "/api/playback/file"
const playbackPageSize = 50

var recordingDate = regexp.MustCompile(`\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}`)

type playbackDisk struct {
	Name    string `json:"name"`
	Mounted bool   `json:"mounted"`
}

type playbackCamera struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Disk   string `json:"disk"`
	Folder string `json:"folder"`
}

type playbackFile struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified_at"`
}

type playbackFolder struct {
	Folders []string       `json:"folders"`
	Files   []playbackFile `json:"files"`
	Page    int            `json:"page"`
	Pages   int            `json:"pages"`
}

func playbackMIME(name string) string {
	if name == "" || strings.HasPrefix(name, ".") || filepath.Base(name) != name ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return ""
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mkv":
		return "video/x-matroska"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".ts":
		return "video/mp2t"
	default:
		return ""
	}
}

func (a *application) playbackDisks(w http.ResponseWriter, access userAccess) {
	result := make([]playbackDisk, 0, len(a.rec.cfg.Storages))
	for _, disk := range a.rec.cfg.Storages {
		if access.Superadmin || len(a.playbackFoldersForUser(disk.Name, access)) > 0 {
			result = append(result, playbackDisk{disk.Name, a.rec.storageMounted(disk.Name)})
		}
	}
	sendJSON(w, 200, result)
}

func (a *application) playbackFoldersForUser(disk string, access userAccess) []string {
	var folders []string
	for _, camera := range a.playbackCameras(access) {
		if camera.Disk == disk {
			folders = append(folders, camera.Folder)
		}
	}
	return folders
}

func (a *application) playbackCameras(access userAccess) []playbackCamera {
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	cameras := []playbackCamera{}
	for _, camera := range a.rec.cameras {
		if !access.allows(camera.Group) {
			continue
		}
		disk := camera.Storage
		root := a.rec.storagePath(disk)
		folder, err := filepath.Rel(root, camera.output)
		if err == nil && folder != "." && filepath.IsLocal(folder) && !a.rec.pointsToNamedDisk(disk, folder) {
			cameras = append(cameras, playbackCamera{camera.ID, camera.Label, disk, folder})
		}
	}
	return cameras
}

func playbackAccess(folders []string, parent string) (bool, []string) {
	files := slices.Contains(folders, parent)
	children := []string{}
	prefix := parent
	if prefix != "" {
		prefix += "/"
	}
	for _, folder := range folders {
		part, related := strings.CutPrefix(folder, prefix)
		if related && part != "" {
			child, _, _ := strings.Cut(part, "/")
			if !slices.Contains(children, child) {
				children = append(children, child)
			}
		}
	}
	slices.Sort(children)
	return files, children
}

func (a *application) playbackLocation(w http.ResponseWriter, r *http.Request, access userAccess) (disk, folder string, files bool, children []string, ok bool) {
	disk, folder = r.URL.Query().Get("disk"), r.URL.Query().Get("folder")
	if len(folder) > 4096 || strings.ContainsFunc(folder, unicode.IsControl) ||
		(folder != "" && (!filepath.IsLocal(folder) || folder == "." || filepath.Clean(folder) != folder)) ||
		a.rec.pointsToNamedDisk(disk, folder) ||
		!slices.ContainsFunc(a.rec.cfg.Storages, func(s storageConfig) bool { return s.Name == disk }) {
		sendJSON(w, 404, map[string]string{"error": "Folder rekaman tidak ditemukan"})
		return
	}
	children = []string{}
	files = access.Superadmin
	if !access.Superadmin {
		files, children = playbackAccess(a.playbackFoldersForUser(disk, access), folder)
		if !files && len(children) == 0 {
			sendJSON(w, 404, map[string]string{"error": "Folder rekaman tidak ditemukan"})
			return
		}
	}
	if !a.rec.storageMounted(disk) {
		sendJSON(w, 503, map[string]string{"error": "Disk rekaman belum terpasang"})
		return
	}
	return disk, folder, files, children, true
}

// Open each directory relative to the previous fd so a symlink cannot redirect the walk.
func openPlaybackDir(root, folder string) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(root, flags, 0)
	if err != nil {
		return nil, err
	}
	if folder != "" {
		for _, part := range strings.Split(folder, "/") {
			next, err := unix.Openat(fd, part, flags, 0)
			_ = unix.Close(fd)
			if err != nil {
				return nil, err
			}
			fd = next
		}
	}
	return os.NewFile(uintptr(fd), folder), nil
}

func (a *application) listPlaybackFolder(w http.ResponseWriter, r *http.Request, access userAccess) {
	filterDay := r.URL.Query().Get("date")
	if filterDay != "" {
		if _, err := time.Parse("2006-01-02", filterDay); err != nil {
			sendJSON(w, 400, map[string]string{"error": "Tanggal rekaman tidak valid"})
			return
		}
	}
	disk, folder, files, children, ok := a.playbackLocation(w, r, access)
	if !ok {
		return
	}
	result := playbackFolder{Folders: children, Files: []playbackFile{}, Page: 1, Pages: 1}
	if !files {
		sendJSON(w, 200, result)
		return
	}
	dir, err := openPlaybackDir(a.rec.storagePath(disk), folder)
	if err != nil {
		sendJSON(w, 404, map[string]string{"error": "Folder rekaman tidak ditemukan"})
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		sendJSON(w, 503, map[string]string{"error": "Isi folder tidak dapat dibaca"})
		return
	}
	type candidate struct{ name, date string }
	var names []candidate
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() && access.Superadmin && !strings.HasPrefix(name, ".") &&
			!a.rec.pointsToNamedDisk(disk, filepath.Join(folder, name)) {
			result.Folders = append(result.Folders, name)
		}
		if entry.Type().IsRegular() && playbackMIME(name) != "" {
			date := recordingDate.FindString(name)
			if date == "" {
				var info unix.Stat_t
				if unix.Fstatat(int(dir.Fd()), name, &info, unix.AT_SYMLINK_NOFOLLOW) == nil {
					date = time.Unix(info.Mtim.Sec, info.Mtim.Nsec).In(a.rec.tz).Format("2006-01-02_15-04-05")
				}
			}
			if filterDay == "" || strings.HasPrefix(date, filterDay+"_") {
				names = append(names, candidate{name, date})
			}
		}
	}
	slices.Sort(result.Folders)
	slices.SortFunc(names, func(a, b candidate) int {
		if order := strings.Compare(b.date, a.date); order != 0 {
			return order
		}
		return strings.Compare(b.name, a.name)
	})
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	result.Pages = max(1, (len(names)+playbackPageSize-1)/playbackPageSize)
	result.Page = min(max(1, page), result.Pages)
	start := (result.Page - 1) * playbackPageSize
	for _, entry := range names[start:min(len(names), start+playbackPageSize)] {
		var info unix.Stat_t
		if unix.Fstatat(int(dir.Fd()), entry.name, &info, unix.AT_SYMLINK_NOFOLLOW) == nil && info.Mode&unix.S_IFMT == unix.S_IFREG {
			result.Files = append(result.Files, playbackFile{entry.name, info.Size, time.Unix(info.Mtim.Sec, info.Mtim.Nsec)})
		}
	}
	sendJSON(w, 200, result)
}

func (a *application) servePlaybackFile(w http.ResponseWriter, r *http.Request, access userAccess) {
	disk, folder, files, _, ok := a.playbackLocation(w, r, access)
	if !ok {
		return
	}
	notFound := func() {
		sendJSON(w, 404, map[string]string{"error": "File rekaman tidak ditemukan"})
	}
	name := r.URL.Query().Get("file")
	contentType := playbackMIME(name)
	if !files || contentType == "" {
		notFound()
		return
	}
	dir, err := openPlaybackDir(a.rec.storagePath(disk), folder)
	if err != nil {
		notFound()
		return
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		notFound()
		return
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		notFound()
		return
	}
	w.Header().Set("Content-Type", contentType)
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	http.ServeContent(playbackResponse(w), r, name, time.Time{}, file)
}

// Apply a deadline per write so large transfers can continue while the client reads.
type playbackWriter struct{ http.ResponseWriter }

func (w playbackWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func playbackResponse(w http.ResponseWriter) playbackWriter {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
	return playbackWriter{w}
}

func (w playbackWriter) Write(p []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(30 * time.Second))
	return w.ResponseWriter.Write(p)
}
