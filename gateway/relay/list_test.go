package relay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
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
	Next     string `json:"next"`
	Unnamed  int    `json:"unnamed"`
	Vanished int    `json:"vanished"`
	Cut      bool   `json:"cut"`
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
		{"document_id": "pitfall:git:a", "title": "Git A", "nature": "pitfall", "theme": "git", "status": "replaced", "date": "2026-10-01", "context": "atelier", "written_by": "th/kmlead/team/acme"},
		{"document_id": "theme:git", "declares_theme": "git", "title": "Theme git"},
		{"document_id": "rule:git:c", "title": "Git C", "nature": "rule", "theme": "git", "status": "current"},
		// An id that reads as a number, in two chunks that say otherwise.
		{"document_id": "2026", "theme": "git"},
		{"document_id": "2026", "theme": "ops"},
		// Titles the engine would read as numbers it cannot send back.
		{"document_id": "note-z", "title": "Infinity"},
		{"document_id": "note-y", "title": "NaN", "date": "-Inf"},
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
	b.brain.numeric, b.brain.rowDocs = true, true
	b.brain.rows = listRows()
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	got := listOf(t, b.federated(t, k.Secret), map[string]any{"brain": "team/acme"})
	if idsOfList(got) != "note-y note-z pitfall:git:a rule:git:c rule:tests:b theme:git" || got.Unnamed != 1 || got.Next != "" || got.Cut || got.Brain != "team/acme" {
		t.Fatalf("list: %+v", got)
	}
	if b := got.Documents[4]; b.Title != "Tests B" || b.Date != "2026-11-30" {
		t.Fatalf("rule:tests:b as the document says: %+v", b)
	}
	if y, z := got.Documents[0], got.Documents[1]; y.Title != "NaN" || y.Date != "-Inf" || z.Title != "Infinity" {
		t.Fatalf("a title or a date that reads as a number: %+v %+v", y, z)
	}
	d := got.Documents[2]
	if d.Title != "Git A" || d.Nature != "pitfall" || d.Theme != "git" || d.Status != "replaced" || d.Date != "2026-10-01" {
		t.Fatalf("pitfall:git:a: %+v", d)
	}
	res := mustCall(t, b.federated(t, k.Secret), "th_list", map[string]any{"brain": "team/acme"})
	for _, c := range []string{"content", "snippet", "atelier"} {
		if strings.Contains(text(res), c) {
			t.Fatalf("the list carries %s: %s", c, text(res))
		}
	}
	// The engine groups by document only: a value it reads as a number,
	// Infinity or NaN, it could not send back, and the whole list would
	// fail. The metadata of the page's documents are read by one
	// knowledge_get of the list form, 100 ids at most,
	// one call each.
	b.brain.calls = nil
	got = listOf(t, b.federated(t, k.Secret), map[string]any{"brain": "team/acme", "limit": 2})
	args := b.brain.named("aggregate_metadata")
	filters, _ := args["filters"].(map[string]any)
	if args["collection"] != "team-acme" || args["type"] != "group_by" || fmt.Sprint(args["group_by"]) != "[document_id]" || len(filters) != 1 || filters["_review_status"] != "accepted" || args["limit"] != float64(groupLimit) {
		t.Fatalf("engine call: %+v", args)
	}
	var read []string
	for _, c := range b.brain.calls {
		if c.Name == "knowledge_get" {
			var a map[string]any
			_ = json.Unmarshal([]byte(c.ArgsJson), &a)
			read = append(read, fmt.Sprint(a["knowledge_ids"]))
			if _, set := a["collection"]; set {
				t.Fatalf("knowledge_get takes no collection: %s", c.ArgsJson)
			}
		}
	}
	if strings.Join(read, " ") != "[note-y note-z]" || got.Next != "note-z" {
		t.Fatalf("documents read: %v, next %q", read, got.Next)
	}
}

// A document the engine names by a number is counted once, and only when
// the prefix and the cursor keep the number's spelling.
func TestListCountsTheUnnamedItKeeps(t *testing.T) {
	b := conventionBench(t)
	b.brain.numeric, b.brain.rowDocs = true, true
	b.brain.rows = listRows()
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	for _, c := range []struct {
		args map[string]any
		want int
	}{
		{map[string]any{}, 1},
		{map[string]any{"prefix": "rule:"}, 0},
		{map[string]any{"prefix": "20"}, 1},
		{map[string]any{"after": "3000"}, 0},
		{map[string]any{"after": "2025"}, 1},
	} {
		c.args["brain"] = "team/acme"
		if got := listOf(t, s, c.args); got.Unnamed != c.want {
			t.Fatalf("%v: unnamed %d", c.args, got.Unnamed)
		}
	}
}

// The filters are the engine's: theme, nature, status and context are
// equality filters on the metadata, and the prefix keeps the ids that
// start with it.
func TestListFiltersByMetadataAndPrefix(t *testing.T) {
	b := conventionBench(t)
	b.brain.rowDocs = true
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
		{map[string]any{"written_by": "th/kmlead/team/acme"}, "pitfall:git:a"},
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
		for _, key := range []string{"theme", "nature", "status", "context", "written_by"} {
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
	b.brain.rowDocs = true
	b.brain.rows = rows
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	got := listOf(t, s, map[string]any{"brain": "team/acme"})
	if len(got.Documents) != 50 || got.Documents[0].ID != "doc:000" || got.Next != "doc:049" {
		t.Fatalf("default page: %d %s", len(got.Documents), got.Next)
	}
	b.brain.calls = nil
	got = listOf(t, s, map[string]any{"brain": "team/acme", "limit": 200, "after": got.Next})
	if len(got.Documents) != 200 || got.Documents[0].ID != "doc:050" || got.Next != "doc:249" {
		t.Fatalf("second page: %d %s %s", len(got.Documents), got.Documents[0].ID, got.Next)
	}
	// A page of 200 is read in two knowledge_get of 100 ids, the engine's
	// bound for the list form.
	var sizes []int
	for _, c := range b.brain.calls {
		if c.Name == "knowledge_get" {
			var a struct {
				IDs []string `json:"knowledge_ids"`
			}
			_ = json.Unmarshal([]byte(c.ArgsJson), &a)
			sizes = append(sizes, len(a.IDs))
		}
	}
	if fmt.Sprint(sizes) != "[100 100]" {
		t.Fatalf("reads of a page of 200: %v", sizes)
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

// Under a review circuit, the list holds the accepted documents unless
// the caller names another status, whoever the caller is. A curator who
// asks for proposed or rejected lists them all; an author lists only the
// documents the brain says it wrote: the gateway sends the engine a
// written_by filter set to the caller's key, which the engine stamps on
// every write. A written_by of the caller's that names someone else is
// refused before the brain is asked; prefix and after only narrow what the
// engine sent, so an engine run without the review gate lists no other
// author's proposal either.
func TestListShowsAnAuthorItsOwnProposalsOnly(t *testing.T) {
	b := conventionBench(t)
	withCurator(t, b)
	b.brain.noGate, b.brain.rowDocs = true, true
	b.brain.rows = []map[string]string{
		{"document_id": "a-1", "written_by": "th/mdupont/team/acme"},
		{"document_id": "p-1", "_review_status": "proposed", "written_by": "th/mdupont/team/acme"},
		{"document_id": "p-2", "_review_status": "proposed", "written_by": "th/lfoletti/team/acme"},
		{"document_id": "r-1", "_review_status": "rejected", "written_by": "th/mdupont/team/acme"},
		{"document_id": "r-2", "_review_status": "rejected", "written_by": "th/lfoletti/team/acme"},
		{"document_id": "c-1", "_review_status": "accepted", "written_by": "th/lfoletti/team/acme"},
	}
	sessions := map[string]*mcp.ClientSession{}
	for u, a := range map[string]rights.Access{"mdupont": rights.Write, "lfoletti": rights.Write, "kmlead": rights.Curate} {
		k, _ := keys.Issue(b.keysFile, u, "team/acme", "team-acme", a)
		sessions[u] = b.federated(t, k.Secret)
	}
	for _, u := range []string{"mdupont", "lfoletti", "kmlead"} {
		if got := listOf(t, sessions[u], map[string]any{"brain": "team/acme"}); idsOfList(got) != "a-1 c-1" || got.Vanished != 0 {
			t.Fatalf("%s: %s", u, idsOfList(got))
		}
		if got := listOf(t, sessions[u], map[string]any{"brain": "team/acme", "review_status": "accepted", "written_by": "th/lfoletti/team/acme"}); idsOfList(got) != "c-1" {
			t.Fatalf("%s accepted by lfoletti: %s", u, idsOfList(got))
		}
	}
	for _, c := range []struct{ user, status, want string }{
		{"kmlead", "proposed", "p-1 p-2"},
		{"kmlead", "rejected", "r-1 r-2"},
		{"mdupont", "proposed", "p-1"},
		{"mdupont", "rejected", "r-1"},
		{"lfoletti", "proposed", "p-2"},
		{"lfoletti", "rejected", "r-2"},
	} {
		b.brain.calls = nil
		if got := listOf(t, sessions[c.user], map[string]any{"brain": "team/acme", "review_status": c.status}); idsOfList(got) != c.want || got.Vanished != 0 {
			t.Fatalf("%s %s: %s", c.user, c.status, idsOfList(got))
		}
		filters, _ := b.brain.named("aggregate_metadata")["filters"].(map[string]any)
		if mine := "th/" + c.user + "/team/acme"; (c.user == "kmlead") != (filters["written_by"] == nil) || (c.user != "kmlead" && filters["written_by"] != mine) {
			t.Fatalf("%s %s: filters %+v", c.user, c.status, filters)
		}
	}
	if got := listOf(t, sessions["kmlead"], map[string]any{"brain": "team/acme", "review_status": "proposed", "written_by": "th/lfoletti/team/acme"}); idsOfList(got) != "p-2" {
		t.Fatalf("curator, proposed by lfoletti: %s", idsOfList(got))
	}
	// The author's own key as written_by is the same list; prefix and after
	// narrow it and never widen it.
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"written_by": "th/mdupont/team/acme"}, "p-1"},
		{map[string]any{"prefix": "p-"}, "p-1"},
		{map[string]any{"prefix": "p-2"}, ""},
		{map[string]any{"after": "p-1"}, ""},
		{map[string]any{"after": "a"}, "p-1"},
	} {
		c.args["brain"], c.args["review_status"] = "team/acme", "proposed"
		if got := listOf(t, sessions["mdupont"], c.args); idsOfList(got) != c.want {
			t.Fatalf("mdupont %v: %s", c.args, idsOfList(got))
		}
	}
	for _, st := range []string{"proposed", "rejected"} {
		for _, other := range []string{"th/lfoletti/team/acme", "th/kmlead/team/acme", "lfoletti"} {
			b.brain.calls = nil
			res := mustCall(t, sessions["mdupont"], "th_list", map[string]any{"brain": "team/acme", "review_status": st, "written_by": other})
			if !res.IsError || !strings.Contains(text(res), "lists its own "+st+" documents only") || strings.Contains(text(res), "p-2") || len(b.brain.calls) != 0 {
				t.Fatalf("mdupont %s by %s: %s %+v", st, other, text(res), b.brain.calls)
			}
		}
	}
	res := mustCall(t, sessions["kmlead"], "th_list", map[string]any{"brain": "team/acme", "review_status": "pending"})
	if !res.IsError || !strings.Contains(text(res), "review_status must be accepted, proposed or rejected") {
		t.Fatalf("unknown status: %s", text(res))
	}
	l := b.auditLines(t)
	var refused bool
	for _, line := range l {
		refused = refused || (line["tool"] == "th_list" && line["ok"] == false && strings.Contains(fmt.Sprint(line["error"]), "lists its own"))
	}
	if !refused {
		t.Fatalf("no audit line for a refused written_by: %+v", l)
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
	b.brain.rowDocs = true
	b.brain.rows = listRows()
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	long := strings.Repeat("x", 257)
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"brain": "team/none"}, `unknown brain "team/none"`},
		{map[string]any{"brain": long}, "brain is longer than 256 bytes"},
		{map[string]any{"brain": "team/other"}, "mdupont may not read team/other"},
		{map[string]any{"brain": "team/acme", "limit": -1}, "limit must be between 0 and 200"},
		{map[string]any{"brain": "team/acme", "limit": 201}, "limit must be between 0 and 200"},
		{map[string]any{"brain": "team/acme", "prefix": long}, "prefix is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "after": long}, "after is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "theme": long}, "theme is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "nature": long}, "nature is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "status": long}, "status is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "context": long}, "context is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "written_by": long}, "written_by is longer than 256 bytes"},
		{map[string]any{"brain": "team/acme", "limit": "ten"}, "cannot unmarshal"},
	} {
		b.brain.calls = nil
		res := mustCall(t, s, "th_list", c.args)
		if !res.IsError || !strings.Contains(text(res), c.want) || len(b.brain.calls) != 0 || strings.Contains(text(res), long) {
			t.Fatalf("%v: %s %+v", c.args, text(res), b.brain.calls)
		}
		// Each refusal of the gateway leaves a named line, without the
		// value past the bound.
		raw, _ := os.ReadFile(b.audit)
		lines := b.auditLines(t)
		if last := lines[len(lines)-1]; last["tool"] != "th_list" || last["ok"] != false || !strings.Contains(fmt.Sprint(last["error"]), c.want) || strings.Contains(string(raw), long) {
			t.Fatalf("%v: audit %+v", c.args, last)
		}
	}
	// At the bounds, the call goes through.
	edge := strings.Repeat("x", 256)
	for _, args := range []map[string]any{
		{"brain": "team/acme", "limit": 0}, {"brain": "team/acme", "limit": 200},
		{"brain": "team/acme", "prefix": edge, "after": edge, "theme": edge, "nature": edge, "status": edge, "context": edge, "written_by": edge},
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
	b.brain.rowDocs = true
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
	// Another author's proposals asked by a non-curator is a refusal: it
	// leaves a named line even without audit_reads.
	if res := mustCall(t, s, "th_list", map[string]any{"brain": "team/acme", "review_status": "proposed", "written_by": "th/mdupont/team/acme"}); !res.IsError {
		t.Fatalf("a writer lists another's proposals: %s", text(res))
	}
	if l := b.auditLines(t); len(l) == 0 || l[len(l)-1]["tool"] != "th_list" || l[len(l)-1]["ok"] != false {
		t.Fatalf("no named line for a refusal: %+v", l)
	}
	b2 := conventionBench(t)
	b2.brain.rowDocs = true
	b2.brain.rows = []map[string]string{{"document_id": "a-1"}, {"document_id": "b-1"}}
	k2, _ := keys.Issue(b2.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	s2 := b2.federated(t, k2.Secret)
	listOf(t, s2, map[string]any{"brain": "team/acme", "limit": 1})
	l := b2.auditLines(t)
	last := l[len(l)-1]
	if last["tool"] != "th_list" || last["ok"] != true || fmt.Sprint(last["ids"].(map[string]any)["listed"]) != "[a-1]" {
		t.Fatalf("audit: %+v", last)
	}
	// A brain the caller may read without a key for it is an error.
	if res := mustCall(t, s2, "th_list", map[string]any{"brain": "team/other"}); !res.IsError || !strings.Contains(text(res), "no key issued to lfoletti for team/other") {
		t.Fatalf("no key: %s", text(res))
	}
	for _, c := range []struct{ fail, bad, want string }{
		{"aggregate_metadata", "", "brain says no to aggregate_metadata"},
		{"", "aggregate_metadata", "decode aggregate_metadata"},
		{"knowledge_get", "", "brain says no to knowledge_get"},
		{"", "knowledge_get", "decode knowledge_get"},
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
	b.brain.rowDocs = true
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

// An answer longer than the 4 MiB a gRPC client reads by default is read:
// the engine's groups of a brain of some 40 000 documents.
func TestListReadsAnAnswerPastTheDefaultBound(t *testing.T) {
	b := conventionBench(t)
	b.brain.rowDocs = true
	var rows []map[string]string
	for i := 0; i < 45000; i++ {
		rows = append(rows, map[string]string{"document_id": fmt.Sprintf("reference:governance:%070d", i)})
	}
	b.brain.rows = rows
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	got := listOf(t, b.federated(t, k.Secret), map[string]any{"brain": "team/acme", "limit": 1})
	if got.Cut || len(got.Documents) != 1 || got.Next != rows[0]["document_id"] {
		t.Fatalf("list: %+v", got)
	}
}

// An answer past the bound the gateway reads is not an error: the gateway
// asks again for a quarter of the groups, until the answer fits, and says
// the list is cut.
func TestListSaysCutWhenTheAnswerIsTooLong(t *testing.T) {
	if listRecvMax != 64<<20 {
		t.Fatalf("the documented bound of one answer is 64 MiB: %d", listRecvMax)
	}
	b := conventionBench(t)
	b.brain.rowDocs = true
	var rows []map[string]string
	for i := 0; i < 100; i++ {
		rows = append(rows, map[string]string{"document_id": fmt.Sprintf("doc:%060d", i)})
	}
	b.brain.rows = rows
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	defer func(n int) { listRecvMax = n }(listRecvMax)
	listRecvMax = 2000
	b.brain.calls = nil
	got := listOf(t, s, map[string]any{"brain": "team/acme", "limit": 200})
	var limits []string
	for _, c := range b.brain.calls {
		if c.Name == "aggregate_metadata" {
			var a map[string]any
			_ = json.Unmarshal([]byte(c.ArgsJson), &a)
			limits = append(limits, fmt.Sprint(a["limit"]))
		}
	}
	if !got.Cut || len(got.Documents) != 6 || strings.Join(limits, " ") != "100000 25000 6250 1562 390 97 24 6" {
		t.Fatalf("list: cut %v, %d documents, limits %v", got.Cut, len(got.Documents), limits)
	}
	// An answer that does not fit even for one group is an error.
	listRecvMax = 10
	res := mustCall(t, s, "th_list", map[string]any{"brain": "team/acme"})
	if !res.IsError || !strings.Contains(text(res), "ResourceExhausted") {
		t.Fatalf("one group past the bound: %s", text(res))
	}
}

// th_add refuses a document_id that reads as a number: the engine groups
// it as a number, so th_list, th_pending and th_themes lose its spelling,
// and Infinity or NaN, which the engine cannot send back, would fail them
// for the whole brain (red-teaming of th_list, 2 December 2026). The id
// of a brain without convention is free otherwise. The refusal reaches no
// brain, is audited, and is a 400 over REST.
func TestAnIDThatReadsAsANumberIsRefused(t *testing.T) {
	b := startWith(t, func(y string) string { return y })
	b.brain.missing = true
	k, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	s := b.federated(t, k.Secret)
	for _, id := range []string{"Infinity", "NaN", "-inf", "+Inf", "2026", "007", "1e5", "0x1p3"} {
		b.brain.calls = nil
		res := mustCall(t, s, "th_add", map[string]any{"brain": "team/acme", "document_id": id, "content": "A text."})
		if !res.IsError || !strings.Contains(text(res), "reads as a number") || len(b.brain.calls) != 0 {
			t.Fatalf("%s: %s %+v", id, text(res), b.brain.calls)
		}
		l := b.auditLines(t)
		if last := l[len(l)-1]; last["tool"] != "th_add" || last["ok"] != false || !strings.Contains(fmt.Sprint(last["error"]), "reads as a number") {
			t.Fatalf("%s: audit %+v", id, last)
		}
	}
	for _, id := range []string{"note-2026", "1e400", "inf-1", ""} {
		if res := mustCall(t, s, "th_add", map[string]any{"brain": "team/acme", "document_id": id, "content": "A text " + id + "."}); res.IsError {
			t.Fatalf("%q: %s", id, text(res))
		}
	}
	body, _ := json.Marshal(map[string]any{"brain": "team/acme", "document_id": "NaN", "content": "A text."})
	if status, out := b.rest(t, http.MethodPost, "/v1/add", k.Secret, string(body)); status != http.StatusBadRequest || !strings.Contains(out, "reads as a number") {
		t.Fatalf("REST: %d %s", status, out)
	}
}

// A document the page names may be gone by the time it is read: deleted,
// renamed, or moved out of the review status the list asked for. The read
// skips it and counts it in vanished; a non-curator never sees the title
// or the metadata of a document that became another's proposal, as th_get
// would not serve it.
func TestListSkipsWhatVanished(t *testing.T) {
	b := conventionBench(t)
	withCurator(t, b)
	b.brain.rows = []map[string]string{
		{"document_id": "a-1"}, {"document_id": "gone-1"}, {"document_id": "moved-1"},
		{"document_id": "p-1", "_review_status": "proposed", "written_by": "th/mdupont/team/acme"},
		{"document_id": "p-2", "_review_status": "proposed", "written_by": "th/mdupont/team/acme"},
	}
	b.brain.docs = map[string]map[string]any{
		// No status: accepted.
		"a-1": {"id": "a-1", "title": "A one", "metadata": map[string]any{}},
		// Proposed again by someone else since the aggregate.
		"moved-1": {"id": "moved-1", "title": "Secret title", "metadata": map[string]any{"_review_status": "proposed", "written_by": "th/lfoletti/team/acme", "theme": "hidden"}},
		"p-1":     {"id": "p-1", "title": "P one", "metadata": map[string]any{"_review_status": "proposed", "written_by": "th/mdupont/team/acme"}},
		// Accepted since the aggregate: no longer a proposal.
		"p-2": {"id": "p-2", "title": "P two", "metadata": map[string]any{"_review_status": "accepted", "written_by": "th/mdupont/team/acme"}},
	}
	sessions := map[string]*mcp.ClientSession{}
	for u, a := range map[string]rights.Access{"mdupont": rights.Write, "kmlead": rights.Curate} {
		k, _ := keys.Issue(b.keysFile, u, "team/acme", "team-acme", a)
		sessions[u] = b.federated(t, k.Secret)
	}
	for _, u := range []string{"mdupont", "kmlead"} {
		got := listOf(t, sessions[u], map[string]any{"brain": "team/acme"})
		res := mustCall(t, sessions[u], "th_list", map[string]any{"brain": "team/acme"})
		if idsOfList(got) != "a-1" || got.Vanished != 2 || strings.Contains(text(res), "Secret title") || strings.Contains(text(res), "hidden") {
			t.Fatalf("%s: %s", u, text(res))
		}
	}
	if got := listOf(t, sessions["mdupont"], map[string]any{"brain": "team/acme", "review_status": "proposed"}); idsOfList(got) != "p-1" || got.Vanished != 1 {
		t.Fatalf("mdupont proposed: %+v", got)
	}
	// A proposal whose written_by is not the author's key is not served to
	// the author, whatever the engine's filter let through.
	b.brain.docs["p-1"] = map[string]any{"id": "p-1", "title": "P one", "metadata": map[string]any{"_review_status": "proposed", "written_by": "th/lfoletti/team/acme"}}
	if got := listOf(t, sessions["mdupont"], map[string]any{"brain": "team/acme", "review_status": "proposed"}); idsOfList(got) != "" || got.Vanished != 2 {
		t.Fatalf("mdupont, another's proposal: %+v", got)
	}
	if got := listOf(t, sessions["kmlead"], map[string]any{"brain": "team/acme", "review_status": "proposed"}); idsOfList(got) != "p-1" || got.Vanished != 1 {
		t.Fatalf("curator proposed: %+v", got)
	}
}

// A document's text comes with its metadata: the read of a page takes the
// same bound as the aggregate, past the 4 MiB of a gRPC client.
func TestListReadsALongDocument(t *testing.T) {
	b := conventionBench(t)
	b.brain.rows = []map[string]string{{"document_id": "big-1"}}
	b.brain.docs = map[string]map[string]any{"big-1": {"id": "big-1", "title": "Big", "content": strings.Repeat("x", 5<<20)}}
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	if got := listOf(t, b.federated(t, k.Secret), map[string]any{"brain": "team/acme"}); idsOfList(got) != "big-1" || got.Documents[0].Title != "Big" {
		t.Fatalf("list: %+v", got)
	}
}

// ResourceExhausted for another cause than the size of the answer (a quota
// of the engine) is an error, not a cut list.
func TestListTellsAQuotaFromALongAnswer(t *testing.T) {
	b := conventionBench(t)
	b.brain.rowDocs = true
	b.brain.rows = []map[string]string{{"document_id": "a-1"}}
	b.brain.exhausted = "quota of the key exceeded"
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	b.brain.calls = nil
	res := mustCall(t, b.federated(t, k.Secret), "th_list", map[string]any{"brain": "team/acme"})
	if !res.IsError || !strings.Contains(text(res), "quota of the key exceeded") || len(b.brain.calls) != 1 {
		t.Fatalf("quota: %s, %d calls", text(res), len(b.brain.calls))
	}
}

// Past the bound of one aggregate, the engine keeps the groups with the
// most chunks: prefix and after then filter at the gateway what is left,
// so the small documents of a very large brain cannot be reached, and a
// page moves when the counts change. A known limit: it needs a cursor in
// the engine. This test shows it, and runs once the engine has one.
func TestListReachesEveryDocumentPastTheBound(t *testing.T) {
	t.Skip("known limit: past the bound, the small documents of a very large brain are out of reach")
	b := conventionBench(t)
	b.brain.rowDocs, b.brain.byCount = true, true
	b.brain.rows = []map[string]string{
		{"document_id": "big-1"}, {"document_id": "big-1"}, {"document_id": "big-1"},
		{"document_id": "big-2"}, {"document_id": "big-2"},
		{"document_id": "small-1"},
	}
	defer func(n int) { groupLimit = n }(groupLimit)
	groupLimit = 2
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	if got := listOf(t, b.federated(t, k.Secret), map[string]any{"brain": "team/acme", "prefix": "small-"}); idsOfList(got) != "small-1" {
		t.Fatalf("small-1 out of reach: %+v", got)
	}
}
