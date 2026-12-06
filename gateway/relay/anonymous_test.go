package relay

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lfoletti/thalamus/gateway/keys"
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
	// A caller with a key is still known by it, and not marked anonymous.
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
		if c.header != "" {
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

// The anonymous server follows the rights: when the file names another
// login, a keyless call is served as the new one, not from a cached server.
func TestTheAnonymousServerFollowsTheLogin(t *testing.T) {
	b := anonymousBench(t)
	s := New(rights.Static(b.rights), b.a)
	req, _ := http.NewRequest(http.MethodPost, "/mcp", nil)
	srv1, first, _, err := s.admitFederated(req)
	if err != nil || first != "mdupont" {
		t.Fatalf("first: %q %v", first, err)
	}
	b.rights.Anonymous = "lfoletti"
	srv2, second, _, err := s.admitFederated(req)
	if err != nil || second != "lfoletti" || srv2 == srv1 {
		t.Fatalf("second: %q %v", second, err)
	}
	if again, _, _, _ := s.admitFederated(req); again != srv2 {
		t.Fatal("the anonymous server is not kept")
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
