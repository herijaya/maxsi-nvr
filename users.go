package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

type cameraGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type userAccess struct {
	ID         int64         `json:"id"`
	Username   string        `json:"username"`
	Superadmin bool          `json:"superadmin"`
	Groups     []cameraGroup `json:"groups"`
	revision   int64
}

func (u userAccess) allows(group string) bool {
	return u.Superadmin || slices.ContainsFunc(u.Groups, func(item cameraGroup) bool { return item.ID == group })
}

type userAccount struct {
	userAccess
	Disabled bool `json:"disabled"`
	hash     []byte
}

type userDirectory struct {
	mu    sync.RWMutex
	store *cameraStore
	users map[int64]userAccount
}

func loadUsers(store *cameraStore, username, password string) (*userDirectory, error) {
	if _, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY, username TEXT COLLATE NOCASE UNIQUE NOT NULL,
		password_hash BLOB NOT NULL, superadmin INTEGER NOT NULL, disabled INTEGER NOT NULL,
		groups_json TEXT NOT NULL, revision INTEGER NOT NULL
	)`); err != nil {
		return nil, err
	}
	d := &userDirectory{store: store, users: make(map[int64]userAccount)}
	rows, err := store.db.Query(`SELECT id, username, password_hash, superadmin, disabled, groups_json, revision FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var account userAccount
		var groups string
		if err := rows.Scan(&account.ID, &account.Username, &account.hash, &account.Superadmin,
			&account.Disabled, &groups, &account.revision); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(groups), &account.Groups); err != nil {
			return nil, err
		}
		d.users[account.ID] = account
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(d.users) == 0 {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		account := userAccount{userAccess: userAccess{Username: username, Superadmin: true}, hash: hash}
		if err := d.save(context.Background(), account); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *userDirectory) find(id int64) (userAccount, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	account, ok := d.users[id]
	return account, ok
}

func (d *userDirectory) authenticate(username, password string) (userAccess, bool) {
	var account userAccount
	d.mu.RLock()
	for _, entry := range d.users {
		if strings.EqualFold(entry.Username, username) {
			account = entry
			break
		}
	}
	d.mu.RUnlock()
	ok := account.ID != 0 && !account.Disabled && len(password) <= 72 &&
		bcrypt.CompareHashAndPassword(account.hash, []byte(password)) == nil
	return account.userAccess, ok
}

func (d *userDirectory) list() []userAccount {
	d.mu.RLock()
	defer d.mu.RUnlock()
	users := make([]userAccount, 0, len(d.users))
	for _, account := range d.users {
		users = append(users, account)
	}
	slices.SortFunc(users, func(a, b userAccount) int { return strings.Compare(a.Username, b.Username) })
	return users
}

var errUsernameTaken = errors.New("Username sudah dipakai")
var errLastSuperadmin = errors.New("Minimal satu superadmin harus tetap aktif")
var errUserMissing = errors.New("Pengguna tidak ditemukan")

func (d *userDirectory) save(ctx context.Context, account userAccount) error {
	groups, err := json.Marshal(account.Groups)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if account.ID == 0 {
		for _, other := range d.users {
			if strings.EqualFold(other.Username, account.Username) {
				return errUsernameTaken
			}
		}
		account.revision = 1
		result, err := d.store.db.ExecContext(ctx, `INSERT INTO users(username, password_hash, superadmin, disabled, groups_json, revision)
			VALUES (?, ?, ?, ?, ?, ?)`, account.Username, account.hash, account.Superadmin, account.Disabled, string(groups), account.revision)
		if err != nil {
			return err
		}
		account.ID, err = result.LastInsertId()
		if err != nil {
			return err
		}
	} else {
		current, exists := d.users[account.ID]
		if !exists {
			return errUserMissing
		}
		if current.Superadmin && !current.Disabled && (!account.Superadmin || account.Disabled) {
			others := false
			for id, other := range d.users {
				others = others || (id != account.ID && other.Superadmin && !other.Disabled)
			}
			if !others {
				return errLastSuperadmin
			}
		}
		if account.hash == nil {
			account.hash = current.hash
		}
		account.Username = current.Username
		account.revision = current.revision + 1
		if _, err := d.store.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, superadmin = ?, disabled = ?,
			groups_json = ?, revision = ? WHERE id = ?`, account.hash, account.Superadmin, account.Disabled,
			string(groups), account.revision, account.ID); err != nil {
			return err
		}
	}
	d.users[account.ID] = account
	return nil
}

func (a *application) manageUsers(w http.ResponseWriter, r *http.Request, access userAccess) {
	if !access.Superadmin {
		sendJSON(w, 403, map[string]string{"error": "Pengaturan pengguna hanya untuk superadmin"})
		return
	}
	if r.Method == http.MethodGet {
		sendJSON(w, 200, a.users.list())
		return
	}
	var input struct {
		Username   string   `json:"username"`
		Password   string   `json:"password"`
		Superadmin bool     `json:"superadmin"`
		Disabled   bool     `json:"disabled"`
		Groups     []string `json:"groups"`
	}
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	body.DisallowUnknownFields()
	if body.Decode(&input) != nil || body.Decode(new(any)) != io.EOF {
		sendJSON(w, 400, map[string]string{"error": "Data pengguna tidak valid"})
		return
	}
	account := userAccount{userAccess: userAccess{Superadmin: input.Superadmin}, Disabled: input.Disabled}
	available := map[string]string{"": "Tanpa grup"}
	if r.Method == http.MethodPatch {
		account.ID, _ = strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/users/"), 10, 64)
		current, found := a.users.find(account.ID)
		if !found {
			sendJSON(w, 404, map[string]string{"error": errUserMissing.Error()})
			return
		}
		for _, group := range current.Groups {
			available[group.ID] = group.Label
		}
	} else {
		account.Username = strings.ToLower(strings.TrimSpace(input.Username))
		if !identifier.MatchString(account.Username) {
			sendJSON(w, 400, map[string]string{"error": "Gunakan 1–64 huruf, angka, tanda hubung, atau garis bawah untuk username"})
			return
		}
	}
	if !input.Superadmin {
		a.rec.mu.Lock()
		for _, camera := range a.rec.cameras {
			if camera.Group != "" {
				label := camera.groupLabel
				if label == "" {
					label = camera.Group
				}
				available[camera.Group] = label
			}
		}
		a.rec.mu.Unlock()
		seen := make(map[string]bool)
		for _, id := range input.Groups {
			label, found := available[id]
			if !found {
				sendJSON(w, 400, map[string]string{"error": "Grup kamera tidak tersedia"})
				return
			}
			if !seen[id] {
				seen[id] = true
				account.Groups = append(account.Groups, cameraGroup{ID: id, Label: label})
			}
		}
		if len(account.Groups) == 0 {
			sendJSON(w, 400, map[string]string{"error": "Pilih minimal satu grup kamera"})
			return
		}
	}
	if account.ID == 0 || input.Password != "" {
		if len(input.Password) < 8 || len(input.Password) > 72 {
			sendJSON(w, 400, map[string]string{"error": "Kata sandi harus 8–72 byte"})
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
		if err != nil {
			sendJSON(w, 500, map[string]string{"error": "Kata sandi tidak dapat disimpan"})
			return
		}
		account.hash = hash
	}
	if err := a.users.save(r.Context(), account); err != nil {
		if errors.Is(err, errUsernameTaken) || errors.Is(err, errLastSuperadmin) {
			sendJSON(w, 409, map[string]string{"error": err.Error()})
		} else {
			sendJSON(w, 500, map[string]string{"error": "Pengguna tidak dapat disimpan"})
		}
		return
	}
	sendJSON(w, 200, map[string]bool{"ok": true})
}
