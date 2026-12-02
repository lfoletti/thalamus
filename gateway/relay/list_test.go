package relay

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/rights"
)

type listOut struct {
	Brain     string `json:"brain"`
	Documents []struct {
		ID     string `json:"id"`
		Title  string `json:"title"`
		Nature string `json:"nature"`
		Theme  string `json:"theme"`
		Status string `json:"status"`
		Date   string `json:"date"`
	} `json:"documents"`
	Next    string `json:"next"`
	Unnamed int    `json:"unnamed"`
	Cut     bool   `json:"cut"`
}

func listOf(t *testing.T, s *mcp.ClientSession, args map[string]any) listOut {
	t.Helper()
	res := mustCall(t, s, "th_list", args)
	if res.IsError {
		t.Fatalf("th_list %v: %s", args, text(res))
	}
	var got listOut
	if err := json.Unmarshal([]byte(text(res)), &got); err != nil {
		t.Fatalf("%v %s", err, text(res))
	}
	return got
}

func idsOfList(l listOut) string {
	var ids []string
	for _, d := range l.Documents {
		ids = append(ids, d.ID)
	}
	return strings.Join(ids, " ")
}

func listRows() []map[string]string {
	return []map[string]string{
		{"document_id": "rule:tests:b", "title": "Tests B", "nature": "rule", "theme": "tests", "status": "current", "date": "2026-11-30"},
		{"document_id": "rule:tests:b", "title": "Tests B", "nature": "rule", "theme": "tests", "status": "current", "date": "2026-11-30"},
		// A chunk of the same document that says otherwise is another group.
		{"document_id": "rule:tests:b", "title": "Tests B, an older chunk", "nature": "rule", "theme": "tests", "status": "current", "date": "2026-11-29"},
		{"document_id": "pitfall:git:a", "title": "Git A", "nature": "pitfall", "theme": "git", "status": "replaced", "date": "2026-10-01", "context": "atelier"},
		{"document_id": "theme:git", "declares_theme": "git", "title": "Theme git"},
		{"document_id": "rule:git:c", "title": "Git C", "nature": "rule", "theme": "git", "status": "current"},
		{"document_id": "2026", "theme": "git"},
		{"document_id": "note-z"},
	}
}

// th_list names the documents of a brain the caller may read, once each,
// in byte order of their ids, with their title, nature, theme, status and
// date, and no text. It asks the engine one aggregate_metadata in the
// brain's collection, grouped by document, for the accepted documents
// only. A theme document is a document, and is listed. An id the engine
// sends back as a number lost its spelling: it is counted, not named.
func TestListNamesTheDocumentsOfABrain(t *testing.T) {
	b := conventionBench(t)
	b.brain.numeric = true
	b.brain.rows = listRows()
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	got := listOf(t, b.federated(t, k.Secret), map[string]any{"brain": "team/acme"})
	if idsOfList(got) != "note-z pitfall:git:a rule:git:c rule:tests:b theme:git" || got.Unnamed != 1 || got.Next != "" || got.Cut || got.Brain != "team/acme" {
		t.Fatalf("list: %+v", got)
	}
	if b := got.Documents[3]; b.Title != "Tests B" || b.Date != "2026-11-30" {
		t.Fatalf("rule:tests:b keeps its first group: %+v", b)
	}
	d := got.Documents[1]
	if d.Title != "Git A" || d.Nature != "pitfall" || d.Theme != "git" || d.Status != "replaced" || d.Date != "2026-10-01" {
		t.Fatalf("pitfall:git:a: %+v", d)
	}
	res := mustCall(t, b.federated(t, k.Secret), "th_list", map[string]any{"brain": "team/acme"})
	for _, c := range []string{"content", "snippet", "atelier"} {
		if strings.Contains(text(res), c) {
			t.Fatalf("the list carries %s: %s", c, text(res))
		}
	}
	args := b.brain.named("aggregate_metadata")
	filters, _ := args["filters"].(map[string]any)
	if args["collection"] != "team-acme" || args["type"] != "group_by" || fmt.Sprint(args["group_by"]) != "[document_id title nature theme status date]" || len(filters) != 1 || filters["_review_status"] != "accepted" || args["limit"] != float64(groupLimit) {
		t.Fatalf("engine call: %+v", args)
	}
}

// The filters are the engine's: theme, nature, status and context are
// equality filters on the metadata, and the prefix keeps the ids that
// start with it.
func TestListFiltersByMetadataAndPrefix(t *testing.T) {
	b := conventionBench(t)
	b.brain.rows = listRows()
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"theme": "git"}, "2026 pitfall:git:a rule:git:c"},
		{map[string]any{"nature": "rule"}, "rule:git:c rule:tests:b"},
		{map[string]any{"status": "current"}, "rule:git:c rule:tests:b"},
		{map[string]any{"context": "atelier"}, "pitfall:git:a"},
		{map[string]any{"prefix": "rule:"}, "rule:git:c rule:tests:b"},
		{map[string]any{"theme": "git", "prefix": "rule:"}, "rule:git:c"},
		{map[string]any{"prefix": "todo:"}, ""},
	} {
		c.args["brain"] = "team/acme"
		b.brain.calls = nil
		got := listOf(t, s, c.args)
		if idsOfList(got) != c.want {
			t.Fatalf("%v: %s", c.args, idsOfList(got))
		}
		filters, _ := b.brain.named("aggregate_metadata")["filters"].(map[string]any)
		for _, key := range []string{"theme", "nature", "status", "context"} {
			if v, sent := c.args[key]; sent && filters[key] != v {
				t.Fatalf("%v: filter %s not sent: %+v", c.args, key, filters)
			}
		}
		if _, sent := filters["prefix"]; sent {
			t.Fatalf("the prefix went to the engine: %+v", filters)
		}
	}
}

// A page holds limit documents, 50 by default and 200 at most; next is the
// id to pass as after for the following page, absent on the last one.
func TestListPagesWithACursor(t *testing.T) {
	if listDefault != 50 || listMax != 200 {
		t.Fatalf("the documented bounds are 50 by default and 200 at most: %d %d", listDefault, listMax)
	}
	b := conventionBench(t)
	var rows []map[string]string
	for i := 259; i >= 0; i-- {
		rows = append(rows, map[string]string{"document_id": fmt.Sprintf("doc:%03d", i)})
	}
	b.brain.rows = rows
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	got := listOf(t, s, map[string]any{"brain": "team/acme"})
	if len(got.Documents) != 50 || got.Documents[0].ID != "doc:000" || got.Next != "doc:049" {
		t.Fatalf("default page: %d %s", len(got.Documents), got.Next)
	}
	got = listOf(t, s, map[string]any{"brain": "team/acme", "limit": 200, "after": got.Next})
	if len(got.Documents) != 200 || got.Documents[0].ID != "doc:050" || got.Next != "doc:249" {
		t.Fatalf("second page: %d %s %s", len(got.Documents), got.Documents[0].ID, got.Next)
	}
	got = listOf(t, s, map[string]any{"brain": "team/acme", "limit": 200, "after": got.Next})
	if len(got.Documents) != 10 || got.Documents[0].ID != "doc:250" || got.Next != "" {
		t.Fatalf("last page: %d %s", len(got.Documents), got.Next)
	}
	got = listOf(t, s, map[string]any{"brain": "team/acme", "limit": 10, "after": "doc:249"})
	if len(got.Documents) != 10 || got.Next != "" {
		t.Fatalf("a page that ends with the list: %d %q", len(got.Documents), got.Next)
	}
}

// Under a review circuit, a document that waits for review or was
// rejected is listed to a curator only, and only when the curator asks
// for that status: the gateway asks the engine for the accepted documents
// otherwise, so an engine run without the review gate lists no proposal
// either. A reader or a writer who asks for another status is refused
// before the brain is asked.
func TestListNeverServesAProposalToANonCurator(t *testing.T) {
	b := conventionBench(t)
	withCurator(t, b)
	b.brain.noGate = true
	b.brain.rows = []map[string]string{
		{"document_id": "a-1"},
		{"document_id": "p-1", "_review_status": "proposed"},
		{"document_id": "r-1", "_review_status": "rejected"},
		{"document_id": "c-1", "_review_status": "accepted"},
	}
	sessions := map[string]*mcp.ClientSession{}
	for u, a := range map[string]rights.Access{"mdupont": rights.Write, "lfoletti": rights.Write, "kmlead": rights.Curate} {
		k, _ := keys.Issue(b.keysFile, u, "team/acme", "team-acme", a)
		sessions[u] = b.federated(t, k.Secret)
	}
	for _, u := range []string{"mdupont", "lfoletti", "kmlead"} {
		if got := listOf(t, sessions[u], map[string]any{"brain": "team/acme"}); idsOfList(got) != "a-1 c-1" {
			t.Fatalf("%s: %s", u, idsOfList(got))
		}
		if got := listOf(t, sessions[u], map[string]any{"brain": "team/acme", "review_status": "accepted"}); idsOfList(got) != "a-1 c-1" {
			t.Fatalf("%s accepted: %s", u, idsOfList(got))
		}
	}
	for st, want := range map[string]string{"proposed": "p-1", "rejected": "r-1"} {
		if got := listOf(t, sessions["kmlead"], map[string]any{"brain": "team/acme", "review_status": st}); idsOfList(got) != want {
			t.Fatalf("curator %s: %s", st, idsOfList(got))
		}
		for _, u := range []string{"mdupont", "lfoletti"} {
			b.brain.calls = nil
			res := mustCall(t, sessions[u], "th_list", map[string]any{"brain": "team/acme", "review_status": st})
			if !res.IsError || !strings.Contains(text(res), "is not a curator") || strings.Contains(text(res), want) || len(b.brain.calls) != 0 {
				t.Fatalf("%s %s: %s %+v", u, st, text(res), b.brain.calls)
			}
		}
	}
	res := mustCall(t, sessions["kmlead"], "th_list", map[string]any{"brain": "team/acme", "review_status": "pending"})
	if !res.IsError || !strings.Contains(text(res), "review_status must be accepted, proposed or rejected") {
		t.Fatalf("unknown status: %s", text(res))
	}
	l := b.auditLines(t)
	last := l[len(l)-1]
	if last["tool"] != "th_list" || last["ok"] != false || !strings.Contains(fmt.Sprint(last["error"]), "is not a curator") {
		t.Fatalf("audit of a refused status: %+v", last)
	}
}

// Each entry has a written bound, and a call past one reaches no brain: an
// unknown brain, a brain the caller may not read, a limit below 0 or above
// 200, a prefix, a cursor or a filter value longer than 256 bytes.
func TestListRefusals(t *testing.T) {
	if listValueMax != 256 {
		t.Fatalf("the documented bound of a value is 256 bytes: %d", listValueMax)
	}
	b := conventionBench(t)
	b.brain.rows = listRows()
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	long := strings.Repeat("x", 257)
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"brain": "team/none"}, `unknown brain "team/none"`},
		{map[string]any{"brain": "team/other"}, "mdupont may not read team/other"},
		{map[string]any{"brain": "team/acme", "limit": -1}, "limit must be between 0 and 200"},
		{map[string]any{"brain": "team/acme", "limit": 201}, "limit must be between 0 and 200"},
		{map[string]any{"brain": "team/acme", "prefix": long}, "prefix is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "after": long}, "after is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "theme": long}, "theme is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "nature": long}, "nature is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "status": long}, "status is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "context": long}, "context is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "limit": "ten"}, "th_list:"},
	} {
		b.brain.calls = nil
		res := mustCall(t, s, "th_list", c.args)
		if !res.IsError || !strings.Contains(text(res), c.want) || len(b.brain.calls) != 0 {
			t.Fatalf("%v: %s %+v", c.args, text(res), b.brain.calls)
		}
	}
	// At the bounds, the call goes through.
	edge := strings.Repeat("x", 256)
	for _, args := range []map[string]any{
		{"brain": "team/acme", "limit": 0}, {"brain": "team/acme", "limit": 200},
		{"brain": "team/acme", "prefix": edge, "after": edge, "theme": edge, "nature": edge, "status": edge, "context": edge},
	} {
		if res := mustCall(t, s, "th_list", args); res.IsError {
			t.Fatalf("%v: %s", args, text(res))
		}
	}
}

// th_list is a read: on a brain without audit_reads it leaves no named
// line; on a brain with audit_reads the line names the listed ids. A
// failed or unreadable answer of the engine is an error, audited.
func TestListIsAReadAndAuditsItsFailures(t *testing.T) {
	b := startWith(t, func(y string) string {
		return strings.Replace(y, "    writers: [user:lfoletti]\n    audit_reads: true\n  team/other:", "    writers: [user:lfoletti]\n  team/other:", 1)
	})
	b.brain.rows = []map[string]string{{"document_id": "a-1"}}
	k, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	s := b.federated(t, k.Secret)
	if got := listOf(t, s, map[string]any{"brain": "team/acme"}); idsOfList(got) != "a-1" {
		t.Fatalf("list: %+v", got)
	}
	for _, l := range b.auditLines(t) {
		if l["tool"] == "th_list" {
			t.Fatalf("a named line: %+v", l)
		}
	}
	if !reads("th_list") {
		t.Fatal("th_list is not a read")
	}
	// A status asked by a non-curator is a refusal: it leaves a named
	// line even without audit_reads.
	if res := mustCall(t, s, "th_list", map[string]any{"brain": "team/acme", "review_status": "proposed"}); !res.IsError {
		t.Fatalf("a writer lists the proposals: %s", text(res))
	}
	if l := b.auditLines(t); len(l) == 0 || l[len(l)-1]["tool"] != "th_list" || l[len(l)-1]["ok"] != false {
		t.Fatalf("no named line for a refusal: %+v", l)
	}
	b2 := conventionBench(t)
	b2.brain.rows = []map[string]string{{"document_id": "a-1"}, {"document_id": "b-1"}}
	k2, _ := keys.Issue(b2.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	s2 := b2.federated(t, k2.Secret)
	listOf(t, s2, map[string]any{"brain": "team/acme", "limit": 1})
	l := b2.auditLines(t)
	last := l[len(l)-1]
	if last["tool"] != "th_list" || last["ok"] != true || fmt.Sprint(last["ids"].(map[string]any)["listed"]) != "[a-1]" {
		t.Fatalf("audit: %+v", last)
	}
	for _, c := range []struct{ fail, bad, want string }{
		{"aggregate_metadata", "", "brain says no to aggregate_metadata"},
		{"", "aggregate_metadata", "decode aggregate_metadata"},
	} {
		b2.brain.failTool, b2.brain.badTool = c.fail, c.bad
		res := mustCall(t, s2, "th_list", map[string]any{"brain": "team/acme"})
		if !res.IsError || !strings.Contains(text(res), c.want) {
			t.Fatalf("%s: %s", c.want, text(res))
		}
		l := b2.auditLines(t)
		if last := l[len(l)-1]; last["tool"] != "th_list" || last["ok"] != false || !strings.Contains(fmt.Sprint(last["error"]), c.want) {
			t.Fatalf("audit %s: %+v", c.want, last)
		}
	}
}

// One call reads the groups of the whole brain up to the bound of one
// aggregate_metadata; at the bound, the answer says the list may be cut.
func TestListSaysWhenTheBrainIsCut(t *testing.T) {
	b := conventionBench(t)
	b.brain.rows = []map[string]string{{"document_id": "a-1"}, {"document_id": "b-1"}, {"document_id": "c-1"}}
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	if got := listOf(t, s, map[string]any{"brain": "team/acme"}); got.Cut {
		t.Fatalf("cut under the bound: %+v", got)
	}
	defer func(n int) { groupLimit = n }(groupLimit)
	groupLimit = 3
	if got := listOf(t, s, map[string]any{"brain": "team/acme"}); !got.Cut || idsOfList(got) != "a-1 b-1 c-1" {
		t.Fatalf("cut at the bound: %+v", got)
	}
}
