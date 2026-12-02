package keys

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var day = time.Date(2026, 12, 2, 13, 30, 0, 0, time.UTC)

// A personal key is the one key a user presents to the gateway. The file
// keeps who holds it, since when, and a hash: the secret is shown once, at
// the issue, and is nowhere on the disk.
func TestAPersonalKeyIsIssuedOnceAndTheFileHoldsNoSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "personal.json")
	secret, err := IssuePersonal(path, "anne", day)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, PersonalPrefix) || len(secret) < 40 {
		t.Fatalf("secret %q", secret)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), strings.TrimPrefix(secret, PersonalPrefix)) {
		t.Fatal("the file holds the secret")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	held, err := ListPersonal(path)
	if err != nil || len(held) != 1 || held[0].User != "anne" || !held[0].Issued.Equal(day) || len(held[0].Hash) != 64 {
		t.Fatalf("held: %+v, %v", held, err)
	}
	if _, err := IssuePersonal(path, "anne", day); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("a second key: %v", err)
	}
	other, err := IssuePersonal(path, "bruno", day.Add(time.Hour))
	if err != nil || other == secret {
		t.Fatalf("another user: %q, %v", other, err)
	}
	held, _ = ListPersonal(path)
	if len(held) != 2 || held[0].User != "anne" || held[1].User != "bruno" {
		t.Fatalf("sorted by user: %+v", held)
	}
}

func TestPersonalHolderNamesTheUserBehindASecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "personal.json")
	anne, _ := IssuePersonal(path, "anne", day)
	bruno, _ := IssuePersonal(path, "bruno", day)
	for secret, want := range map[string]string{anne: "anne", bruno: "bruno"} {
		if user, err := PersonalHolder(path, secret); err != nil || user != want {
			t.Fatalf("holder of %s's key: %q, %v", want, user, err)
		}
	}
	for _, secret := range []string{"", "nope", PersonalPrefix, anne + "x", strings.TrimPrefix(anne, PersonalPrefix), strings.ToLower(anne)} {
		if user, err := PersonalHolder(path, secret); !errors.Is(err, ErrUnknownKey) || user != "" {
			t.Fatalf("holder of %q: %q, %v", secret, user, err)
		}
	}
	// The hash on the disk is no key.
	held, _ := ListPersonal(path)
	if _, err := PersonalHolder(path, held[0].Hash); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("the hash opens the gateway: %v", err)
	}
	if _, err := PersonalHolder(path, PersonalPrefix+held[0].Hash); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("the prefixed hash opens the gateway: %v", err)
	}
	// A missing file holds no key; a broken one is an error of its own.
	if _, err := PersonalHolder(filepath.Join(t.TempDir(), "none.json"), anne); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("missing file: %v", err)
	}
	broken := filepath.Join(t.TempDir(), "broken.json")
	_ = os.WriteFile(broken, []byte("{"), 0o600)
	if _, err := PersonalHolder(broken, anne); err == nil || errors.Is(err, ErrUnknownKey) || !strings.Contains(err.Error(), broken) {
		t.Fatalf("broken file: %v", err)
	}
}

func TestRevokePersonalRemovesOneKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "personal.json")
	anne, _ := IssuePersonal(path, "anne", day)
	bruno, _ := IssuePersonal(path, "bruno", day)
	if err := RevokePersonal(path, "anne"); err != nil {
		t.Fatal(err)
	}
	if _, err := PersonalHolder(path, anne); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("the revoked key still opens: %v", err)
	}
	if user, err := PersonalHolder(path, bruno); err != nil || user != "bruno" {
		t.Fatalf("the other key: %q, %v", user, err)
	}
	if err := RevokePersonal(path, "anne"); err == nil || !strings.Contains(err.Error(), "no personal key") {
		t.Fatalf("revoking twice: %v", err)
	}
}

// Renew replaces the key in one write: the old secret stops and the new one
// starts together, and the date is the renewal's.
func TestRenewPersonalReplacesTheKeyInOneStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "personal.json")
	old, _ := IssuePersonal(path, "anne", day)
	bruno, _ := IssuePersonal(path, "bruno", day)
	later := day.Add(48 * time.Hour)
	fresh, err := RenewPersonal(path, "anne", later)
	if err != nil || fresh == old || !strings.HasPrefix(fresh, PersonalPrefix) {
		t.Fatalf("renew: %q, %v", fresh, err)
	}
	if _, err := PersonalHolder(path, old); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("the old key still opens: %v", err)
	}
	if user, err := PersonalHolder(path, fresh); err != nil || user != "anne" {
		t.Fatalf("the new key: %q, %v", user, err)
	}
	held, _ := ListPersonal(path)
	if len(held) != 2 || !held[0].Issued.Equal(later) || !held[1].Issued.Equal(day) {
		t.Fatalf("held: %+v", held)
	}
	if user, _ := PersonalHolder(path, bruno); user != "bruno" {
		t.Fatal("renewing one key touched another")
	}
	if _, err := RenewPersonal(path, "carla", later); err == nil || !strings.Contains(err.Error(), "no personal key") {
		t.Fatalf("renewing a key never issued: %v", err)
	}
}

// A login that could not be a rights member gets no key: the file never
// names a holder the rights could not name.
func TestAPersonalKeyNeedsAPlainLogin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "personal.json")
	for _, user := range []string{"", " ", "a b", "group:team", "anne\n", "a/b"} {
		if _, err := IssuePersonal(path, user, day); err == nil || !strings.Contains(err.Error(), "login") {
			t.Fatalf("issue to %q: %v", user, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused issue wrote the file")
	}
}

func TestABrokenPersonalFileIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "personal.json")
	_ = os.WriteFile(path, []byte("not json"), 0o600)
	if _, err := IssuePersonal(path, "anne", day); err == nil || !strings.Contains(err.Error(), "parse "+path) {
		t.Fatalf("issue: %v", err)
	}
	if err := RevokePersonal(path, "anne"); err == nil {
		t.Fatal("revoke on a broken file")
	}
	if _, err := RenewPersonal(path, "anne", day); err == nil {
		t.Fatal("renew on a broken file")
	}
	if _, err := ListPersonal(path); err == nil {
		t.Fatal("list of a broken file")
	}
	if data, _ := os.ReadFile(path); string(data) != "not json" {
		t.Fatalf("the broken file was replaced: %q", data)
	}
	// A directory in the way: the read fails, and says where.
	dir := t.TempDir()
	if _, err := ListPersonal(dir); err == nil || !strings.Contains(err.Error(), "read "+dir) {
		t.Fatalf("unreadable: %v", err)
	}
}

func TestAFailedPersonalWriteLeavesTheFileAsItWas(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "personal.json")
	secret, _ := IssuePersonal(path, "anne", day)
	before, _ := os.ReadFile(path)
	// The temporary file cannot be made: its name is taken by a directory.
	// (not empty, so that the clean-up after a failure does not remove it)
	if err := os.MkdirAll(filepath.Join(path+".tmp", "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := IssuePersonal(path, "bruno", day); err == nil || !strings.Contains(err.Error(), "write "+path) {
		t.Fatalf("issue: %v", err)
	}
	if err := RevokePersonal(path, "anne"); err == nil {
		t.Fatal("revoke wrote through a failure")
	}
	if _, err := RenewPersonal(path, "anne", day); err == nil {
		t.Fatal("renew wrote through a failure")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a failed write changed the file")
	}
	if user, _ := PersonalHolder(path, secret); user != "anne" {
		t.Fatal("the key is lost")
	}
}

// The existing per-brain lookup says "unknown key" with the same error, so
// a caller tells an unknown key from a broken file without reading a text.
func TestAnUnknownBrainKeyIsTheSameError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.json")
	if _, _, err := Holder(path, "nope"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("holder: %v", err)
	}
}
