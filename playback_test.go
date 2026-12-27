package main

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlaybackListsAuthorizedFoldersAndServesRanges(t *testing.T) {
	root := t.TempDir()
	rec, err := newRecorder([]byte(`{"cameras":[
		{"id":"garasi","group":"gudang","folder":"luar","url":"rtsp://192.0.2.1/main"},
		{"id":"meja","group":"kantor","folder":"dalam","url":"rtsp://192.0.2.1/main"}
	]}`), root)
	if err != nil {
		t.Fatal(err)
	}
	writeFile := func(folder, name string) {
		t.Helper()
		if err := os.MkdirAll(folder, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, name), []byte("0123456789"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for index := 0; index <= playbackPageSize; index++ {
		writeFile(rec.byID["garasi"].output, fmt.Sprintf("garasi_2026-12-26_10-00-%02d.mkv", index))
	}
	writeFile(rec.byID["garasi"].output, "garasi_2026-12-25_10-00-00.mkv")
	writeFile(rec.byID["meja"].output, "meja_2026-12-26_10-00-00.mkv")
	writeFile(filepath.Join(root, "arsip"), "arsip_2026-12-26_10-00-00.mkv")
	foreign := filepath.Join(t.TempDir(), "raw.mp4")
	writeFile(filepath.Dir(foreign), filepath.Base(foreign))
	cameraFolder := rec.byID["garasi"].output
	if err := os.Symlink(foreign, filepath.Join(cameraFolder, "link.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(foreign), filepath.Join(root, "bypass")); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	app := &application{rec: rec, sessions: map[string]session{
		"admin": {expires: expires, access: userAccess{Superadmin: true}},
		"group": {expires: expires, access: userAccess{Groups: []cameraGroup{{ID: "gudang"}}}},
	}}
	call := func(who, method, endpoint string, query url.Values, byteRange string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+endpoint+"?"+query.Encode(), nil)
		if who != "" {
			req.AddCookie(sessionCookie(who, 3600))
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s: %d, want %d", method, endpoint, response.Code, status)
		}
		return response
	}
	query := url.Values{"disk": {"default"}}
	call("", "GET", "/api/playback/disks", query, "", 401)
	targets := call("group", "GET", "/api/playback/cameras", query, "", 200).Body.String()
	if !strings.Contains(targets, "luar/garasi") || strings.Contains(targets, "dalam/meja") {
		t.Fatal("camera filter exposed a camera outside the user's group")
	}
	list := call("group", "GET", "/api/playback/folder", query, "", 200).Body.String()
	if !strings.Contains(list, "luar") || strings.Contains(list, "dalam") || strings.Contains(list, "arsip") {
		t.Fatal("folder list did not respect group scope")
	}
	query.Set("folder", "luar/garasi")
	list = call("group", "GET", "/api/playback/folder", query, "", 200).Body.String()
	if !strings.Contains(list, "10-00-50") || strings.Contains(list, "10-00-00") || strings.Contains(list, "link.mp4") {
		t.Fatal("first page did not contain the latest files or exposed a link")
	}
	query.Set("page", "2")
	list = call("group", "GET", "/api/playback/folder", query, "", 200).Body.String()
	if !strings.Contains(list, "10-00-00") || !strings.Contains(list, `"page":2`) {
		t.Fatal("oldest recording was not accessible on the next page")
	}
	query.Del("page")
	query.Set("date", "2026-12-25")
	list = call("group", "GET", "/api/playback/folder", query, "", 200).Body.String()
	if !strings.Contains(list, "2026-12-25") || strings.Contains(list, "2026-12-26") || !strings.Contains(list, `"pages":1`) {
		t.Fatal("date filtering did not happen before pagination")
	}
	query.Set("date", "2026-99-99")
	call("group", "GET", "/api/playback/folder", query, "", 400)
	query.Del("date")
	query.Set("file", "garasi_2026-12-26_10-00-50.mkv")
	data := call("group", "GET", playbackFileURL, query, "bytes=1-3", 206)
	if data.Body.String() != "123" || data.Header().Get("Content-Range") != "bytes 1-3/10" || data.Header().Get("Content-Type") != "video/x-matroska" {
		t.Fatal("partial content is not usable by a media element")
	}
	query.Set("download", "1")
	data = call("group", "HEAD", playbackFileURL, query, "", 200)
	if data.Body.Len() != 0 || !strings.HasPrefix(data.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal("download did not return attachment headers")
	}
	query.Set("file", "link.mp4")
	call("admin", "GET", playbackFileURL, query, "", 404)
	query.Set("folder", "bypass")
	query.Set("file", "raw.mp4")
	call("admin", "GET", playbackFileURL, query, "", 404)
	query.Set("folder", "dalam/meja")
	query.Set("file", "meja_2026-12-26_10-00-00.mkv")
	call("group", "GET", playbackFileURL, query, "", 404)
	call("admin", "GET", playbackFileURL, query, "", 200)
	query.Set("folder", "arsip")
	query.Set("file", "arsip_2026-12-26_10-00-00.mkv")
	if call("admin", "GET", playbackFileURL, query, "", 200).Body.Len() != 10 {
		t.Fatal("legacy recording in an archive could not be downloaded")
	}
}
