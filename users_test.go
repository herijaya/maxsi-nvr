package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestUsersEnforceCameraGroupAccess(t *testing.T) {
	state := t.TempDir()
	store, err := openCameraStore(state)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	users, err := loadUsers(store, "admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := newRecorder([]byte("{}"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{port: "49181", routes: make(map[string]string)}
	app := &application{rec: rec, store: store, users: users, defaultStorage: "default",
		sessions: make(map[string]session), live: &liveViews{views: make(map[string]*view)}}
	type client struct {
		cookie *http.Cookie
		token  string
	}
	call := func(who client, method, path, body string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		if who.cookie != nil {
			req.AddCookie(who.cookie)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CCTV-Token", who.token)
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != code {
			t.Fatalf("%s %s: %d, want %d (%s)", method, path, res.Code, code, res.Body.String())
		}
		return res
	}
	signIn := func(credentials string) client {
		t.Helper()
		res := call(client{}, "POST", "/api/login", credentials, 200)
		who := client{cookie: res.Result().Cookies()[0]}
		res = call(who, "GET", "/api/status", "", 200)
		var body struct{ Token string }
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || body.Token == "" {
			t.Fatal("authenticated status did not return a token")
		}
		who.token = body.Token
		return who
	}
	cameraInput := func(name, group string) string {
		data, _ := json.Marshal(map[string]string{
			"name": name, "group": group, "folder": group, "url": "rtsp://192.0.2.10/main", "live_url": "rtsp://192.0.2.10/sub",
		})
		return string(data)
	}
	add := func(who client, name, group string) string {
		t.Helper()
		res := call(who, "POST", "/api/cameras", cameraInput(name, group), 201)
		var added struct{ ID string }
		if err := json.Unmarshal(res.Body.Bytes(), &added); err != nil || added.ID == "" {
			t.Fatal("camera ID missing")
		}
		return added.ID
	}

	admin := signIn(`{"username":"admin","password":"admin"}`)
	gudang := add(admin, "Kamera gudang", "Gudang")
	kantor := add(admin, "Kamera kantor", "Kantor")
	call(admin, "POST", "/api/users", `{"username":"siti","password":"siti-test-pass","groups":["gudang"]}`, 200)
	const credentials = `{"username":"siti","password":"siti-test-pass"}`
	scoped := signIn(credentials)
	status := call(scoped, "GET", "/api/status", "", 200).Body.String()
	if !strings.Contains(status, gudang) || strings.Contains(status, kantor) {
		t.Fatal("scoped status exposed a forbidden camera or omitted the authorized camera")
	}
	for _, path := range []string{"/api/cameras/", "/api/share/"} {
		call(scoped, "GET", path+gudang, "", 403)
		call(scoped, "GET", path+kantor, "", 403)
	}
	call(scoped, "GET", "/api/live/"+gudang, "", 409)
	call(scoped, "GET", "/api/live/"+kantor, "", 404)
	call(scoped, "PATCH", "/api/cameras/"+kantor, `{"name":"Kamera kantor baru"}`, 403)
	call(scoped, "DELETE", "/api/cameras/"+kantor, "", 403)
	call(scoped, "PATCH", "/api/cameras/"+gudang, `{"name":"Kamera gudang","group":"Kantor"}`, 403)
	call(scoped, "POST", "/api/cameras", cameraInput("Terlarang", "Kantor"), 403)
	call(scoped, "POST", "/api/cameras/"+gudang+"/live-on", "", 403)
	call(scoped, "POST", "/api/groups/kantor/start", "", 403)
	call(scoped, "POST", "/api/groups/all/start", "", 403)
	if rec.byID[gudang].enabled || rec.byID[kantor].enabled {
		t.Fatal("viewer changed recording state")
	}
	folders := call(scoped, "GET", "/api/playback/folder?disk=default", "", 200).Body.String()
	if !strings.Contains(folders, "Gudang") || strings.Contains(folders, "Kantor") {
		t.Fatal("folder tree did not respect group access")
	}
	call(scoped, "PATCH", "/api/storage/default/policy", `{"start":85,"stop":80}`, 403)
	call(scoped, "GET", "/api/users", "", 403)
	call(scoped, "POST", "/api/users", `{"username":"other","password":"siti-test-pass","superadmin":true}`, 403)

	accounts := users.list()
	adminID := strconv.FormatInt(accounts[0].ID, 10)
	scopedID := strconv.FormatInt(accounts[1].ID, 10)
	call(admin, "PATCH", "/api/users/"+adminID, `{"superadmin":true,"disabled":true}`, 409)
	call(admin, "PATCH", "/api/users/"+scopedID, `{"groups":["kantor"]}`, 200)
	call(scoped, "GET", "/api/status", "", 401)
	scoped = signIn(credentials)
	call(scoped, "GET", "/api/live/"+gudang, "", 404)
	call(scoped, "GET", "/api/live/"+kantor, "", 409)
	reloaded, err := loadUsers(store, "ignored", "ignored")
	if err != nil {
		t.Fatal(err)
	}
	access, ok := reloaded.authenticate("siti", "siti-test-pass")
	if !ok || !access.allows("kantor") || access.allows("gudang") {
		t.Fatal("updated authorization did not persist")
	}
	call(admin, "PATCH", "/api/users/"+scopedID, `{"disabled":true,"groups":["kantor"]}`, 200)
	call(scoped, "GET", "/api/status", "", 401)
	call(client{}, "POST", "/api/login", credentials, 401)
}
