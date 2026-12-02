package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/lfoletti/thalamus/gateway/convention"
	"github.com/lfoletti/thalamus/gateway/rights"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// formerIDs is the metadata key of a renamed document that names its
// former ids, separated by spaces: th_get finds the document under any of
// them.
const formerIDs = "former_ids"

type renameArgs struct {
	Brain       string            `json:"brain"`
	KnowledgeID string            `json:"knowledge_id"`
	NewID       string            `json:"new_id"`
	Title       string            `json:"title"`
	Content     string            `json:"content"`
	Metadata    map[string]string `json:"metadata"`
}

func (s *Server) addRenameTool(srv *mcp.Server, user string) {
	srv.AddTool(&mcp.Tool{Name: "th_rename", Description: "Gives an accepted document a new id, as a curator: the document is written again under new_id, with its author, title, source and text (or the title and content sent), its metadata and the keys sent (an empty value removes a key), and metadata former_ids naming its former ids; then the old id is deleted. th_get still serves the document under a former id. In a brain with a convention, new_id and the metadata follow it, as in th_add. Run again after a failure, it finishes the rename.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"brain":        map[string]any{"type": "string"},
			"knowledge_id": map[string]any{"type": "string", "description": "the document's present id"},
			"new_id":       map[string]any{"type": "string"},
			"title":        map[string]any{"type": "string", "description": "a new title; absent or empty, the document keeps its own"},
			"content":      map[string]any{"type": "string", "description": "a corrected text; absent or empty, the document keeps its own"},
			"metadata":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "keys to set; an empty value removes the key"},
		}, "required": []string{"brain", "knowledge_id", "new_id"}}},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args renameArgs
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errResult(fmt.Errorf("th_rename: %w", err)), nil
			}
			return s.rename(ctx, user, args), nil
		})
}

// stored is a document as knowledge_get returns it.
type stored struct {
	Title      string            `json:"title"`
	Author     string            `json:"author"`
	SourceURL  string            `json:"source_url"`
	Content    string            `json:"content"`
	Collection string            `json:"collection"`
	Metadata   map[string]string `json:"metadata"`
}

// readWhole reads a document whole, found false when the brain has none of
// that id.
func (s *Server) readWhole(ctx context.Context, b rights.Brain, user, name, id string) (stored, bool, error) {
	result, err := s.callBrain(ctx, b, user, name, "knowledge_get", map[string]any{"knowledge_id": id, "collection": nil})
	if status.Code(err) == codes.NotFound {
		return stored{}, false, nil
	}
	if err != nil {
		return stored{}, false, err
	}
	var got struct {
		Knowledge stored `json:"knowledge"`
	}
	if err := json.Unmarshal([]byte(result), &got); err != nil {
		return stored{}, false, fmt.Errorf("decode knowledge_get %s: %w", id, err)
	}
	return got.Knowledge, true, nil
}

// formerOf lists a document's former ids.
func formerOf(md map[string]string) []string { return strings.Fields(md[formerIDs]) }

func (s *Server) rename(ctx context.Context, user string, args renameArgs) *mcp.CallToolResult {
	ids := map[string]any{"knowledge_id": args.KnowledgeID, "new_id": args.NewID}
	b, err := s.brainFor(user, args.Brain, rights.Curate, "th_rename")
	if err != nil {
		return errResult(err)
	}
	entry := Entry{User: user, Brain: args.Brain, Tool: "th_rename", IDs: ids}
	fail := func(err error) *mcp.CallToolResult {
		entry.Error, entry.Denied = err.Error(), denied(err)
		s.note(entry)
		return errResult(fmt.Errorf("th_rename: %w", err))
	}
	old, id := args.KnowledgeID, args.NewID
	if old == "" || id == "" || old == id {
		return fail(errors.New("knowledge_id and new_id are required, and differ"))
	}
	// former_ids is a list separated by spaces: an id with one could not
	// be found in it.
	if strings.ContainsFunc(old+id, unicode.IsSpace) {
		return fail(errors.New("knowledge_id and new_id are ids without spaces"))
	}
	if err := numericID("new_id", id); err != nil {
		return fail(err)
	}
	// A theme document declares its theme by its id.
	if strings.HasPrefix(old, convention.ThemePrefix) || strings.HasPrefix(id, convention.ThemePrefix) {
		return fail(fmt.Errorf("%s declares a theme by its id: it is not renamed", convention.ThemePrefix+"<subject>"))
	}
	target, targetFound, err := s.readWhole(ctx, b, user, args.Brain, id)
	if err != nil {
		return fail(err)
	}
	doc, found, err := s.readWhole(ctx, b, user, args.Brain, old)
	if err != nil {
		return fail(err)
	}
	// A new_id taken by another document is refused; taken by this rename,
	// half done, only the old id is left to delete. The document this
	// rename wrote is accepted, names the old id among its former ids and,
	// while the old document is there, has its text, or the corrected text
	// sent: a proposal, or a new document written under the old id since,
	// is never deleted for it.
	text := doc.Content
	if strings.TrimSpace(args.Content) != "" {
		text = args.Content
	}
	st := target.Metadata["_review_status"]
	done := targetFound && (st == "" || st == "accepted") && slices.Contains(formerOf(target.Metadata), old) && (!found || target.Content == text)
	if targetFound && !done {
		return fail(fmt.Errorf("document %q exists: choose another new_id", id))
	}
	if !found && !done {
		return fail(fmt.Errorf("document %q not found in %s", old, args.Brain))
	}
	if st := doc.Metadata["_review_status"]; found && st != "" && st != "accepted" {
		return fail(fmt.Errorf("document %q is %s: only an accepted document is renamed", old, st))
	}
	former := formerOf(target.Metadata)
	if !done {
		md := keepStored(doc.Metadata, args.Metadata)
		for k, v := range args.Metadata {
			if v == "" {
				delete(md, k)
			}
		}
		// Renamed back to a former id, the document does not name itself.
		former = slices.DeleteFunc(formerOf(doc.Metadata), func(f string) bool { return f == id })
		if !slices.Contains(former, old) {
			former = append(former, old)
		}
		md[formerIDs] = strings.Join(former, " ")
		doc.Content = text
		if strings.TrimSpace(args.Title) != "" {
			doc.Title = args.Title
		}
		if c := b.Convention; c != nil {
			md, err = s.followsConvention(ctx, b, user, *c, addArgs{Brain: args.Brain, DocumentID: id, Content: doc.Content, Metadata: md}, false, old)
			if err != nil {
				return fail(err)
			}
		}
		req := map[string]any{"document_id": id, "content": doc.Content, "author": doc.Author, "metadata": md, "review_status": "accepted"}
		if doc.Title != "" {
			req["title"] = doc.Title
		}
		if doc.SourceURL != "" {
			req["source_url"] = doc.SourceURL
		}
		// The document stays in its collection, the brain's when the
		// engine names none.
		if doc.Collection != "" {
			req["collection"] = doc.Collection
		}
		if _, err := s.callBrain(ctx, b, user, args.Brain, "ingest_document", req); err != nil {
			return fail(err)
		}
	}
	if found {
		if _, err := s.callBrain(ctx, b, user, args.Brain, "knowledge_delete", map[string]any{"knowledge_id": old, "collection": nil}); err != nil {
			return fail(fmt.Errorf("%s written, %s not deleted (run th_rename again): %w", id, old, err))
		}
	}
	out := map[string]any{"knowledge_id": id, "renamed_from": old, "former_ids": former}
	if done {
		ids["resumed"], out["resumed"] = true, true
		if args.Title != "" || len(args.Metadata) > 0 {
			out["note"] = "resumed: the document under new_id was written by an earlier run; the title and metadata sent are not applied"
		}
	}
	entry.OK = true
	s.note(entry)
	return jsonResult(out)
}

// renamedTo finds the document that names id among its former ids, ""
// when none does. It groups the whole brain by former_ids and document_id,
// one call for each id th_get does not find: the engine of gateway/go.mod
// has no filter on a key's presence. One call returns groupLimit groups at
// most; cut says the search reached that bound. A former id the engine
// reads as a number comes back as one, and loses its spelling (007).
func (s *Server) renamedTo(ctx context.Context, b rights.Brain, user, name, id string) (to string, cut bool, err error) {
	groups, err := s.groups(ctx, b, user, name, []string{formerIDs, "document_id"}, nil)
	if err != nil {
		return "", false, err
	}
	for _, g := range groups {
		if slices.Contains(strings.Fields(g.key(formerIDs)), id) {
			return g.key("document_id"), false, nil
		}
	}
	return "", len(groups) >= groupLimit, nil
}
