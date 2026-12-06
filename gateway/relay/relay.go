// Package relay is the gateway's MCP server: one HTTP endpoint per brain,
// where a user presents the key the gateway issued, and every tool call
// is forwarded to the brain's CortexDB server with that key and written to
// the audit file. The engine enforces the key's scope; the gateway checks
// that the key is one it issued, for this brain, to a user who still has the
// right, and records who did what.
package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/liliang-cn/cortexdb/v2/pkg/rpc"
	rpcv1 "github.com/liliang-cn/cortexdb/v2/pkg/rpc/v1"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/metadata"

	"github.com/lfoletti/thalamus/gateway/identity"
	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/lastuse"
	"github.com/lfoletti/thalamus/gateway/rights"
)

// Server relays MCP tool calls to the brains of a rights file.
type Server struct {
	src   *rights.Source
	audit *Audit

	mu       sync.Mutex
	sessions map[string]*mcp.Server
	// latest is, per federated caller, the key under which its current
	// server is kept in sessions; an older server is dropped.
	latest map[string]string
	// Who opened each MCP session, by session id: endpoint and user.
	openers map[string]string
	// The verifier of the identity block, rebuilt when the block changes.
	idp    *identity.Verifier
	idpFor rights.Identity // by secret: one MCP server per key, with the brain's tools

	// The brains a recall with a deadline leaves alone, by the time they
	// missed one (cold.go), and the clock.
	coldMu sync.Mutex
	cold   map[string]time.Time
	now    func() time.Time

	// The day of each user's last call, when the rights name a file for it.
	last lastuse.Recorder
}

// used keeps the day of the user's call, on the gateway (no brain) or on a
// brain. The record is a convenience of the page of the keys: a failure to
// write it never refuses a call.
func (s *Server) used(user, brain string) {
	_ = s.last.Note(s.rights().LastUse, user, brain, s.now())
}

// New makes a relay for the brains of r, auditing to a.
func New(src *rights.Source, a *Audit) *Server {
	return &Server{src: src, audit: a, sessions: map[string]*mcp.Server{}, latest: map[string]string{}, openers: map[string]string{}, cold: map[string]time.Time{}, now: time.Now}
}

// rights is the rights file as of now: the source reads it again when it
// changes.
func (s *Server) rights() *rights.Rights { return s.src.Current() }

// note is the one way to the audit: the policy of the current rights says
// what the call leaves there.
func (s *Server) note(e Entry) {
	r := s.rights()
	e.Anonymous = r.Anonymous != "" && e.User == r.Anonymous
	_ = s.audit.Note(e, r)
}

type ctxKey struct{}

// Handler serves /mcp/<brain> for every brain of the rights file, and /mcp,
// the federated endpoint (federated.go).
// maxBody bounds a request body: a document th_add writes is the largest.
const maxBody = 16 << 20

func (s *Server) Handler() http.Handler {
	// JSON responses: a plain HTTP client (curl, a script) reads them; the SDK
	// client accepts both.
	streamable := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		srv, _ := r.Context().Value(ctxKey{}).(*mcp.Server)
		return srv
	}, &mcp.StreamableHTTPOptions{JSONResponse: true})
	// A keyless caller keeps no session: each request is served with a
	// temporary one, so that no one, without a key, can fill the gateway with
	// sessions or join another caller's.
	stateless := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		srv, _ := r.Context().Value(ctxKey{}).(*mcp.Server)
		return srv
	}, &mcp.StreamableHTTPOptions{JSONResponse: true, Stateless: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxBody {
			http.Error(w, fmt.Sprintf("request body over %d bytes", maxBody), http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			s.serveREST(w, r)
			return
		}
		if user := s.anonymousOf(r); user != "" {
			s.used(user, "")
			srv := s.federatedOf("anonymous:"+user, user, true)
			stateless.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, srv)))
			return
		}
		admit := s.admit
		if r.URL.Path == "/mcp" {
			admit = s.admitFederated
		}
		srv, user, status, err := admit(r)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		// A session answers its opener only: its MCP server was built for
		// one user, on one endpoint, and the SDK finds it by the session id
		// alone.
		who, sid := r.URL.Path+"\x00"+user, r.Header.Get("Mcp-Session-Id")
		if opener, known := s.opener(sid); known && opener != who {
			http.Error(w, "refused: this session was opened by another caller", http.StatusForbidden)
			return
		}
		switch {
		case sid == "":
			// The opener is kept before the answer leaves: the id is no
			// one's to use before it has an opener.
			w = &opening{ResponseWriter: w, keep: func(opened string) { s.setOpener(opened, who) }}
		case r.Method == http.MethodDelete:
			s.setOpener(sid, "")
		}
		streamable.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, srv)))
	})
}

// opener says who opened a session, by endpoint and user.
func (s *Server) opener(sid string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	who, known := s.openers[sid]
	return who, known
}

// setOpener keeps who opened a session; no one, and the session is forgotten.
func (s *Server) setOpener(sid, who string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if who == "" {
		delete(s.openers, sid)
		return
	}
	s.openers[sid] = who
}

// opening is the answer to a request that came without a session: when its
// headers leave, it hands the session id they carry, if any, to keep.
type opening struct {
	http.ResponseWriter
	keep func(sid string)
	done bool
}

func (o *opening) note() {
	if sid := o.Header().Get("Mcp-Session-Id"); !o.done && sid != "" {
		o.keep(sid)
	}
	o.done = true
}

func (o *opening) WriteHeader(status int) { o.note(); o.ResponseWriter.WriteHeader(status) }

func (o *opening) Write(p []byte) (int, error) { o.note(); return o.ResponseWriter.Write(p) }

// Unwrap lets the SDK reach the flusher of the writer below.
func (o *opening) Unwrap() http.ResponseWriter { return o.ResponseWriter }

// admit checks the request before anything reaches the brain: the brain is
// declared, the bearer is a key the gateway issued for this brain, and its
// holder still has the right. It returns the MCP server for that key, and
// the user.
func (s *Server) admit(r *http.Request) (*mcp.Server, string, int, error) {
	name := strings.TrimPrefix(r.URL.Path, "/mcp/")
	brain, ok := s.rights().Brains[name]
	if !ok || name == r.URL.Path {
		return nil, "", http.StatusNotFound, fmt.Errorf("unknown brain %q", name)
	}
	if len(brain.Curators) > 0 {
		// The review circuit lives in the gateway; the engine's raw tools
		// would let a writer's key accept, publish, replace or delete.
		return nil, "", http.StatusForbidden, fmt.Errorf("brain %s has a review circuit: it is served through /mcp only", name)
	}
	if brain.Convention != nil {
		// The engine's raw tools would write past the convention.
		return nil, "", http.StatusForbidden, fmt.Errorf("brain %s has a convention: it is served through /mcp only", name)
	}
	if brain.ExcerptWords > 0 {
		// The engine's raw tools would serve a source document whole.
		return nil, "", http.StatusForbidden, fmt.Errorf("brain %s is served in excerpts: it is served through /mcp only", name)
	}
	secret, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || secret == "" {
		return nil, "", http.StatusUnauthorized, fmt.Errorf("a key issued by the gateway is required")
	}
	user, keyBrain, err := keys.Holder(brain.KeysFile, secret)
	if err != nil {
		if strings.Contains(err.Error(), "unknown key") || strings.Contains(err.Error(), "not issued") {
			return nil, "", http.StatusUnauthorized, fmt.Errorf("refused: %w", err)
		}
		return nil, "", http.StatusInternalServerError, fmt.Errorf("key file of %s: %w", name, err)
	}
	if keyBrain != name {
		return nil, "", http.StatusForbidden, fmt.Errorf("the key of %s was issued for %s, not %s", user, keyBrain, name)
	}
	access, _ := s.rights().Access(user, name)
	if !access.AllowsRead() {
		return nil, "", http.StatusForbidden, fmt.Errorf("%s no longer has access to %s", user, name)
	}
	s.used(user, "")
	s.used(user, name)
	s.mu.Lock()
	srv, cached := s.sessions[secret]
	s.mu.Unlock()
	if cached {
		return srv, user, 0, nil
	}
	srv, err = s.serverFor(r.Context(), name, brain, user, keys.ID(user, name), secret)
	if err != nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("brain %s: %w", name, err)
	}
	s.mu.Lock()
	s.sessions[secret] = srv
	s.mu.Unlock()
	return srv, user, 0, nil
}

// serverFor builds the MCP server of one key: the brain's tools, each
// forwarded with the key and audited.
func (s *Server) serverFor(ctx context.Context, name string, brain rights.Brain, user, keyID, secret string) (*mcp.Server, error) {
	conn, err := dial(brain.Addr, secret)
	if err != nil {
		return nil, err
	}
	client := rpcv1.NewToolsServiceClient(conn)
	list, err := client.ListTools(ctx, &rpcv1.ListToolsRequest{})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("list tools: %w", err)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "th-gateway", Title: "Thalamus gateway: " + name, Version: "0"}, nil)
	for _, def := range list.GetTools() {
		s.addTool(srv, client, def, Entry{User: user, Key: keyID, Brain: name})
	}
	return srv, nil
}

func (s *Server) addTool(srv *mcp.Server, client rpcv1.ToolsServiceClient, def *rpcv1.ToolDefinition, who Entry) {
	tool := &mcp.Tool{Name: def.GetName(), Description: def.GetDescription()}
	if schema := strings.TrimSpace(def.GetInputSchemaJson()); schema != "" {
		var parsed any
		if err := json.Unmarshal([]byte(schema), &parsed); err == nil {
			tool.InputSchema = parsed
		}
	}
	srv.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := "{}"
		if raw := req.Params.Arguments; len(raw) > 0 {
			args = string(raw)
		}
		entry := who
		entry.Tool = def.GetName()
		entry.IDs = idsOf(args)
		if key, repeated := repeatedKey([]byte(args)); repeated {
			entry.Error = fmt.Sprintf("the key %q is repeated in the arguments", key)
			entry.Denied = true
			s.note(entry)
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("tool %s: %s", def.GetName(), entry.Error)}}}, nil
		}
		resp, err := client.CallTool(ctx, &rpcv1.CallToolRequest{Name: def.GetName(), ArgsJson: args})
		if err != nil {
			entry.Error = err.Error()
			entry.Denied = denied(err)
			s.note(entry)
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("tool %s: %v", def.GetName(), err)}}}, nil
		}
		s.warm(who.Brain)
		entry.OK = true
		s.note(entry)
		res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: resp.GetResultJson()}}}
		if slices.Contains(pureWrites, def.GetName()) {
			return res, nil
		}
		return attributed(res, s.noticesFor([]string{who.Brain}, "")), nil
	})
}

// idsOf picks the row-naming arguments of a call for the audit line: the
// top-level fields that end in _id or _ids, and supersedes.
func idsOf(args string) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range m {
		if strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "_ids") || k == "supersedes" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// coldStart is how long a connection to a brain may wait for the brain to
// answer. A brain started on demand says nothing while it opens (27 s on
// Contaixt's VPS), and gRPC's default, 20 s, closed the connection first.
const coldStart = 60 * time.Second

// dial opens a gRPC connection to a brain, attaching the key to every call.
func dial(addr, secret string) (*grpc.ClientConn, error) {
	target, creds, err := rpc.Endpoint(addr)
	if err != nil {
		return nil, err
	}
	opts := append(rpc.DialOptions(), grpc.WithTransportCredentials(creds), grpc.WithUnaryInterceptor(
		func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			return invoker(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+secret), method, req, reply, cc, opts...)
		}), grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.DefaultConfig, MinConnectTimeout: coldStart}))
	conn, err := grpc.NewClient(target, opts...)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	return conn, nil
}
