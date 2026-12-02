package relay

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/rights"
)

// withPersonal starts the bench with a file of personal keys declared.
func withPersonal(t *testing.T) (*bench, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "personal.json")
	return startWith(t, func(y string) string { return y + "personal_keys: " + path + "\n" }), path
}

// The personal key is the one key of the post: it names the user, and the
// gateway reaches each brain with the key it holds for the user there.
func TestAPersonalKeyOpensTheGatewayForItsHolder(t *testing.T) {
	b, path := withPersonal(t)
	brainKey, err := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	if err != nil {
		t.Fatal(err)
	}
	personal, err := keys.IssuePersonal(path, "lfoletti", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	status, body := b.rest(t, http.MethodGet, "/v1/brains", personal, "")
	if status != http.StatusOK || !strings.Contains(body, `"brain":"team/acme"`) || !strings.Contains(body, `"brain":"team/other"`) {
		t.Fatalf("personal key: %d %s", status, body)
	}
	// A key of a brain still opens: the posts that hold one keep working.
	if status, body := b.rest(t, http.MethodGet, "/v1/brains", brainKey.Secret, ""); status != http.StatusOK {
		t.Fatalf("brain key: %d %s", status, body)
	}
	// The personal key is no key of the engine: it opens no brain directly.
	if _, err := b.session(t, "team/acme", personal); err == nil {
		t.Fatal("the personal key opened a brain's own endpoint")
	}
	for _, secret := range []string{keys.PersonalPrefix + "nope", personal + "x"} {
		if status, body := b.rest(t, http.MethodGet, "/v1/brains", secret, ""); status != http.StatusUnauthorized || !strings.Contains(body, "unknown key") {
			t.Fatalf("%q: %d %s", secret, status, body)
		}
	}
}

// Revoking or renewing the personal key cuts the post at once, whatever
// keys the brains still hold for the user.
func TestARevokedOrRenewedPersonalKeyNoLongerOpens(t *testing.T) {
	b, path := withPersonal(t)
	if _, err := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write); err != nil {
		t.Fatal(err)
	}
	old, _ := keys.IssuePersonal(path, "lfoletti", time.Now())
	if status, _ := b.rest(t, http.MethodGet, "/v1/brains", old, ""); status != http.StatusOK {
		t.Fatalf("before: %d", status)
	}
	fresh, err := keys.RenewPersonal(path, "lfoletti", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := b.rest(t, http.MethodGet, "/v1/brains", old, ""); status != http.StatusUnauthorized {
		t.Fatalf("the renewed key still opens: %d", status)
	}
	if status, _ := b.rest(t, http.MethodGet, "/v1/brains", fresh, ""); status != http.StatusOK {
		t.Fatalf("the new key: %d", status)
	}
	if err := keys.RevokePersonal(path, "lfoletti"); err != nil {
		t.Fatal(err)
	}
	if status, _ := b.rest(t, http.MethodGet, "/v1/brains", fresh, ""); status != http.StatusUnauthorized {
		t.Fatalf("the revoked key still opens: %d", status)
	}
}

// A personal key gives no right: a holder the rights name nowhere is refused.
func TestAPersonalKeyOfAUserWithNoBrainIsRefused(t *testing.T) {
	b, path := withPersonal(t)
	personal, _ := keys.IssuePersonal(path, "nobody", time.Now())
	if status, body := b.rest(t, http.MethodGet, "/v1/brains", personal, ""); status != http.StatusForbidden || !strings.Contains(body, "nobody no longer has access") {
		t.Fatalf("%d %s", status, body)
	}
}

// A broken file of personal keys is an error the gateway names, never a
// silent fall back to another way in.
func TestABrokenPersonalFileIsAnErrorOfTheGateway(t *testing.T) {
	b, path := withPersonal(t)
	k, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	_ = os.WriteFile(path, []byte("{"), 0o600)
	for _, secret := range []string{keys.PersonalPrefix + "x", k.Secret} {
		status, body := b.rest(t, http.MethodGet, "/v1/brains", secret, "")
		if secret == k.Secret {
			// A key of a brain is not looked up in the personal file.
			if status != http.StatusOK {
				t.Fatalf("brain key with a broken personal file: %d %s", status, body)
			}
			continue
		}
		if status != http.StatusInternalServerError || !strings.Contains(body, "personal keys") {
			t.Fatalf("%d %s", status, body)
		}
	}
}

// The personal key is enough to name the caller: the key files of the
// brains are not read for it.
func TestAPersonalKeyIsFoundWithoutReadingTheBrainsKeyFiles(t *testing.T) {
	b, path := withPersonal(t)
	personal, _ := keys.IssuePersonal(path, "lfoletti", time.Now())
	_ = os.WriteFile(b.keysFile, []byte("{"), 0o600)
	if status, body := b.rest(t, http.MethodGet, "/v1/brains", personal, ""); status != http.StatusOK || !strings.Contains(body, `"key":false`) {
		t.Fatalf("%d %s", status, body)
	}
}

// Without the file declared, the gateway knows no personal key.
func TestWithoutTheFileDeclaredNoPersonalKeyOpens(t *testing.T) {
	b := start(t)
	if b.rights.PersonalKeys != "" || b.rights.LastUse != "" {
		t.Fatalf("declared by default: %+v", b.rights)
	}
	path := filepath.Join(t.TempDir(), "personal.json")
	personal, _ := keys.IssuePersonal(path, "lfoletti", time.Now())
	if status, _ := b.rest(t, http.MethodGet, "/v1/brains", personal, ""); status != http.StatusUnauthorized {
		t.Fatalf("%d", status)
	}
}
