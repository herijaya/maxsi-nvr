package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"time"
)

const savedLoginName = "maxsi_saved_login"
const savedLoginPath = "/api/login"
const savedLoginAge = 30 * 24 * time.Hour
const savedLoginExpired = "Login tersimpan sudah tidak berlaku. Masukkan kata sandi dan centang Simpan login lagi."

func savedLoginCookie(r *http.Request, token string, age int) *http.Cookie {
	return &http.Cookie{Name: savedLoginName, Value: token, Path: savedLoginPath,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: age}
}

func savedLoginDigest(r *http.Request) []byte {
	cookie, err := r.Cookie(savedLoginName)
	if err != nil || len(cookie.Value) != 64 {
		return nil
	}
	token, err := hex.DecodeString(cookie.Value)
	if err != nil {
		return nil
	}
	digest := sha256.Sum256(token)
	return digest[:]
}

func newSavedToken() (string, []byte) {
	raw := randomToken(32)
	token, _ := hex.DecodeString(raw)
	digest := sha256.Sum256(token)
	return raw, digest[:]
}

func (a *application) savedAccount(r *http.Request, digest []byte) (userAccess, time.Time, error) {
	if digest == nil {
		return userAccess{}, time.Time{}, sql.ErrNoRows
	}
	var id, revision, expiry int64
	err := a.store.db.QueryRowContext(r.Context(), `SELECT user_id, revision, expires FROM saved_logins
		WHERE digest = ? AND expires > ?`, digest, time.Now().Unix()).Scan(&id, &revision, &expiry)
	if err != nil {
		return userAccess{}, time.Time{}, err
	}
	account, ok := a.users.find(id)
	if !ok || account.Disabled || account.revision != revision {
		return userAccess{}, time.Time{}, sql.ErrNoRows
	}
	return account.userAccess, time.Unix(expiry, 0), nil
}

func (a *application) setSavedLogin(w http.ResponseWriter, r *http.Request, access userAccess, remember bool) error {
	previous := savedLoginDigest(r)
	if !remember && previous == nil {
		return nil
	}
	tx, err := a.store.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now()
	if _, err := tx.ExecContext(r.Context(), "DELETE FROM saved_logins WHERE digest = ? OR expires <= ?", previous, now.Unix()); err != nil {
		return err
	}
	var token string
	age := -1
	if remember {
		var digest []byte
		token, digest = newSavedToken()
		age = int(savedLoginAge.Seconds())
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO saved_logins(digest,user_id,revision,expires) VALUES(?,?,?,?)",
			digest, access.ID, access.revision, now.Add(savedLoginAge).Unix()); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	http.SetCookie(w, savedLoginCookie(r, token, age))
	return nil
}

func (a *application) useSavedLogin(w http.ResponseWriter, r *http.Request) {
	previous := savedLoginDigest(r)
	access, expiry, err := a.savedAccount(r, previous)
	if errors.Is(err, sql.ErrNoRows) {
		http.SetCookie(w, savedLoginCookie(r, "", -1))
		sendJSON(w, 401, map[string]string{"error": savedLoginExpired})
		return
	}
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Login tersimpan tidak dapat dibuka."})
		return
	}
	token, digest := newSavedToken()
	result, err := a.store.db.ExecContext(r.Context(),
		"UPDATE saved_logins SET digest=? WHERE digest=? AND expires>?", digest, previous, time.Now().Unix())
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Login tersimpan tidak dapat dibuka."})
		return
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		sendJSON(w, 401, map[string]string{"error": savedLoginExpired})
		return
	}
	http.SetCookie(w, savedLoginCookie(r, token, max(1, int(time.Until(expiry).Seconds()))))
	a.startSession(w, r, access)
}

func (a *application) savedLoginDetails(w http.ResponseWriter, r *http.Request) {
	digest := savedLoginDigest(r)
	if r.Method == http.MethodDelete {
		if err := a.setSavedLogin(w, r, userAccess{}, false); err != nil {
			sendJSON(w, 500, map[string]string{"error": "Login tersimpan tidak dapat dihapus."})
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	access, _, err := a.savedAccount(r, digest)
	if errors.Is(err, sql.ErrNoRows) {
		if digest != nil {
			http.SetCookie(w, savedLoginCookie(r, "", -1))
			sendJSON(w, http.StatusGone, map[string]string{"error": savedLoginExpired})
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Login tersimpan tidak dapat dibuka."})
		return
	}
	sendJSON(w, 200, map[string]string{"username": access.Username})
}
