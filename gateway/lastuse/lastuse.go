// Package lastuse keeps the day of each user's last call, on the gateway
// and on each brain. It is what the page of the keys shows as "last use":
// who, where, which day. Nothing of the call itself is kept, and the file is
// written only when a day changes.
package lastuse

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Record is what the file holds for one user: the day of the last call on
// the gateway, and on each brain, as YYYY-MM-DD in UTC.
type Record struct {
	Gateway string            `json:"gateway,omitempty"`
	Brains  map[string]string `json:"brains,omitempty"`
}

type file struct {
	Users map[string]Record `json:"users"`
}

// Read loads the record of a path. No path, or a missing file, is an empty
// record; a file that cannot be read or parsed is an error that names it.
func Read(path string) (map[string]Record, error) {
	users := map[string]Record{}
	if path == "" {
		return users, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return users, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	f := file{Users: users}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if f.Users == nil {
		f.Users = users
	}
	return f.Users, nil
}

// Recorder notes calls into the file of a path. The zero value is ready.
type Recorder struct {
	mu    sync.Mutex
	path  string
	users map[string]Record
}

// Note keeps the day of now as the user's last call: on the brain, or on
// the gateway when brain is empty. Without a path nothing is kept. The file
// is written only when the day kept moves forward; a failed write leaves
// the file and the day held as they were, so the next call tries again.
func (r *Recorder) Note(path, user, brain string, now time.Time) error {
	if path == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.users == nil || r.path != path {
		users, err := Read(path)
		if err != nil {
			return err
		}
		r.path, r.users = path, users
	}
	day := now.UTC().Format(time.DateOnly)
	old := r.users[user]
	fresh := Record{Gateway: old.Gateway, Brains: make(map[string]string, len(old.Brains)+1)}
	for b, d := range old.Brains {
		fresh.Brains[b] = d
	}
	kept := fresh.Gateway
	if brain != "" {
		kept = fresh.Brains[brain]
	}
	if kept >= day {
		return nil
	}
	if brain == "" {
		fresh.Gateway = day
	} else {
		fresh.Brains[brain] = day
	}
	r.users[user] = fresh
	if err := write(path, r.users); err != nil {
		if old.Gateway == "" && len(old.Brains) == 0 {
			delete(r.users, user)
		} else {
			r.users[user] = old
		}
		return err
	}
	return nil
}

// write replaces the file in one step, private to its owner.
func write(path string, users map[string]Record) error {
	data, _ := json.MarshalIndent(file{Users: users}, "", " ")
	tmp := path + ".tmp"
	err := os.WriteFile(tmp, append(data, '\n'), 0o600)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
