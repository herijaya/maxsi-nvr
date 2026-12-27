package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSavedLoginCanBeUsedRotatedAndRevoked(t *testing.T) {
	store, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	users, err := loadUsers(store, "admin", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	app := &application{store: store, users: users, sessions: make(map[string]session)}
	call := func(method, path, body string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s %s returned %d: %s", method, path, response.Code, response.Body.String())
		}
		return response
	}
	getCookie := func(response *httptest.ResponseRecorder) *http.Cookie {
		t.Helper()
		for _, cookie := range response.Result().Cookies() {
			if cookie.Name == savedLoginName {
				return cookie
			}
		}
		t.Fatal("saved login cookie missing")
		return nil
	}
	const path = "/api/login/saved"
	call("GET", path, "", nil, 204)
	call("POST", "/api/login", `{"username":"admin","password":"wrong","remember":true}`, nil, 401)
	original := getCookie(call("POST", "/api/login", `{"username":"admin","password":"test-password","remember":true}`, nil, 200))
	if !original.HttpOnly || original.Path != savedLoginPath || original.SameSite != http.SameSiteStrictMode || original.MaxAge <= 0 {
		t.Fatalf("unexpected saved login cookie attributes: %v", original)
	}
	details := call("GET", path, "", original, 200).Body.String()
	if !strings.Contains(details, `"username":"admin"`) || strings.Contains(details, "test-password") {
		t.Fatalf("unexpected saved login response: %s", details)
	}
	rotated := getCookie(call("POST", "/api/login", `{"useSaved":true}`, original, 200))
	if rotated.Value == original.Value {
		t.Fatal("saved login token was not rotated")
	}
	call("POST", "/api/login", `{"useSaved":true}`, original, 401)
	call("DELETE", path, "", rotated, 204)
	call("POST", "/api/login", `{"useSaved":true}`, rotated, 401)
}

func TestSavedLoginExpiresWhenAccountChanges(t *testing.T) {
	store, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	users, err := loadUsers(store, "admin", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	app := &application{store: store, users: users, sessions: make(map[string]session)}
	request := httptest.NewRequest("POST", "http://localhost/api/login",
		strings.NewReader(`{"username":"admin","password":"test-password","remember":true}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("login: %s", response.Body.String())
	}
	account := users.list()[0]
	if err := users.save(request.Context(), account); err != nil {
		t.Fatal(err)
	}
	cookies := response.Result().Cookies()
	request = httptest.NewRequest("GET", "http://localhost/api/login/saved", nil)
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	response = httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != 410 || !strings.Contains(response.Body.String(), savedLoginExpired) {
		t.Fatalf("changed account did not explain expired saved login: %s", response.Body.String())
	}
	request = httptest.NewRequest("POST", "http://localhost/api/login", strings.NewReader(`{"useSaved":true}`))
	request.Header.Set("Content-Type", "application/json")
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	response = httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != 401 {
		t.Fatalf("changed account accepted saved login: %s", response.Body.String())
	}
}
