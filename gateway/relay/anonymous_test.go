package relay

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/lastuse"
	"github.com/lfoletti/thalamus/gateway/rights"
)

// keyless opens the federated endpoint without an Authorization header.
func (b *bench) keyless(t *testing.T) *mcp.ClientSession {
	t.Helper()
	tr := &mcp.StreamableClientTransport{Endpoint: b.url + "/mcp", HTTPClient: http.DefaultClient, MaxRetries: -1}
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func anonymousBench(t *testing.T) *bench {
	t.Helper()
	return startWith(t, func(y string) string { return strings.Replace(y, "groups: {}", "groups: {}\nanonymous: mdupont", 1) })
}

// With anonymous set, a call to /mcp that shows no key is served as that
// login: it lists and reads that login's brains, with that login's keys, and
// its audit line says it was anonymous.
func TestACallWithoutAKeyIsServedAsTheAnonymousLogin(t *testing.T) {
	b := anonymousBench(t)
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	b.brain.hits = map[string][]fakeHit{"team-acme": {{"a-1", "Ledger plan", "The ledger moves on Sunday."}}}
	s := b.keyless(t)
	got := decode[[]struct {
		Brain  string `json:"brain"`
		Access string `json:"access"`
	}](t, mustCall(t, s, "th_brains", nil))
	if len(got) != 1 || got[0].Brain != "team/acme" || got[0].Access != "read" {
		t.Fatalf("brains: %+v", got)
	}
	rec := decode[recallOut](t, mustCall(t, s, "th_recall", map[string]any{"query": "ledger"}))
	if len(rec.Results) != 1 || rec.Results[0].KnowledgeID != "a-1" {
		t.Fatalf("recall: %+v", rec)
	}
	if b.brain.bearers["team-acme"] != "Bearer "+k.Secret {
		t.Fatalf("bearers: %+v", b.brain.bearers)
	}
	l := b.auditLines(t)[0]
	if l["user"] != "mdupont" || l["tool"] != "th_recall" || l["anonymous"] != true {
		t.Fatalf("audit: %+v", l)
	}
	// It may not write.
	if res := mustCall(t, s, "th_add", map[string]any{"brain": "team/acme", "content": "x"}); !res.IsError || !strings.Contains(text(res), "may not write") {
		t.Fatalf("th_add: %+v", res)
	}
	// A call with a key of the anonymous login is marked anonymous too.
	mustCall(t, b.federated(t, k.Secret), "th_recall", map[string]any{"query": "ledger"})
	if lines := b.auditLines(t); lines[len(lines)-1]["anonymous"] != true {
		t.Fatalf("anonymous login's key: %+v", lines[len(lines)-1])
	}
	// So is a call to the endpoint of one brain with such a key.
	one, err := b.session(t, "team/acme", k.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = one.Close() }()
	mustCall(t, one, "knowledge_get", map[string]any{"knowledge_id": "doc-1", "collection": "team-acme"})
	if lines := b.auditLines(t); lines[len(lines)-1]["anonymous"] != true || lines[len(lines)-1]["key"] == "" {
		t.Fatalf("anonymous login's key on one brain: %+v", lines[len(lines)-1])
	}
	// A caller with another key is still known by it, and not marked anonymous.
	kl, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	mustCall(t, b.federated(t, kl.Secret), "th_recall", map[string]any{"query": "ledger", "brains": []string{"team/acme"}})
	lines := b.auditLines(t)
	if l := lines[len(lines)-1]; l["user"] != "lfoletti" || l["anonymous"] != nil {
		t.Fatalf("keyed audit: %+v", l)
	}
}

// Only a request with no Authorization header at all is anonymous: a header
// that is not a key the gateway issued is refused, as is a call without a
// key to the endpoint of one brain, and the REST face.
func TestOnlyACallWithoutAnAuthorizationHeaderToMcpIsAnonymous(t *testing.T) {
	b := anonymousBench(t)
	_, _ = keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	for _, c := range []struct {
		name, path, header string
		want               int
	}{
		{"no header", "/mcp", "", http.StatusOK},
		{"empty header", "/mcp", "empty", http.StatusUnauthorized},
		{"empty bearer", "/mcp", "Bearer ", http.StatusUnauthorized},
		{"unknown key", "/mcp", "Bearer nope", http.StatusUnauthorized},
		{"another scheme", "/mcp", "Basic eDp5", http.StatusUnauthorized},
		{"one brain", "/mcp/team/acme", "", http.StatusUnauthorized},
		{"rest", "/v1/brains", "", http.StatusUnauthorized},
	} {
		method := http.MethodPost
		if c.path == "/v1/brains" {
			method = http.MethodGet
		}
		req, _ := http.NewRequest(method, b.url+c.path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		switch c.header {
		case "":
		case "empty":
			req.Header["Authorization"] = []string{""}
		default:
			req.Header.Set("Authorization", c.header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Fatalf("%s: got %d, want %d", c.name, resp.StatusCode, c.want)
		}
	}
}

// The anonymous caller follows the rights: when the file names another
// login, a keyless call is served as the new one.
func TestTheAnonymousCallerFollowsTheLogin(t *testing.T) {
	b := anonymousBench(t)
	brains := func() string {
		got := decode[[]struct {
			Brain string `json:"brain"`
		}](t, mustCall(t, b.keyless(t), "th_brains", nil))
		var names []string
		for _, g := range got {
			names = append(names, g.Brain)
		}
		return strings.Join(names, ",")
	}
	if got := brains(); got != "team/acme" {
		t.Fatalf("mdupont: %s", got)
	}
	other := b.rights.Brains["team/other"]
	other.Readers = []string{"user:guest"}
	b.rights.Brains["team/other"] = other
	b.rights.Anonymous = "guest"
	if got := brains(); got != "team/other" {
		t.Fatalf("guest: %s", got)
	}
}

// A keyless caller keeps no session: the answer to initialize carries no
// session id, and a keyless request that names the session of a keyed
// caller is served as the anonymous login, not in that session.
func TestAKeylessCallerKeepsNoSession(t *testing.T) {
	b := anonymousBench(t)
	post := func(body, sid, header string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodPost, b.url+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(data)
	}
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	if r, _ := post(init, "", ""); r.StatusCode != http.StatusOK || r.Header.Get("Mcp-Session-Id") != "" {
		t.Fatalf("keyless: %d, session %q", r.StatusCode, r.Header.Get("Mcp-Session-Id"))
	}
	k, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	keyed, _ := post(init, "", "Bearer "+k.Secret)
	sid := keyed.Header.Get("Mcp-Session-Id")
	if keyed.StatusCode != http.StatusOK || sid == "" {
		t.Fatalf("keyed: %d, session %q", keyed.StatusCode, sid)
	}
	r, body := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"th_brains","arguments":{}}}`, sid, "")
	if r.StatusCode != http.StatusOK || !strings.Contains(body, `\"access\":\"read\"`) || strings.Contains(body, "write") {
		t.Fatalf("keyless in a keyed session: %d %s", r.StatusCode, body)
	}
}

// The keys of the anonymous login are handed to no one: /v1/login refuses
// the identity whose login it is.
func TestLoginRefusesTheAnonymousLogin(t *testing.T) {
	b := anonymousBench(t)
	p := newIDP(t)
	b.rights.Identity = &rights.Identity{Issuer: p.srv.URL, Audience: "thalamus", StripDomain: true, Domain: "acme.example"}
	if status, body := b.rest(t, http.MethodPost, "/v1/login", p.token(t, "mdupont@acme.example"), ""); status != http.StatusForbidden || !strings.Contains(body, "anonymous login") {
		t.Fatalf("%d %s", status, body)
	}
	if status, _ := b.rest(t, http.MethodPost, "/v1/login", p.token(t, "lfoletti@acme.example"), ""); status != http.StatusOK {
		t.Fatalf("another login: %d", status)
	}
}

// The gateway keeps the day of the anonymous login's last call.
func TestTheAnonymousLoginsLastCallIsKept(t *testing.T) {
	last := filepath.Join(t.TempDir(), "last.json")
	b := startWith(t, func(y string) string {
		return strings.Replace(y, "groups: {}", "groups: {}\nanonymous: mdupont\nlast_use: "+last, 1)
	})
	mustCall(t, b.keyless(t), "th_brains", nil)
	if got, _ := lastuse.Read(last); got["mdupont"].Gateway == "" {
		t.Fatalf("last use: %+v", got)
	}
}

// Without anonymous in the rights, no audit line is marked anonymous, not
// even one that names no user.
func TestNoLineIsAnonymousWithoutTheSetting(t *testing.T) {
	b := start(t)
	New(rights.Static(b.rights), b.a).note(Entry{Brain: "team/acme", Tool: "th_get", OK: true})
	if l := b.auditLines(t)[0]; l["tool"] != "th_get" || l["anonymous"] != nil {
		t.Fatalf("audit: %+v", l)
	}
}

// The federated server of a caller is built once and kept, as long as its
// instructions do not change.
func TestTheFederatedServerIsKept(t *testing.T) {
	b := anonymousBench(t)
	s := New(rights.Static(b.rights), b.a)
	first := s.federatedOf("anonymous:mdupont", "mdupont", true)
	if s.federatedOf("anonymous:mdupont", "mdupont", true) != first {
		t.Fatal("the server is not kept")
	}
	// An edit of the instructions replaces the server, it does not add one.
	acme := b.rights.Brains["team/acme"]
	for _, text := range []string{"One.", "Two.", "Three."} {
		acme.Instructions = text
		b.rights.Brains["team/acme"] = acme
		if s.federatedOf("anonymous:mdupont", "mdupont", true) == first {
			t.Fatal("the server did not follow the instructions")
		}
	}
	if len(s.sessions) != 1 {
		t.Fatalf("servers kept: %d", len(s.sessions))
	}
}

// The keyless path keeps the checks of the keyed one: the bound of the body
// and the refusal of a foreign Host on the loopback.
func TestTheKeylessPathKeepsTheBodyBoundAndTheHostCheck(t *testing.T) {
	b := anonymousBench(t)
	big, _ := http.NewRequest(http.MethodPost, b.url+"/mcp", strings.NewReader(strings.Repeat("x", maxBody+1)))
	big.Header.Set("Content-Type", "application/json")
	big.Header.Set("Accept", "application/json, text/event-stream")
	if resp, err := http.DefaultClient.Do(big); err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("big body: %v %v", resp, err)
	}
	req, _ := http.NewRequest(http.MethodPost, b.url+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Host = "evil.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign host: %d", resp.StatusCode)
	}
}
