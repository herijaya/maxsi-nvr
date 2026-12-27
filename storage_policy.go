package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

type storagePolicy struct {
	Start int
	Stop  int
}

func (s *cameraStore) saveStoragePolicy(ctx context.Context, name string, policy storagePolicy) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO storage_policies(name, start_percent, stop_percent)
		VALUES (?, ?, ?) ON CONFLICT(name) DO UPDATE SET
		start_percent = excluded.start_percent, stop_percent = excluded.stop_percent`,
		name, policy.Start, policy.Stop)
	return err
}

func (s *cameraStore) storagePolicies() (map[string]storagePolicy, error) {
	rows, err := s.db.Query("SELECT name, start_percent, stop_percent FROM storage_policies")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]storagePolicy)
	for rows.Next() {
		var name string
		var policy storagePolicy
		if err := rows.Scan(&name, &policy.Start, &policy.Stop); err != nil {
			return nil, err
		}
		result[name] = policy
	}
	return result, rows.Err()
}

func (r *recorder) restoreState(store *cameraStore, defaultStorage string) error {
	policies, err := store.storagePolicies()
	if err != nil {
		return err
	}
	r.storageOverrides = policies
	return r.restoreCameras(store, defaultStorage)
}

// Effective policy methods reading storageOverrides require the recorder lock.
func (r *recorder) effectiveDisk(disk storageConfig) storageConfig {
	if policy, ok := r.storageOverrides[disk.Name]; ok {
		disk.Start, disk.Stop = policy.Start, policy.Stop
	}
	return disk
}

func (r *recorder) storageConfigs() []storageConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]storageConfig, 0, len(r.cfg.Storages))
	for _, disk := range r.cfg.Storages {
		result = append(result, r.effectiveDisk(disk))
	}
	return result
}

func (r *recorder) matchesStoragePolicy(name string, start, stop int) bool {
	for _, disk := range r.cfg.Storages {
		if disk.Name == name {
			effective := r.effectiveDisk(disk)
			return effective.Start == start && effective.Stop == stop
		}
	}
	return false
}

func (a *application) updateStoragePolicy(w http.ResponseWriter, r *http.Request, name string) {
	var input struct {
		Start *int `json:"start"`
		Stop  *int `json:"stop"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF ||
		input.Start == nil || input.Stop == nil {
		sendJSON(w, 400, map[string]string{"error": "Isi kedua batas pemangkasan"})
		return
	}
	policy := storagePolicy{Start: *input.Start, Stop: *input.Stop}
	if policy.Start == 0 {
		policy.Stop = 0
	} else if policy.Start > 99 || policy.Stop < 1 || policy.Stop >= policy.Start {
		sendJSON(w, 400, map[string]string{"error": "Batas atas maksimal 99%. Batas bawah minimal 1% dan harus lebih rendah."})
		return
	}
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	for _, disk := range a.rec.cfg.Storages {
		if disk.Name != name {
			continue
		}
		if err := a.store.saveStoragePolicy(r.Context(), name, policy); err != nil {
			sendJSON(w, 500, map[string]string{"error": "Pengaturan disk tidak dapat disimpan"})
			return
		}
		previous := a.rec.effectiveDisk(disk)
		if previous.Start != policy.Start || previous.Stop != policy.Stop {
			delete(a.rec.pruning, name)
		}
		a.rec.storageOverrides[name] = policy
		sendJSON(w, 200, map[string]int{"start": policy.Start, "stop": policy.Stop})
		return
	}
	sendJSON(w, 404, map[string]string{"error": "Disk tidak ditemukan"})
}
