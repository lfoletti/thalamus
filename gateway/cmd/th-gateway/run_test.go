package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liliang-cn/cortexdb/v2/pkg/authz"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/rights"
	"github.com/lfoletti/thalamus/gateway/version"
)

func writeRights(t *testing.T, dir string) (rightsPath, keysPath string) {
	t.Helper()
	keysPath = filepath.Join(dir, "keys.json")
	rightsPath = filepath.Join(dir, "rights.yaml")
	text := "brains:\n  team/acme:\n    addr: 127.0.0.1:1\n    keys_file: " + keysPath + "\n    collection: team-acme\n    readers: [group:acme]\n    writers: [user:lfoletti]\ngroups:\n  acme: [mdupont]\n"
	if err := os.WriteFile(rightsPath, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return rightsPath, keysPath
}

func call(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

// A wrong command line is exit 2 with the usage; a command that fails is
// exit 1 with the error.
func TestTheCommandLineIsChecked(t *testing.T) {
	dir := t.TempDir()
	rightsPath, _ := writeRights(t, dir)
	for _, args := range [][]string{{}, {"rights"}, {"rights", "list", rightsPath}, {"rights", "check"}, {"key", "issue", rightsPath, "lfoletti"}, {"serve"}, {"serve", rightsPath, "--port", "1"}} {
		if code, _, stderr := call(t, args...); code != 2 || !strings.Contains(stderr, "usage:") {
			t.Fatalf("%v: code %d, stderr %q", args, code, stderr)
		}
	}
	if code, _, stderr := call(t, "rights", "check", filepath.Join(dir, "absent.yaml")); code != 1 || !strings.Contains(stderr, "absent.yaml") {
		t.Fatalf("absent file: code %d, stderr %q", code, stderr)
	}
}

// version, or --version, prints the build of the binary, so a deployment
// can be checked against the release it expects. With an argument it is a
// wrong command line.
func TestVersionIsPrinted(t *testing.T) {
	t.Cleanup(version.SetForTest("v9.9.9", nil))
	for _, arg := range []string{"version", "--version"} {
		if code, out, stderr := call(t, arg); code != 0 || out != "th-gateway v9.9.9\n" || stderr != "" {
			t.Fatalf("%s: %d %q %q", arg, code, out, stderr)
		}
	}
	if code, _, stderr := call(t, "version", "now"); code != 2 || !strings.Contains(stderr, "usage:") {
		t.Fatalf("version now: %d %q", code, stderr)
	}
}

// rights check lists the brains; rights of lists a user's grants.
func TestRightsCheckAndOf(t *testing.T) {
	rightsPath, _ := writeRights(t, t.TempDir())
	code, out, _ := call(t, "rights", "check", rightsPath)
	if code != 0 || !strings.Contains(out, "1 brain(s), 1 group(s)") || !strings.Contains(out, "team/acme  127.0.0.1:1  collection=team-acme  readers=1  writers=1") {
		t.Fatalf("check: %d %q", code, out)
	}
	code, out, _ = call(t, "rights", "of", rightsPath, "mdupont")
	if code != 0 || strings.TrimSpace(out) != "team/acme  read" {
		t.Fatalf("of: %d %q", code, out)
	}
	code, out, _ = call(t, "rights", "of", rightsPath, "stranger")
	if code != 0 || !strings.Contains(out, "stranger has access to no brain") {
		t.Fatalf("of stranger: %d %q", code, out)
	}
}

// key issue prints the secret alone, writes the confined key, and refuses a
// user without access or an unknown brain; key revoke removes it.
func TestKeyIssueAndRevoke(t *testing.T) {
	rightsPath, keysPath := writeRights(t, t.TempDir())
	code, out, _ := call(t, "key", "issue", rightsPath, "mdupont", "team/acme")
	secret := strings.TrimSpace(out)
	if code != 0 || len(secret) < 32 || strings.Contains(secret, "\n") {
		t.Fatalf("issue: %d %q", code, out)
	}
	ks, err := authz.Load(keysPath)
	if err != nil {
		t.Fatal(err)
	}
	k, ok := ks.Lookup(secret)
	if !ok || k.ID != "th/mdupont/team/acme" || k.Clearance != authz.ReadOnly || strings.Join(k.Scope.Collections, ",") != "team-acme" {
		t.Fatalf("key: %+v %v", k, ok)
	}
	if code, _, stderr := call(t, "key", "issue", rightsPath, "stranger", "team/acme"); code != 1 || !strings.Contains(stderr, "no access") {
		t.Fatalf("stranger: %d %q", code, stderr)
	}
	if code, _, stderr := call(t, "key", "issue", rightsPath, "lfoletti", "team/acm"); code != 1 || !strings.Contains(stderr, "unknown brain") {
		t.Fatalf("unknown brain: %d %q", code, stderr)
	}
	if code, out, _ := call(t, "key", "revoke", rightsPath, "mdupont", "team/acme"); code != 0 || !strings.Contains(out, "revoked th/mdupont/team/acme") {
		t.Fatalf("revoke: %d %q", code, out)
	}
	if code, _, stderr := call(t, "key", "revoke", rightsPath, "mdupont", "team/acme"); code != 1 || !strings.Contains(stderr, "no key") {
		t.Fatalf("revoke again: %d %q", code, stderr)
	}
	if code, _, stderr := call(t, "key", "revoke", rightsPath, "mdupont", "team/acm"); code != 1 || !strings.Contains(stderr, "unknown brain") {
		t.Fatalf("revoke unknown brain: %d %q", code, stderr)
	}
}

// serve listens, prints its address, answers on /mcp/<brain>, and stops
// when the context ends. A port in use, a bad rights file and an audit file
// that cannot be opened are exit 1.
func TestServeListensAndStops(t *testing.T) {
	dir := t.TempDir()
	rightsPath, _ := writeRights(t, dir)
	audit := filepath.Join(dir, "audit.jsonl")
	ctx, cancel := context.WithCancel(context.Background())
	out, errOut := &lockedBuffer{}, &lockedBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"serve", rightsPath, "--listen", "127.0.0.1:0", "--audit", audit}, out, errOut)
	}()
	var addr string
	for i := 0; i < 100 && addr == ""; i++ {
		time.Sleep(20 * time.Millisecond)
		if line := out.String(); strings.Contains(line, "listening on http://") {
			addr = strings.Fields(strings.SplitN(line, "http://", 2)[1])[0]
		}
	}
	if addr == "" {
		t.Fatalf("no address printed: %q", out.String())
	}
	resp, err := http.Post("http://"+addr+"/mcp/team/acme", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if code, _, stderr := call(t, "serve", rightsPath, "--listen", addr, "--audit", audit); code != 1 || !strings.Contains(stderr, "listen") {
		t.Fatalf("port in use: %d %q", code, stderr)
	}
	// A broken rights file while serving: the previous rights stay, and
	// stderr says so.
	if err := os.WriteFile(rightsPath, []byte("brains: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(rightsPath, later, later); err != nil {
		t.Fatal(err)
	}
	if resp, err := http.Post("http://"+addr+"/mcp/team/acme", "application/json", strings.NewReader("{}")); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("after a broken file: %v %v", err, resp)
	} else {
		_ = resp.Body.Close()
	}
	if !strings.Contains(errOut.String(), "the previous rights stay in force") {
		t.Fatalf("stderr: %q", errOut.String())
	}
	rightsPath, _ = writeRights(t, dir)
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("serve exited %d", code)
	}
	if _, err := os.Stat(audit); err != nil {
		t.Fatalf("audit file: %v", err)
	}
	if code, _, stderr := call(t, "serve", filepath.Join(dir, "absent.yaml")); code != 1 || !strings.Contains(stderr, "absent.yaml") {
		t.Fatalf("bad rights: %d %q", code, stderr)
	}
	if code, _, stderr := call(t, "serve", rightsPath, "--listen", "127.0.0.1:0", "--audit", filepath.Join(dir, "missing", "a.jsonl")); code != 1 || !strings.Contains(stderr, "audit") {
		t.Fatalf("bad audit: %d %q", code, stderr)
	}
}

// lockedBuffer is a bytes.Buffer the test may read while serve writes it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func writeRightsTwo(t *testing.T, dir string) (rightsPath, keysPath string) {
	t.Helper()
	keysPath = filepath.Join(dir, "keys.json")
	rightsPath = filepath.Join(dir, "rights.yaml")
	text := "brains:\n  team/acme:\n    addr: 127.0.0.1:1\n    keys_file: " + keysPath + "\n    collection: team-acme\n    readers: [group:acme]\n    writers: [user:lfoletti]\n  org/ref:\n    addr: 127.0.0.1:1\n    keys_file: " + keysPath + "\n    writers: [user:kmlead]\ngroups:\n  acme: [mdupont, lfoletti]\n"
	if err := os.WriteFile(rightsPath, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return rightsPath, keysPath
}

// key list shows, per brain, who holds a key and whether it still matches
// the right: ok, no right any more, clearance or collection out of date.
func TestKeyListShowsTheKeysAgainstTheRights(t *testing.T) {
	rightsPath, keysPath := writeRightsTwo(t, t.TempDir())
	if err := os.WriteFile(keysPath, []byte(`{"keys":[{"id":"operator","secret":"op","clearance":"read-write"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ user, brain, coll, access string }{
		{"lfoletti", "team/acme", "team-acme", "write"},
		{"mdupont", "team/acme", "old-coll", "read"},
		{"ghost", "team/acme", "team-acme", "read"},
		{"kmlead", "org/ref", "", "read"},
	} {
		a := map[string]rights.Access{"read": rights.Read, "write": rights.Write}[c.access]
		if _, err := keys.Issue(keysPath, c.user, c.brain, c.coll, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := keys.Issue(keysPath, "other", "org/ref", "some-coll", rights.Write); err != nil {
		t.Fatal(err)
	}
	code, out, _ := call(t, "key", "list", rightsPath)
	want := "org/ref  kmlead  read-only  stale: right is write\n" +
		"org/ref  other  read-write  stale: no right\n" +
		"team/acme  ghost  read-only  stale: no right\n" +
		"team/acme  lfoletti  read-write  ok\n" +
		"team/acme  mdupont  read-only  stale: collection is team-acme\n" +
		"1 other key(s) in " + keysPath + "\n"
	if code != 0 || out != want {
		t.Fatalf("code %d, out:\n%s\nwant:\n%s", code, out, want)
	}
	if err := os.WriteFile(keysPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := call(t, "key", "list", rightsPath); code != 1 || !strings.Contains(stderr, "keys.json") {
		t.Fatalf("broken file: %d %q", code, stderr)
	}
}

// key sync issues the missing keys, replaces the stale ones (new secret),
// revokes the ones without a right, prints each action with the secret
// when there is one, and does nothing the second time. --dry-run prints
// the plan and changes nothing.
func TestKeySyncBringsTheKeysToTheRights(t *testing.T) {
	rightsPath, keysPath := writeRightsTwo(t, t.TempDir())
	if _, err := keys.Issue(keysPath, "ghost", "team/acme", "team-acme", rights.Read); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Issue(keysPath, "mdupont", "team/acme", "old-coll", rights.Read); err != nil {
		t.Fatal(err)
	}
	code, out, _ := call(t, "key", "sync", rightsPath, "--dry-run")
	if code != 0 || out != "would issue th/kmlead/org/ref\nwould revoke th/ghost/team/acme\nwould issue th/lfoletti/team/acme\nwould reissue th/mdupont/team/acme\n" {
		t.Fatalf("dry run: %d %q", code, out)
	}
	ks, _ := authz.Load(keysPath)
	if _, ok := ks.Lookup("x"); ok || len(keysOf(t, keysPath)) != 2 {
		t.Fatal("the dry run changed the file")
	}
	code, out, _ = call(t, "key", "sync", rightsPath)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 4 || !strings.HasPrefix(lines[0], "issued th/kmlead/org/ref ") || lines[1] != "revoked th/ghost/team/acme" || !strings.HasPrefix(lines[2], "issued th/lfoletti/team/acme ") || !strings.HasPrefix(lines[3], "reissued th/mdupont/team/acme ") {
		t.Fatalf("sync: %d %q", code, out)
	}
	secret := strings.Fields(lines[3])[2]
	held := keysOf(t, keysPath)
	if len(held) != 3 {
		t.Fatalf("file: %+v", held)
	}
	for _, k := range held {
		switch k.ID {
		case "th/mdupont/team/acme":
			if k.Secret != secret || strings.Join(k.Scope.Collections, ",") != "team-acme" {
				t.Fatalf("mdupont: %+v", k)
			}
		case "th/kmlead/org/ref":
			if !k.Scope.IsZero() || k.Clearance != authz.ReadWrite {
				t.Fatalf("kmlead: %+v", k)
			}
		case "th/lfoletti/team/acme":
		default:
			t.Fatalf("unexpected %+v", k)
		}
	}
	if code, out, _ := call(t, "key", "sync", rightsPath); code != 0 || out != "nothing to do\n" {
		t.Fatalf("second sync: %d %q", code, out)
	}
	if code, out, _ := call(t, "key", "list", rightsPath); code != 0 || strings.Contains(out, "stale") || strings.Count(out, "  ok\n") != 3 {
		t.Fatalf("list after sync: %d %q", code, out)
	}
	if code, _, stderr := call(t, "key", "sync", rightsPath, "--nope"); code != 2 || !strings.Contains(stderr, "usage") {
		t.Fatalf("bad flag: %d %q", code, stderr)
	}
	if err := os.WriteFile(keysPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := call(t, "key", "sync", rightsPath); code != 1 || !strings.Contains(stderr, "keys.json") {
		t.Fatalf("broken file: %d %q", code, stderr)
	}
}

func keysOf(t *testing.T, path string) []authz.Key {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Keys []authz.Key `json:"keys"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f.Keys
}

// A key with a collection on a brain that is the whole server is stale.
func TestAKeyWithACollectionOnAWholeServerIsStale(t *testing.T) {
	rightsPath, keysPath := writeRightsTwo(t, t.TempDir())
	if _, err := keys.Issue(keysPath, "kmlead", "org/ref", "some-coll", rights.Write); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := call(t, "key", "list", rightsPath); code != 0 || out != "org/ref  kmlead  read-write  stale: brain is the whole server\n" {
		t.Fatalf("%d %q", code, out)
	}
}

// key sync stops at the first action that fails and names the file; a
// missing rights file or none given is an error.
func TestKeySyncStopsOnAFailedAction(t *testing.T) {
	for _, verb := range []string{"issue", "revoke"} {
		dir := t.TempDir()
		rightsPath, keysPath := writeRightsTwo(t, dir)
		if verb == "revoke" {
			if _, err := keys.Issue(keysPath, "ghost", "team/acme", "team-acme", rights.Read); err != nil {
				t.Fatal(err)
			}
			// A first sync settles everything, ghost included; ghost's key is
			// put back so that the revoke is the only action pending.
			if _, _, err := call(t, "key", "sync", rightsPath); err != "" {
				t.Fatal(err)
			}
			if _, err := keys.Issue(keysPath, "ghost", "team/acme", "team-acme", rights.Read); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := call(t, "key", "sync", rightsPath)
		_ = os.Chmod(dir, 0o700)
		if code != 1 || !strings.Contains(stderr, "keys.json") {
			t.Fatalf("%s: code %d, stderr %q", verb, code, stderr)
		}
	}
	if code, _, stderr := call(t, "key", "sync"); code != 2 || !strings.Contains(stderr, "usage") {
		t.Fatalf("no file: %d %q", code, stderr)
	}
	if code, _, stderr := call(t, "key", "sync", filepath.Join(t.TempDir(), "absent.yaml")); code != 1 || !strings.Contains(stderr, "absent.yaml") {
		t.Fatalf("absent file: %d %q", code, stderr)
	}
}

// A brain with a pyramid gives its keys both collections: key issue writes
// them, a key with the brain's collection only is stale, and key sync
// reissues it.
func TestAKeyFollowsThePyramidOfItsBrain(t *testing.T) {
	dir := t.TempDir()
	rightsPath, keysPath := writeRights(t, dir)
	data, _ := os.ReadFile(rightsPath)
	if err := os.WriteFile(rightsPath, []byte(strings.Replace(string(data), "    collection: team-acme\n", "    collection: team-acme\n    pyramid: {collection: acme-pyramid}\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Issue(keysPath, "mdupont", "team/acme", "team-acme", rights.Read); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := call(t, "key", "list", rightsPath); code != 0 || out != "team/acme  mdupont  read-only  stale: collections are team-acme, acme-pyramid\n" {
		t.Fatalf("list: %d %q", code, out)
	}
	if code, _, stderr := call(t, "key", "issue", rightsPath, "lfoletti", "team/acme"); code != 0 {
		t.Fatalf("issue: %d %s", code, stderr)
	}
	if code, out, _ := call(t, "key", "sync", rightsPath); code != 0 || !strings.HasPrefix(out, "reissued th/mdupont/team/acme ") {
		t.Fatalf("sync: %d %q", code, out)
	}
	for _, k := range keysOf(t, keysPath) {
		if strings.Join(k.Scope.Collections, ",") != "team-acme,acme-pyramid" {
			t.Fatalf("key %s: %v", k.ID, k.Scope.Collections)
		}
	}
	if code, out, _ := call(t, "key", "list", rightsPath); code != 0 || strings.Count(out, "  ok\n") != 2 {
		t.Fatalf("after sync: %d %q", code, out)
	}
}

// rights check names the languages of each brain's attribution.
func TestRightsCheckListsTheAttributions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rights.yaml")
	text := "brains:\n  team/acme:\n    addr: 127.0.0.1:1\n    keys_file: k.json\n    collection: team-acme\n    readers: [user:mdupont]\n    attribution: {fr: Par Acme., en: By Acme.}\n  team/other:\n    addr: 127.0.0.1:1\n    keys_file: k.json\n    collection: other\n    readers: [user:mdupont]\ngroups: {}\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := call(t, "rights", "check", path)
	if code != 0 || !strings.Contains(out, "team/acme  127.0.0.1:1  collection=team-acme  readers=1  writers=0  attribution=en,fr\n") || !strings.Contains(out, "team/other  127.0.0.1:1  collection=other  readers=1  writers=0\n") {
		t.Fatalf("check: %d %q", code, out)
	}
}

// An address other machines reach needs TLS, or --plain-http that says a
// TLS proxy stands in front: the keys and the brains' text would travel in
// clear. Loopback needs neither.
func TestServeRefusesPlainHTTPOffLoopback(t *testing.T) {
	dir := t.TempDir()
	rightsPath, _ := writeRights(t, dir)
	audit := filepath.Join(dir, "audit.jsonl")
	for _, args := range [][]string{
		{"serve", rightsPath, "--listen", "0.0.0.0:0", "--audit", audit},
		{"serve", rightsPath, "--listen", ":0", "--audit", audit},
		{"serve", rightsPath, "--listen", "192.0.2.1:0", "--audit", audit},
	} {
		if code, stderr := callBriefly(t, args...); code != 2 || !strings.Contains(stderr, "--plain-http") {
			t.Fatalf("%v: %d %q", args, code, stderr)
		}
	}
	for _, args := range [][]string{
		{"serve", rightsPath, "--tls-cert", "c.pem", "--audit", audit},
		{"serve", rightsPath, "--tls-key", "k.pem", "--audit", audit},
	} {
		if code, stderr := callBriefly(t, args...); code != 2 || !strings.Contains(stderr, "together") {
			t.Fatalf("%v: %d %q", args, code, stderr)
		}
	}
	if code, _, stderr := call(t, "serve"); code != 2 || !strings.Contains(stderr, "--plain-http") || !strings.Contains(stderr, "--tls-cert") {
		t.Fatalf("usage: %q", stderr)
	}
	for addr, want := range map[string]bool{"127.0.0.1:8787": true, "[::1]:8787": true, "localhost:8787": true, "0.0.0.0:8787": false, ":8787": false, "10.0.0.5:8787": false, "nonsense": false, "example.com:8787": false} {
		if loopback(addr) != want {
			t.Errorf("loopback(%q) = %v", addr, !want)
		}
	}
	addr, stop := serveUntil(t, "serve", rightsPath, "--listen", "0.0.0.0:0", "--plain-http", "--audit", audit)
	if !strings.HasPrefix(addr, "http://") {
		t.Fatalf("plain: %q", addr)
	}
	stop()
}

// With a certificate the gateway serves HTTPS, and says so.
func TestServeSpeaksTLS(t *testing.T) {
	dir := t.TempDir()
	rightsPath, _ := writeRights(t, dir)
	cert, key := selfSigned(t, dir)
	addr, stop := serveUntil(t, "serve", rightsPath, "--listen", "0.0.0.0:0", "--tls-cert", cert, "--tls-key", key, "--audit", filepath.Join(dir, "audit.jsonl"))
	defer stop()
	if !strings.HasPrefix(addr, "https://") {
		t.Fatalf("tls: %q", addr)
	}
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(addr, "https://"))
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := client.Post("https://127.0.0.1:"+port+"/mcp/team/acme", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || resp.TLS == nil {
		t.Fatalf("status %d, tls %v", resp.StatusCode, resp.TLS != nil)
	}
	if resp, err := http.Post("http://127.0.0.1:"+port+"/mcp/team/acme", "application/json", strings.NewReader("{}")); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			t.Fatal("plain HTTP answered on the TLS port")
		}
	}
}

// callBriefly runs a command that must refuse at once: a serve that starts
// instead stops after a second with exit 0, so the test fails fast.
func callBriefly(t *testing.T, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var out, errb lockedBuffer
	code := run(ctx, args, &out, &errb)
	return code, errb.String()
}

// serveUntil runs serve until stop, and returns the scheme and address it
// printed.
func serveUntil(t *testing.T, args ...string) (addr string, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	out, errOut := &lockedBuffer{}, &lockedBuffer{}
	done := make(chan int, 1)
	go func() { done <- run(ctx, args, out, errOut) }()
	for i := 0; i < 100 && addr == ""; i++ {
		time.Sleep(20 * time.Millisecond)
		if line := out.String(); strings.Contains(line, "listening on ") {
			addr = strings.Fields(strings.SplitN(line, "listening on ", 2)[1])[0]
		}
	}
	if addr == "" {
		cancel()
		t.Fatalf("no address printed: %q %q", out.String(), errOut.String())
	}
	return addr, func() {
		cancel()
		if code := <-done; code != 0 {
			t.Fatalf("serve exited %d: %s", code, errOut.String())
		}
	}
}

func selfSigned(t *testing.T, dir string) (certFile, keyFile string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "thalamus"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}
