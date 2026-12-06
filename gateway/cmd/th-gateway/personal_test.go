package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/lastuse"
)

// withPersonal declares the files of the personal keys and of the last use
// in the rights of two brains.
func withPersonal(t *testing.T) (rightsPath, keysPath, personal, last string) {
	t.Helper()
	dir := t.TempDir()
	rightsPath, keysPath = writeRightsTwo(t, dir)
	personal, last = filepath.Join(dir, "personal.json"), filepath.Join(dir, "last.json")
	f, err := os.OpenFile(rightsPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString("personal_keys: " + personal + "\nlast_use: " + last + "\n"); err != nil {
		t.Fatal(err)
	}
	return rightsPath, keysPath, personal, last
}

// key personal issue prints the secret alone, once; renew replaces it;
// revoke removes it. The file never holds the secret.
func TestKeyPersonalIssueRenewAndRevoke(t *testing.T) {
	rightsPath, _, personal, _ := withPersonal(t)
	code, out, errOut := call(t, "key", "personal", "issue", rightsPath, "mdupont")
	secret := strings.TrimSpace(out)
	if code != 0 || !strings.HasPrefix(secret, keys.PersonalPrefix) || strings.Contains(secret, "\n") || errOut != "" {
		t.Fatalf("issue: %d %q %q", code, out, errOut)
	}
	if user, err := keys.PersonalHolder(personal, secret); err != nil || user != "mdupont" {
		t.Fatalf("holder: %q, %v", user, err)
	}
	held, _ := keys.ListPersonal(personal)
	if len(held) != 1 || time.Since(held[0].Issued) > time.Minute || time.Since(held[0].Issued) < 0 {
		t.Fatalf("held: %+v", held)
	}
	if code, _, errOut := call(t, "key", "personal", "issue", rightsPath, "mdupont"); code != 1 || !strings.Contains(errOut, "already issued") {
		t.Fatalf("a second issue: %d %q", code, errOut)
	}
	code, out, _ = call(t, "key", "personal", "renew", rightsPath, "mdupont")
	fresh := strings.TrimSpace(out)
	if code != 0 || fresh == secret || !strings.HasPrefix(fresh, keys.PersonalPrefix) {
		t.Fatalf("renew: %d %q", code, out)
	}
	if _, err := keys.PersonalHolder(personal, secret); err == nil {
		t.Fatal("the old key still opens")
	}
	if code, out, _ := call(t, "key", "personal", "revoke", rightsPath, "mdupont"); code != 0 || out != "revoked the personal key of mdupont\n" {
		t.Fatalf("revoke: %d %q", code, out)
	}
	if _, err := keys.PersonalHolder(personal, fresh); err == nil {
		t.Fatal("the revoked key still opens")
	}
	for _, verb := range []string{"renew", "revoke"} {
		if code, _, errOut := call(t, "key", "personal", verb, rightsPath, "mdupont"); code != 1 || !strings.Contains(errOut, "no personal key issued to mdupont") {
			t.Fatalf("%s with no key: %d %q", verb, code, errOut)
		}
	}
}

// A personal key goes to a user the rights name on a brain, in a gateway
// that declares the file; a wrong command line is the usage.
func TestKeyPersonalRefusals(t *testing.T) {
	rightsPath, _, personal, _ := withPersonal(t)
	if code, out, errOut := call(t, "key", "personal", "issue", rightsPath, "stranger"); code != 1 || out != "" || !strings.Contains(errOut, "stranger has access to no brain") {
		t.Fatalf("no brain: %d %q %q", code, out, errOut)
	}
	if _, err := os.Stat(personal); !os.IsNotExist(err) {
		t.Fatal("a refused issue wrote the file")
	}
	// A key issued before the rights were withdrawn is not renewed, and can
	// still be revoked.
	if _, err := keys.IssuePersonal(personal, "stranger", time.Now()); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := call(t, "key", "personal", "renew", rightsPath, "stranger"); code != 1 || out != "" || !strings.Contains(errOut, "no brain") {
		t.Fatalf("renew with no brain: %d %q %q", code, out, errOut)
	}
	if code, _, _ := call(t, "key", "personal", "revoke", rightsPath, "stranger"); code != 0 {
		t.Fatalf("revoke with no brain: %d", code)
	}
	plain, _ := writeRightsTwo(t, t.TempDir())
	for _, verb := range []string{"issue", "renew", "revoke"} {
		if code, out, errOut := call(t, "key", "personal", verb, plain, "mdupont"); code != 1 || out != "" || !strings.Contains(errOut, "declares no personal_keys") {
			t.Fatalf("%s without the file declared: %d %q %q", verb, code, out, errOut)
		}
	}
	for _, args := range [][]string{
		{"key", "personal"}, {"key", "personal", "issue"}, {"key", "personal", "issue", rightsPath},
		{"key", "personal", "issue", rightsPath, "a", "b"}, {"key", "personal", "show", rightsPath, "mdupont"},
		{"key", "state"}, {"key", "state", rightsPath, "x"},
	} {
		if code, _, errOut := call(t, args...); code != 2 || !strings.Contains(errOut, "usage:") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	if code, _, errOut := call(t, "key", "state", filepath.Join(t.TempDir(), "none.yaml")); code != 1 || errOut == "" {
		t.Fatalf("state of no rights: %d %q", code, errOut)
	}
}

type state struct {
	Users []struct {
		User              string `json:"user"`
		PersonalKeyIssued string `json:"personal_key_issued"`
		LastUse           string `json:"last_use"`
		Brains            []struct {
			Brain      string `json:"brain"`
			Access     string `json:"access"`
			Key        bool   `json:"key"`
			LastAccess string `json:"last_access"`
		} `json:"brains"`
	} `json:"users"`
}

// key state is what the page of the keys reads: per user, the date of the
// personal key, the last use, and per brain the access, whether the engine
// holds a key, and the last access. No secret is in it.
func TestKeyStateSaysWhoHoldsWhatSinceWhen(t *testing.T) {
	rightsPath, keysPath, personal, last := withPersonal(t)
	if code, _, errOut := call(t, "key", "sync", rightsPath); code != 0 {
		t.Fatalf("sync: %s", errOut)
	}
	_, out, _ := call(t, "key", "personal", "issue", rightsPath, "mdupont")
	secret := strings.TrimSpace(out)
	var rec lastuse.Recorder
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	_ = rec.Note(last, "mdupont", "", day.Add(24*time.Hour))
	_ = rec.Note(last, "mdupont", "team/acme", day)
	_ = keys.Revoke(keysPath, "kmlead", "org/ref")
	if _, err := keys.IssuePersonal(personal, "departed", day); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := call(t, "key", "state", rightsPath)
	var s state
	if err := json.Unmarshal([]byte(out), &s); code != 0 || err != nil || errOut != "" {
		t.Fatalf("state: %d %q %q %v", code, out, errOut, err)
	}
	if len(s.Users) != 4 || s.Users[0].User != "departed" || s.Users[1].User != "kmlead" || s.Users[2].User != "lfoletti" || s.Users[3].User != "mdupont" {
		t.Fatalf("users, sorted: %+v", s.Users)
	}
	m := s.Users[3]
	if _, err := time.Parse(time.RFC3339, m.PersonalKeyIssued); err != nil || m.LastUse != "2026-12-02" {
		t.Fatalf("mdupont: %+v, %v", m, err)
	}
	if len(m.Brains) != 1 || m.Brains[0].Brain != "team/acme" || m.Brains[0].Access != "read" || !m.Brains[0].Key || m.Brains[0].LastAccess != "2026-12-01" {
		t.Fatalf("mdupont's brains: %+v", m.Brains)
	}
	// A user with no personal key and no call: the fields are empty.
	l := s.Users[2]
	if l.PersonalKeyIssued != "" || l.LastUse != "" || len(l.Brains) != 1 || l.Brains[0].Brain != "team/acme" || l.Brains[0].Access != "write" || !l.Brains[0].Key || l.Brains[0].LastAccess != "" {
		t.Fatalf("lfoletti: %+v", l)
	}
	// A right with no key in the engine, and a personal key with no right.
	if k := s.Users[1]; len(k.Brains) != 1 || k.Brains[0].Brain != "org/ref" || k.Brains[0].Key {
		t.Fatalf("kmlead: %+v", k)
	}
	if d := s.Users[0]; d.PersonalKeyIssued != "2026-12-01T09:00:00Z" || len(d.Brains) != 0 {
		t.Fatalf("departed: %+v", d)
	}
	held, _ := keys.ListPersonal(personal)
	for _, forbidden := range []string{secret, strings.TrimPrefix(secret, keys.PersonalPrefix), held[0].Hash, held[1].Hash} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("the state shows a secret or a hash: %s", out)
		}
	}
	for _, k := range keysOf(t, keysPath) {
		if strings.Contains(out, k.Secret) {
			t.Fatal("the state shows a key of the engine")
		}
	}
}

// Without the two files declared, the state still says the rights and the
// keys of the engine; a broken file is an error, not an empty state.
func TestKeyStateWithoutTheFilesAndWithBrokenOnes(t *testing.T) {
	plain, _ := writeRightsTwo(t, t.TempDir())
	code, out, _ := call(t, "key", "state", plain)
	var s state
	if err := json.Unmarshal([]byte(out), &s); code != 0 || err != nil || len(s.Users) != 3 || s.Users[0].Brains[0].Key {
		t.Fatalf("plain: %d %q %v", code, out, err)
	}
	for _, broken := range []string{"personal", "last", "keys"} {
		rightsPath, keysPath, personal, last := withPersonal(t)
		path := map[string]string{"personal": personal, "last": last, "keys": keysPath}[broken]
		_ = os.WriteFile(path, []byte("{"), 0o600)
		if code, out, errOut := call(t, "key", "state", rightsPath); code != 1 || out != "" || !strings.Contains(errOut, path) {
			t.Fatalf("broken %s: %d %q %q", broken, code, out, errOut)
		}
	}
}

// key sync withdraws the personal key of a holder with no brain left: the
// key would open nothing, and the page would still show it.
func TestKeySyncRevokesThePersonalKeyOfAUserWithNoBrain(t *testing.T) {
	rightsPath, _, personal, _ := withPersonal(t)
	call(t, "key", "sync", rightsPath)
	stay, _ := keys.IssuePersonal(personal, "mdupont", time.Now())
	gone, _ := keys.IssuePersonal(personal, "departed", time.Now())
	if code, out, _ := call(t, "key", "sync", rightsPath, "--dry-run"); code != 0 || out != "would revoke the personal key of departed\n" {
		t.Fatalf("dry run: %d %q", code, out)
	}
	if _, err := keys.PersonalHolder(personal, gone); err != nil {
		t.Fatal("the dry run revoked")
	}
	if code, out, _ := call(t, "key", "sync", rightsPath); code != 0 || out != "revoked the personal key of departed\n" {
		t.Fatalf("sync: %d %q", code, out)
	}
	if _, err := keys.PersonalHolder(personal, gone); err == nil {
		t.Fatal("the key of a user with no brain still opens")
	}
	if user, _ := keys.PersonalHolder(personal, stay); user != "mdupont" {
		t.Fatal("the key of a user with a brain was revoked")
	}
	if code, out, _ := call(t, "key", "sync", rightsPath); code != 0 || out != "nothing to do\n" {
		t.Fatalf("a second sync: %d %q", code, out)
	}
	// A revocation that cannot be written stops the sync with its error.
	_, _ = keys.IssuePersonal(personal, "departed", time.Now())
	_ = os.MkdirAll(filepath.Join(personal+".tmp", "held"), 0o700)
	if code, out, errOut := call(t, "key", "sync", rightsPath); code != 1 || out != "" || !strings.Contains(errOut, "write "+personal) {
		t.Fatalf("sync with a failed write: %d %q %q", code, out, errOut)
	}
	_ = os.WriteFile(personal, []byte("{"), 0o600)
	if code, _, errOut := call(t, "key", "sync", rightsPath); code != 1 || !strings.Contains(errOut, personal) {
		t.Fatalf("sync with a broken personal file: %d %q", code, errOut)
	}
}

// The anonymous login gets no personal key: its keys are no one's.
func TestKeyPersonalRefusesTheAnonymousLogin(t *testing.T) {
	rightsPath, _, personal, _ := withPersonal(t)
	data, _ := os.ReadFile(rightsPath)
	text := strings.Replace(string(data), "acme: [mdupont, lfoletti]", "acme: [mdupont, lfoletti]\n  visitors: [guest]", 1)
	text = strings.Replace(text, "readers: [group:acme]", "readers: [group:acme, group:visitors]", 1) + "anonymous: guest\n"
	if err := os.WriteFile(rightsPath, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"issue", "renew"} {
		if code, out, errOut := call(t, "key", "personal", verb, rightsPath, "guest"); code != 1 || out != "" || !strings.Contains(errOut, "anonymous login") {
			t.Fatalf("%s: %d %q %q", verb, code, out, errOut)
		}
	}
	if _, err := os.Stat(personal); !os.IsNotExist(err) {
		t.Fatal("a refused issue wrote the file")
	}
}
