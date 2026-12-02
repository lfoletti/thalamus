package lastuse

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// The record keeps the day of a user's last call on the gateway and on each
// brain: who, where, which day, and nothing of what was asked.
func TestTheRecordKeepsTheDayOfTheLastCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last.json")
	var r Recorder
	for _, brain := range []string{"", "team/acme"} {
		if err := r.Note(path, "anne", brain, noon); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Note(path, "bruno", "", noon.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil || len(got) != 2 {
		t.Fatalf("read: %+v, %v", got, err)
	}
	if a := got["anne"]; a.Gateway != "2026-12-02" || len(a.Brains) != 1 || a.Brains["team/acme"] != "2026-12-02" {
		t.Fatalf("anne: %+v", a)
	}
	if b := got["bruno"]; b.Gateway != "2026-11-30" || len(b.Brains) != 0 {
		t.Fatalf("bruno: %+v", b)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	// The file is users, days and brain names: no hour, no tool, no query.
	data, _ := os.ReadFile(path)
	var raw map[string]map[string]map[string]any
	if err := json.Unmarshal(data, &raw); err != nil || len(raw) != 1 || len(raw["users"]["anne"]) != 2 {
		t.Fatalf("shape: %s, %v", data, err)
	}
	if strings.Contains(string(data), "12:00") || strings.Contains(string(data), "T12") {
		t.Fatalf("the file keeps an hour: %s", data)
	}
}

// The day is the UTC day, and the file is written only when it changes: a
// thousand calls of one day are one write.
func TestTheFileIsWrittenOnlyWhenTheDayChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last.json")
	var r Recorder
	if err := r.Note(path, "anne", "", noon); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := r.Note(path, "anne", "", noon.Add(11*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the same day wrote the file again")
	}
	// 23:30 in a zone two hours behind UTC is the next UTC day.
	late := time.Date(2026, 12, 2, 23, 30, 0, 0, time.FixedZone("west", -2*3600))
	if err := r.Note(path, "anne", "", late); err != nil {
		t.Fatal(err)
	}
	got, _ := Read(path)
	if got["anne"].Gateway != "2026-12-03" {
		t.Fatalf("next day: %+v", got)
	}
	// A call dated before the day kept does not move the record back.
	if err := r.Note(path, "anne", "", noon); err != nil {
		t.Fatal(err)
	}
	if got, _ := Read(path); got["anne"].Gateway != "2026-12-03" {
		t.Fatalf("moved back: %+v", got)
	}
}

func TestWithoutAPathNothingIsKept(t *testing.T) {
	var r Recorder
	if err := r.Note("", "anne", "", noon); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(""); err != nil || len(got) != 0 {
		t.Fatalf("read of no path: %+v, %v", got, err)
	}
	if got, err := Read(filepath.Join(t.TempDir(), "none.json")); err != nil || len(got) != 0 {
		t.Fatalf("read of a missing file: %+v, %v", got, err)
	}
	empty := filepath.Join(t.TempDir(), "empty.json")
	_ = os.WriteFile(empty, []byte(`{"users":null}`), 0o600)
	if err := r.Note(empty, "anne", "", noon); err != nil {
		t.Fatal(err)
	}
	if got, _ := Read(empty); got["anne"].Gateway != "2026-12-02" {
		t.Fatalf("a file with no users: %+v", got)
	}
}

// A gateway that starts again goes on from the file, and a rights file that
// names another path makes the recorder follow it.
func TestTheRecorderGoesOnFromTheFileAndFollowsThePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "last.json")
	var first Recorder
	_ = first.Note(path, "anne", "team/acme", noon)
	var second Recorder
	if err := second.Note(path, "bruno", "", noon); err != nil {
		t.Fatal(err)
	}
	got, _ := Read(path)
	if got["anne"].Brains["team/acme"] != "2026-12-02" || got["bruno"].Gateway != "2026-12-02" {
		t.Fatalf("after a restart: %+v", got)
	}
	other := filepath.Join(dir, "other.json")
	if err := second.Note(other, "carla", "", noon); err != nil {
		t.Fatal(err)
	}
	if got, _ := Read(other); len(got) != 1 || got["carla"].Gateway != "2026-12-02" {
		t.Fatalf("the other path: %+v", got)
	}
	if got, _ := Read(path); len(got) != 2 {
		t.Fatalf("the first path changed: %+v", got)
	}
}

func TestABrokenRecordIsAnErrorAndIsNotReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last.json")
	_ = os.WriteFile(path, []byte("not json"), 0o600)
	var r Recorder
	if err := r.Note(path, "anne", "", noon); err == nil || !strings.Contains(err.Error(), "parse "+path) {
		t.Fatalf("note: %v", err)
	}
	if _, err := Read(path); err == nil {
		t.Fatal("read of a broken file")
	}
	if data, _ := os.ReadFile(path); string(data) != "not json" {
		t.Fatalf("replaced: %q", data)
	}
	dir := t.TempDir()
	if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), "read "+dir) {
		t.Fatalf("unreadable: %v", err)
	}
	// Mended, the file is read again: the failure was not remembered.
	_ = os.WriteFile(path, []byte(`{"users":{}}`), 0o600)
	if err := r.Note(path, "anne", "", noon); err != nil {
		t.Fatal(err)
	}
	if got, _ := Read(path); got["anne"].Gateway != "2026-12-02" {
		t.Fatalf("after mending: %+v", got)
	}
}

// A write that fails leaves the file as it was, and the next call of the
// day tries again: the day is not held as written.
func TestAFailedWriteIsTriedAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last.json")
	var r Recorder
	_ = r.Note(path, "anne", "", noon.Add(-24*time.Hour))
	before, _ := os.ReadFile(path)
	if err := os.MkdirAll(filepath.Join(path+".tmp", "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, brain := range []string{"", "team/acme"} {
		if err := r.Note(path, "anne", brain, noon); err == nil || !strings.Contains(err.Error(), "write "+path) {
			t.Fatalf("note on %q: %v", brain, err)
		}
	}
	if err := r.Note(path, "bruno", "", noon); err == nil {
		t.Fatal("a first call wrote through a failure")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a failed write changed the file")
	}
	_ = os.RemoveAll(path + ".tmp")
	if err := r.Note(path, "carla", "", noon); err != nil {
		t.Fatal(err)
	}
	if got, _ := Read(path); len(got) != 2 || got["anne"].Gateway != "2026-12-01" {
		t.Fatalf("a call that failed was kept: %+v", got)
	}
	if err := r.Note(path, "anne", "", noon); err != nil {
		t.Fatal(err)
	}
	got, _ := Read(path)
	if got["anne"].Gateway != "2026-12-02" || len(got["anne"].Brains) != 0 {
		t.Fatalf("after the retry: %+v", got)
	}
}

func TestCallsAtTheSameTimeLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last.json")
	var r Recorder
	var wg sync.WaitGroup
	users := []string{"anne", "bruno", "carla", "denis"}
	for _, u := range users {
		for _, b := range []string{"", "one", "two"} {
			wg.Add(1)
			go func() { defer wg.Done(); _ = r.Note(path, u, b, noon) }()
		}
	}
	wg.Wait()
	got, _ := Read(path)
	for _, u := range users {
		if got[u].Gateway != "2026-12-02" || len(got[u].Brains) != 2 {
			t.Fatalf("%s: %+v", u, got[u])
		}
	}
}
