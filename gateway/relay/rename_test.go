package relay

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/rights"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const oldID, newID = "rule:tests:old-name", "rule:git:new-name"

// renameBench is a brain with a convention, a curator, and one accepted
// document under oldID that the near-copy search finds.
func renameBench(t *testing.T) (*bench, *mcp.ClientSession) {
	t.Helper()
	b := conventionBench(t)
	withCurator(t, b)
	b.brain.docs = map[string]map[string]any{oldID: {
		"id": oldID, "title": "Old title", "author": "mdupont", "source_url": "https://wiki/old", "content": "A test fails without its code.",
		"metadata": map[string]any{"theme": "tests", "nature": "rule", "obsolete": "y", "former_ids": "rule:tests:older", "_review_status": "accepted", "written_by": "kmlead"},
	}}
	b.brain.hits = map[string][]fakeHit{"team-acme": {{ID: oldID, Snippet: "A test fails without its code."}}}
	kc, _ := keys.Issue(b.keysFile, "kmlead", "team/acme", "team-acme", rights.Curate)
	return b, b.federated(t, kc.Secret)
}

func (b *brain) count(tool string) int {
	n := 0
	for _, c := range b.calls {
		if c.Name == tool {
			n++
		}
	}
	return n
}

// th_rename writes the accepted document again under its new id, with its
// author, title, source and text, its metadata without the engine's keys,
// the keys sent (an empty value removes one) and its former ids, the old
// one added; the convention is followed, the near-copy search passes over
// the old document; then the old id is deleted, and the audit line names
// both ids.
func TestRenameWritesUnderTheNewIDAndDeletesTheOld(t *testing.T) {
	b, s := renameBench(t)
	res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID, "metadata": map[string]any{"theme": "git", "obsolete": ""}})
	if res.IsError || !strings.Contains(text(res), `"former_ids":["rule:tests:older","rule:tests:old-name"]`) || !strings.Contains(text(res), `"renamed_from":"`+oldID+`"`) {
		t.Fatalf("rename: %s", text(res))
	}
	in := b.brain.ingests()
	if len(in) != 1 {
		t.Fatalf("ingests: %v", in)
	}
	w := in[0]
	md, _ := w["metadata"].(map[string]any)
	if w["document_id"] != newID || w["author"] != "mdupont" || w["title"] != "Old title" || w["source_url"] != "https://wiki/old" || w["content"] != "A test fails without its code." || w["review_status"] != "accepted" {
		t.Fatalf("ingest: %v", w)
	}
	if w["collection"] != "team-acme" {
		t.Fatalf("collection: %v", w["collection"])
	}
	if md["theme"] != "git" || md["nature"] != "rule" || md["former_ids"] != "rule:tests:older "+oldID || md["obsolete"] != nil || md["_review_status"] != nil || md["written_by"] != nil || md["status"] != "current" {
		t.Fatalf("metadata: %v", md)
	}
	del := b.brain.named("knowledge_delete")
	if del["knowledge_id"] != oldID || del["collection"] != nil {
		t.Fatalf("delete: %v", del)
	}
	if b.brain.count("knowledge_delete") != 1 {
		t.Fatal("deleted more than once")
	}
	if l := b.auditLines(t); l[len(l)-1]["tool"] != "th_rename" || l[len(l)-1]["ok"] != true || l[len(l)-1]["ids"].(map[string]any)["new_id"] != newID || l[len(l)-1]["ids"].(map[string]any)["knowledge_id"] != oldID {
		t.Fatalf("audit: %v", l[len(l)-1])
	}
}

// A title and a content sent replace the old ones; empty, they keep them.
// The corrected text is checked against near copies, the old document
// apart.
func TestRenameTakesACorrectedTitleAndText(t *testing.T) {
	b, s := renameBench(t)
	res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID, "metadata": map[string]any{"theme": "git"}, "title": "New title", "content": "A test fails without its code, always."})
	if res.IsError {
		t.Fatalf("rename: %s", text(res))
	}
	if w := b.brain.ingests()[0]; w["title"] != "New title" || w["content"] != "A test fails without its code, always." {
		t.Fatalf("ingest: %v", w)
	}
	if q := b.brain.named("knowledge_search"); !strings.Contains(q["query"].(string), "always") {
		t.Fatalf("near copies searched for the old text: %v", q)
	}
	b.brain.calls = nil
	res = mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": "rule:git:other-name", "metadata": map[string]any{"theme": "git"}, "title": " ", "content": " "})
	if w := b.brain.ingests()[0]; res.IsError || w["title"] != "Old title" || w["content"] != "A test fails without its code." {
		t.Fatalf("empty title and content: %s %v", text(res), w)
	}
}

// A near copy of another document still refuses the rename.
func TestRenameRefusesANearCopyOfAnotherDocument(t *testing.T) {
	b, s := renameBench(t)
	b.brain.docs["rule:git:twin"] = map[string]any{"id": "rule:git:twin", "content": "A test fails without its code."}
	b.brain.hits["team-acme"] = append(b.brain.hits["team-acme"], fakeHit{ID: "rule:git:twin"})
	res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID, "metadata": map[string]any{"theme": "git"}})
	if !res.IsError || !strings.Contains(text(res), "near copy of rule:git:twin") || len(b.brain.ingests()) != 0 || b.brain.count("knowledge_delete") != 0 {
		t.Fatalf("twin: %s", text(res))
	}
}

// th_rename is refused, before any write, to a writer, without both ids or
// with the same id twice, on an unknown brain, when new_id names another
// document, when the old id names none, when the document is not
// accepted, and when the new id or metadata break the convention.
func TestRenameRefusals(t *testing.T) {
	b, s := renameBench(t)
	kw, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	if res := mustCall(t, b.federated(t, kw.Secret), "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID}); !res.IsError || !strings.Contains(text(res), "not a curator") {
		t.Fatalf("writer: %s", text(res))
	}
	b.brain.docs["rule:git:taken"] = map[string]any{"id": "rule:git:taken", "metadata": map[string]any{"former_ids": "rule:tests:else"}}
	b.brain.docs["rule:tests:proposal"] = map[string]any{"id": "rule:tests:proposal", "metadata": map[string]any{"_review_status": "proposed", "theme": "tests", "nature": "rule"}}
	for _, c := range []struct {
		old, new, want string
		md             map[string]any
	}{
		{"", newID, "are required", nil},
		{oldID, " ", "without spaces", nil},
		{oldID, oldID, "and differ", nil},
		{"rule:tests:old name", newID, "without spaces", nil},
		{oldID, "rule:git:new\tname", "without spaces", nil},
		{"theme:tests", newID, "declares a theme", nil},
		{oldID, "theme:git", "declares a theme", nil},
		{oldID, "rule:git:taken", `"rule:git:taken" exists`, nil},
		{"rule:tests:gone", newID, `"rule:tests:gone" not found`, nil},
		{"rule:tests:proposal", newID, "is proposed", nil},
		{oldID, newID, "starts with", nil},
		{oldID, "rule:git:x", "metadata nature", map[string]any{"theme": "git", "nature": "idea"}},
	} {
		res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": c.old, "new_id": c.new, "metadata": c.md})
		if !res.IsError || !strings.Contains(text(res), c.want) {
			t.Fatalf("%s → %s: %s", c.old, c.new, text(res))
		}
		if l := b.auditLines(t); l[len(l)-1]["tool"] != "th_rename" || l[len(l)-1]["ok"] != false {
			t.Fatalf("audit: %v", l[len(l)-1])
		}
	}
	if res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/none", "knowledge_id": oldID, "new_id": newID}); !res.IsError || !strings.Contains(text(res), "unknown brain") {
		t.Fatalf("unknown brain: %s", text(res))
	}
	res, _ := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "th_rename", Arguments: json.RawMessage(`{"brain": 5}`)})
	if res == nil || !res.IsError || !strings.Contains(text(res), "th_rename: json: cannot unmarshal") {
		t.Fatalf("bad arguments passed: %+v", res)
	}
	if len(b.brain.ingests()) != 0 || b.brain.count("knowledge_delete") != 0 {
		t.Fatalf("a refused rename wrote: %v", b.brain.calls)
	}
}

// Run again after the old id failed to go, th_rename only deletes it; run
// once more, there is nothing left to do. A failed write deletes nothing,
// a failed delete says to run again, and a failed read refuses.
func TestRenameFinishesAHalfDoneRename(t *testing.T) {
	b, s := renameBench(t)
	b.brain.failTool = "ingest_document"
	if res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID, "metadata": map[string]any{"theme": "git"}}); !res.IsError || b.brain.count("knowledge_delete") != 0 {
		t.Fatalf("failed write: %s", text(res))
	}
	b.brain.failTool = "knowledge_delete"
	if res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID, "metadata": map[string]any{"theme": "git"}}); !res.IsError || !strings.Contains(text(res), "run th_rename again") {
		t.Fatalf("failed delete: %s", text(res))
	}
	b.brain.failTool = ""
	b.brain.calls = nil
	b.brain.docs[newID] = map[string]any{"id": newID, "content": "A test fails without its code.", "metadata": map[string]any{"former_ids": "rule:tests:older " + oldID}}
	res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID})
	if res.IsError || len(b.brain.ingests()) != 0 || b.brain.named("knowledge_delete")["knowledge_id"] != oldID || !strings.Contains(text(res), `"former_ids":["rule:tests:older","`+oldID+`"]`) || !strings.Contains(text(res), `"resumed":true`) || strings.Contains(text(res), "not applied") {
		t.Fatalf("second run: %s %v", text(res), b.brain.calls)
	}
	delete(b.brain.docs, oldID)
	b.brain.calls = nil
	if res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID}); res.IsError || len(b.brain.ingests()) != 0 || b.brain.count("knowledge_delete") != 0 || !strings.Contains(text(res), `"resumed":true`) {
		t.Fatalf("third run: %s %v", text(res), b.brain.calls)
	}
	for _, id := range []string{newID, oldID} {
		b.brain.docs[oldID] = map[string]any{"id": oldID}
		delete(b.brain.docs, newID)
		b.brain.failID = id
		if res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID}); !res.IsError || !strings.Contains(text(res), "no such document "+id) {
			t.Fatalf("failed read of %s: %s", id, text(res))
		}
	}
	b.brain.failID, b.brain.badID = "", oldID
	if res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID}); !res.IsError || !strings.Contains(text(res), "decode knowledge_get "+oldID) {
		t.Fatalf("bad read: %s", text(res))
	}
}

// In a brain without a convention, the document is renamed as it is.
func TestRenameWithoutAConvention(t *testing.T) {
	b := start(t)
	withCurator(t, b)
	b.brain.missing = true
	b.brain.docs = map[string]map[string]any{"d-1": {"id": "d-1", "content": "Text.", "metadata": map[string]any{"k": "v"}}}
	kc, _ := keys.Issue(b.keysFile, "kmlead", "team/acme", "team-acme", rights.Curate)
	res := mustCall(t, b.federated(t, kc.Secret), "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": "d-1", "new_id": "any-name"})
	md, _ := b.brain.ingests()[0]["metadata"].(map[string]any)
	if res.IsError || md["k"] != "v" || md["former_ids"] != "d-1" || md["status"] != nil || b.brain.count("knowledge_search") != 0 {
		t.Fatalf("rename: %s %v", text(res), md)
	}
}

// th_rename refuses a new_id that reads as a number, as th_add does: the
// engine would group it as a number, and Infinity or NaN would fail
// th_list, th_themes and th_pending for the whole brain.
func TestRenameRefusesAnIDThatReadsAsANumber(t *testing.T) {
	b := start(t)
	withCurator(t, b)
	b.brain.missing = true
	b.brain.docs = map[string]map[string]any{"d-1": {"id": "d-1", "content": "Text."}}
	kc, _ := keys.Issue(b.keysFile, "kmlead", "team/acme", "team-acme", rights.Curate)
	s := b.federated(t, kc.Secret)
	for _, id := range []string{"NaN", "Infinity", "-inf", "2026"} {
		b.brain.calls = nil
		res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": "d-1", "new_id": id})
		if !res.IsError || !strings.Contains(text(res), "reads as a number") || len(b.brain.calls) != 0 {
			t.Fatalf("%s: %s %+v", id, text(res), b.brain.calls)
		}
	}
}

// th_get serves a renamed document under a former id, with renamed_from,
// under the same rules; an id no document had is not found, and a failed
// read of the former ids says so.
func TestGetServesARenamedDocumentUnderAFormerID(t *testing.T) {
	b := conventionBench(t)
	b.brain.docs = map[string]map[string]any{newID: {"id": newID, "content": "A test fails without its code.", "metadata": map[string]any{"former_ids": "rule:tests:older " + oldID}}}
	b.brain.rows = []map[string]string{{"document_id": "rule:git:plain"}, {"document_id": newID, "former_ids": "rule:tests:older " + oldID}}
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	res := mustCall(t, s, "th_get", map[string]any{"brain": "team/acme", "knowledge_id": oldID})
	var got struct {
		Knowledge   map[string]any `json:"knowledge"`
		RenamedFrom string         `json:"renamed_from"`
	}
	_ = json.Unmarshal([]byte(text(res)), &got)
	if res.IsError || got.Knowledge["id"] != newID || got.RenamedFrom != oldID {
		t.Fatalf("former id: %s", text(res))
	}
	if l := b.auditLines(t); l[len(l)-1]["ok"] != true || l[len(l)-1]["ids"].(map[string]any)["renamed_to"] != newID {
		t.Fatalf("audit: %v", l[len(l)-1])
	}
	res = mustCall(t, s, "th_get", map[string]any{"brain": "team/acme", "knowledge_id": newID})
	if res.IsError || strings.Contains(text(res), "renamed_from") {
		t.Fatalf("present id: %s", text(res))
	}
	if res := mustCall(t, s, "th_get", map[string]any{"brain": "team/acme", "knowledge_id": "rule:tests:never"}); !res.IsError || !strings.Contains(text(res), "not found") || strings.Contains(text(res), "former ids") {
		t.Fatalf("unknown id: %s", text(res))
	}
	b.brain.failGroup = "former_ids"
	if res := mustCall(t, s, "th_get", map[string]any{"brain": "team/acme", "knowledge_id": oldID}); !res.IsError || !strings.Contains(text(res), "former ids not read") {
		t.Fatalf("failed groups: %s", text(res))
	}
}

// A rename is resumed only from the document this rename wrote: accepted,
// with the text the old document has, or the corrected text sent. A
// proposal that names the old id among its former ids, or a new document
// written under the old id since, is not deleted for it. The resumed run
// says so in its result and audit line, and says that the title and
// metadata sent are not applied.
func TestRenameResumesOnlyItsOwnHalfDoneRename(t *testing.T) {
	b, s := renameBench(t)
	call := func(extra map[string]any) *mcp.CallToolResult {
		args := map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID}
		for k, v := range extra {
			args[k] = v
		}
		b.brain.calls = nil
		return mustCall(t, s, "th_rename", args)
	}
	b.brain.docs[newID] = map[string]any{"id": newID, "content": "A test fails without its code.", "metadata": map[string]any{"former_ids": oldID, "_review_status": "proposed"}}
	if res := call(nil); !res.IsError || !strings.Contains(text(res), "exists") || b.brain.count("knowledge_delete") != 0 {
		t.Fatalf("a proposal resumes: %s", text(res))
	}
	b.brain.docs[newID] = map[string]any{"id": newID, "content": "Another text.", "metadata": map[string]any{"former_ids": oldID}}
	if res := call(nil); !res.IsError || !strings.Contains(text(res), "exists") || b.brain.count("knowledge_delete") != 0 {
		t.Fatalf("another text resumes: %s", text(res))
	}
	if res := call(map[string]any{"content": "Another text.", "title": "T", "metadata": map[string]any{"theme": "git"}}); res.IsError || !strings.Contains(text(res), `"resumed":true`) || !strings.Contains(text(res), "title and metadata sent are not applied") || b.brain.count("knowledge_delete") != 1 {
		t.Fatalf("the corrected text resumes: %s", text(res))
	}
	if l := b.auditLines(t); l[len(l)-1]["ids"].(map[string]any)["resumed"] != true {
		t.Fatalf("audit: %v", l[len(l)-1])
	}
}

// Renamed back to a former id, the document does not name its own id
// among its former ids.
func TestRenameBackDropsTheNewIDFromTheFormerIDs(t *testing.T) {
	b, s := renameBench(t)
	res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": "rule:tests:older"})
	if md, _ := b.brain.ingests()[0]["metadata"].(map[string]any); res.IsError || md["former_ids"] != oldID {
		t.Fatalf("back: %s %v", text(res), md)
	}
}

// A document stored in another collection than the brain's is written
// again in its own.
func TestRenameKeepsTheDocumentsCollection(t *testing.T) {
	b, s := renameBench(t)
	b.brain.docs[oldID]["collection"] = "team-acme-old"
	res := mustCall(t, s, "th_rename", map[string]any{"brain": "team/acme", "knowledge_id": oldID, "new_id": newID, "metadata": map[string]any{"theme": "git"}})
	if res.IsError || b.brain.ingests()[0]["collection"] != "team-acme-old" {
		t.Fatalf("collection: %s %v", text(res), b.brain.ingests())
	}
}

// former_ids is th_rename's: th_add does not write the value sent; a
// rewrite keeps the stored one.
func TestAddDoesNotWriteFormerIDs(t *testing.T) {
	b, s := renameBench(t)
	res := mustCall(t, s, "th_add", map[string]any{"brain": "team/acme", "document_id": "rule:git:fresh", "content": "Fresh text about branches.", "metadata": map[string]any{"theme": "git", "nature": "rule", "former_ids": oldID}})
	if md, _ := b.brain.ingests()[0]["metadata"].(map[string]any); res.IsError || md["former_ids"] != nil {
		t.Fatalf("new: %s %v", text(res), md)
	}
	b.brain.calls = nil
	res = mustCall(t, s, "th_add", map[string]any{"brain": "team/acme", "document_id": oldID, "content": "A test fails without its code, rewritten.", "metadata": map[string]any{"former_ids": "rule:tests:forged"}})
	if md, _ := b.brain.ingests()[0]["metadata"].(map[string]any); res.IsError || md["former_ids"] != "rule:tests:older" {
		t.Fatalf("rewrite: %s %v", text(res), md)
	}
}

// The former-id fallback keeps th_get's rules: a renamed document waiting
// for review is not found by a reader, and a brain served in excerpts cuts
// it. A read of the former ids that reaches the bound of one call says the
// search was cut; a document the engine answers with null refuses.
func TestGetFallbackKeepsTheRules(t *testing.T) {
	b := conventionBench(t)
	b.brain.docs = map[string]map[string]any{"rule:git:pending": {"id": "rule:git:pending", "author": "lfoletti", "content": "Pending.", "metadata": map[string]any{"_review_status": "proposed"}}}
	b.brain.rows = []map[string]string{{"document_id": "rule:git:other"}, {"document_id": "rule:git:pending", "former_ids": "rule:tests:p"}, {"document_id": "rule:git:null", "former_ids": "rule:tests:n"}}
	b.brain.nullID = "rule:git:null"
	k, _ := keys.Issue(b.keysFile, "mdupont", "team/acme", "team-acme", rights.Read)
	s := b.federated(t, k.Secret)
	if res := mustCall(t, s, "th_get", map[string]any{"brain": "team/acme", "knowledge_id": "rule:tests:p"}); !res.IsError || !strings.Contains(text(res), "not found") {
		t.Fatalf("pending: %s", text(res))
	}
	if res := mustCall(t, s, "th_get", map[string]any{"brain": "team/acme", "knowledge_id": "rule:tests:n"}); !res.IsError || !strings.Contains(text(res), "decode") {
		t.Fatalf("null: %s", text(res))
	}
	defer func(n int) { groupLimit = n }(groupLimit)
	groupLimit = 1
	if res := mustCall(t, s, "th_get", map[string]any{"brain": "team/acme", "knowledge_id": "rule:tests:p"}); !res.IsError || !strings.Contains(text(res), "former ids read in the first 1 groups only") {
		t.Fatalf("cut: %s", text(res))
	}
	e, secret := excerptBench(t)
	e.brain.missing = true
	e.brain.docs["plan-v2.md"] = map[string]any{"id": "plan-v2.md", "collection": "team-acme", "content": "The code word is MARMOT.", "source_url": "https://wiki/plan"}
	e.brain.rows = []map[string]string{{"document_id": "plan-v2.md", "former_ids": "plan-v1.md"}}
	res := mustCall(t, e.federated(t, secret), "th_get", map[string]any{"brain": "team/acme", "knowledge_id": "plan-v1.md"})
	if res.IsError || strings.Contains(text(res), "MARMOT") || !strings.Contains(text(res), `"excerpt"`) || !strings.Contains(text(res), `"renamed_from":"plan-v1.md"`) {
		t.Fatalf("excerpt: %s", text(res))
	}
}

// In a brain without a convention too, th_add does not write former_ids.
func TestAddWithoutAConventionDoesNotWriteFormerIDs(t *testing.T) {
	b := start(t)
	k, _ := keys.Issue(b.keysFile, "lfoletti", "team/acme", "team-acme", rights.Write)
	b.brain.missing = true
	res := mustCall(t, b.federated(t, k.Secret), "th_add", map[string]any{"brain": "team/acme", "document_id": "d-2", "content": "Text.", "metadata": map[string]any{"former_ids": "d-1", "k": "v"}})
	if md, _ := b.brain.ingests()[0]["metadata"].(map[string]any); res.IsError || md["former_ids"] != nil || md["k"] != "v" {
		t.Fatalf("add: %s %v", text(res), md)
	}
}
