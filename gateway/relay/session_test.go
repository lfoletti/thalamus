package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/rights"
)

const (
	initBody   = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	listCall   = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	brainsCall = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"th_brains","arguments":{}}}`
)

// rawMCP is one MCP request as a plain HTTP client sends it: the bearer and
// the session id are the caller's to choose.
func rawMCP(t *testing.T, method, url, secret, sid, body string) (status int, session, answer string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
		req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("Mcp-Session-Id"), string(data)
}

// open starts a session on url with a key and returns its id.
func open(t *testing.T, url, secret string) string {
	t.Helper()
	status, sid, body := rawMCP(t, http.MethodPost, url, secret, "", initBody)
	if status != http.StatusOK || sid == "" {
		t.Fatalf("initialize: %d %q %s", status, sid, body)
	}
	rawMCP(t, http.MethodPost, url, secret, sid, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return sid
}

// A session answers its opener only. Another caller with a key of their own
// and the opener's session id would otherwise call with the opener's rights:
// the MCP server of a session is built for one user.
func TestASessionAnswersItsOpenerOnly(t *testing.T) {
	b, path := withPersonal(t)
	_, _ = keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	_, _ = keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	writer, _ := keys.IssuePersonal(path, "lfoletti", time.Now())
	reader, _ := keys.IssuePersonal(path, "mdupont", time.Now())
	url := b.url + "/mcp"
	sid := open(t, url, writer)

	if status, _, body := rawMCP(t, http.MethodPost, url, writer, sid, brainsCall); status != http.StatusOK || !strings.Contains(body, "team/other") {
		t.Fatalf("the opener on its session: %d %s", status, body)
	}
	status, _, body := rawMCP(t, http.MethodPost, url, reader, sid, brainsCall)
	if status != http.StatusForbidden || !strings.Contains(body, "another caller") || strings.Contains(body, "team/other") || strings.Contains(body, "lfoletti") {
		t.Fatalf("another caller on the session: %d %s", status, body)
	}
	// Nor may another caller end it.
	if status, _, _ := rawMCP(t, http.MethodDelete, url, reader, sid, ""); status != http.StatusForbidden {
		t.Fatalf("another caller ends the session: %d", status)
	}
	if status, _, _ := rawMCP(t, http.MethodPost, url, writer, sid, brainsCall); status != http.StatusOK {
		t.Fatalf("the opener after the attempts: %d", status)
	}
	// A renewed key is the same user: the session goes on. Revoked, it is
	// cut, and stays closed to the other caller.
	fresh, _ := keys.RenewPersonal(path, "lfoletti", time.Now())
	if status, _, _ := rawMCP(t, http.MethodPost, url, fresh, sid, brainsCall); status != http.StatusOK {
		t.Fatalf("the opener with a renewed key: %d", status)
	}
	_ = keys.RevokePersonal(path, "lfoletti")
	if status, _, _ := rawMCP(t, http.MethodPost, url, fresh, sid, brainsCall); status != http.StatusUnauthorized {
		t.Fatalf("the revoked opener: %d", status)
	}
	if status, _, _ := rawMCP(t, http.MethodPost, url, reader, sid, brainsCall); status != http.StatusForbidden {
		t.Fatalf("another caller after the revocation: %d", status)
	}
	// The other caller's own session is theirs.
	own := open(t, url, reader)
	if status, _, body := rawMCP(t, http.MethodPost, url, reader, own, brainsCall); status != http.StatusOK || strings.Contains(body, "team/other") {
		t.Fatalf("the other caller on its own session: %d %s", status, body)
	}
}

// The same on a brain's own endpoint, where the session holds the opener's
// connection to the engine; and a session of one endpoint is not one of
// the other.
func TestASessionOfABrainAnswersItsOpenerOnly(t *testing.T) {
	b := start(t)
	writer, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	reader, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	url := b.url + "/mcp/team/acme"
	sid := open(t, url, writer.Secret)
	if status, _, body := rawMCP(t, http.MethodPost, url, writer.Secret, sid, listCall); status != http.StatusOK {
		t.Fatalf("the opener: %d %s", status, body)
	}
	if status, _, body := rawMCP(t, http.MethodPost, url, reader.Secret, sid, listCall); status != http.StatusForbidden || !strings.Contains(body, "another caller") {
		t.Fatalf("a reader on the writer's session: %d %s", status, body)
	}
	if status, _, body := rawMCP(t, http.MethodPost, b.url+"/mcp", writer.Secret, sid, brainsCall); status != http.StatusForbidden || !strings.Contains(body, "another caller") {
		t.Fatalf("the brain's session on the federated endpoint: %d %s", status, body)
	}
}

// The gateway forgets a session its opener ends, and one the SDK no longer
// knows: the table of openers does not grow with the sessions of the past.
func TestAnEndedSessionIsForgotten(t *testing.T) {
	b := start(t)
	k, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	s := New(rights.Static(b.rights), b.a)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	url := srv.URL + "/mcp"
	sid := open(t, url, k.Secret)
	if len(s.openers) != 1 || s.openers[sid] != "/mcp\x00lfoletti" {
		t.Fatalf("openers: %q", s.openers)
	}
	// A request without a session that opens none leaves nothing.
	if _, got, _ := rawMCP(t, http.MethodPost, url, k.Secret, "", brainsCall); got != "" || len(s.openers) != 1 {
		t.Fatalf("a request that opened no session: %q %q", got, s.openers)
	}
	if status, _, _ := rawMCP(t, http.MethodDelete, url, k.Secret, sid, ""); status >= 300 {
		t.Fatalf("end: %d", status)
	}
	if len(s.openers) != 0 {
		t.Fatalf("after the end: %q", s.openers)
	}
}

// The opener is kept once, when the headers leave, whichever call sends
// them; an answer that opens no session keeps nothing.
func TestTheOpenerIsKeptWhenTheHeadersLeave(t *testing.T) {
	for _, send := range []func(o *opening){
		func(o *opening) { o.WriteHeader(http.StatusOK) },
		func(o *opening) { _, _ = o.Write([]byte("x")) },
	} {
		var kept []string
		below := httptest.NewRecorder()
		o := &opening{ResponseWriter: below, keep: func(sid string) { kept = append(kept, sid) }}
		if o.Unwrap() != http.ResponseWriter(below) {
			t.Fatal("the writer below is out of reach")
		}
		o.Header().Set("Mcp-Session-Id", "abc")
		send(o)
		o.Header().Set("Mcp-Session-Id", "late")
		o.WriteHeader(http.StatusOK)
		_, _ = o.Write([]byte("y"))
		if len(kept) != 1 || kept[0] != "abc" || below.Code != http.StatusOK {
			t.Fatalf("kept: %q, status %d", kept, below.Code)
		}
		none := &opening{ResponseWriter: httptest.NewRecorder(), keep: func(sid string) { kept = append(kept, sid) }}
		send(none)
		if len(kept) != 1 {
			t.Fatalf("an answer without a session kept one: %q", kept)
		}
	}
}
