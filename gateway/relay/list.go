package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/rights"
)

// th_list names the documents of a brain the caller may read, without
// their text. One aggregate_metadata groups the brain's chunks by
// document, under the caller's key and in the brain's collection; then
// knowledge_get reads the metadata of each document of the page, on the
// same connection. The engine reads every grouped value that looks like a
// number as a number, and cannot send back Infinity or NaN: grouped by a
// title, one document titled so would fail every list of the brain. The
// documents are grouped by id only.
//
// A page holds listDefault documents unless limit says otherwise, listMax
// at most; the brain's name, a prefix, a cursor and each filter value are
// listValueMax bytes at most.
const (
	listDefault  = 50
	listMax      = 200
	listValueMax = 256
)

// listRecvMax bounds the answer of the engine's groups that the gateway
// reads, for th_list only: a gRPC client reads 4 MiB by default, some
// 20 000 documents. 64 MiB holds the groupLimit groups of ids of 600 bytes.
// A longer answer is asked again for a quarter of the groups, and the
// list says it is cut.
var listRecvMax = 64 << 20

// listFilters are the metadata th_list filters on, sent to the engine as
// equality filters. written_by is the key the engine stamped on the write.
var listFilters = []string{"theme", "nature", "status", "context", "written_by"}

type listArgs struct {
	Brain        string `json:"brain"`
	Theme        string `json:"theme,omitempty"`
	Nature       string `json:"nature,omitempty"`
	Status       string `json:"status,omitempty"`
	Context      string `json:"context,omitempty"`
	WrittenBy    string `json:"written_by,omitempty"`
	ReviewStatus string `json:"review_status,omitempty"`
	Prefix       string `json:"prefix,omitempty"`
	After        string `json:"after,omitempty"`
	Limit        int    `json:"limit,omitempty"`
}

// filter is the value of one metadata filter of the call.
func (a listArgs) filter(key string) string {
	return map[string]string{"theme": a.Theme, "nature": a.Nature, "status": a.Status, "context": a.Context, "written_by": a.WrittenBy}[key]
}

type listedDoc struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Nature string `json:"nature,omitempty"`
	Theme  string `json:"theme,omitempty"`
	Status string `json:"status,omitempty"`
	Date   string `json:"date,omitempty"`
}

type listReport struct {
	Brain     string      `json:"brain"`
	Documents []listedDoc `json:"documents"`
	// Next is the id to pass as after for the following page.
	Next string `json:"next,omitempty"`
	// Unnamed counts the documents whose id the engine sent back as a
	// number, among those the prefix and the cursor keep: its spelling is
	// lost, so it is not named.
	Unnamed int `json:"unnamed"`
	// Vanished counts the documents of the page that could not be read as
	// listed: deleted or renamed since the engine grouped them, or moved
	// out of the review status the list asked for.
	Vanished int `json:"vanished"`
	// Cut says the list may miss documents: the engine answered as many
	// groups as one call returns, or more than the gateway reads.
	Cut bool `json:"cut"`
}

func (s *Server) addListTool(srv *mcp.Server, user string) {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	srv.AddTool(&mcp.Tool{Name: "th_list", Description: "Lists the documents of a brain the caller may read, without their text: id, title, nature, theme, status and date of each, in byte order of the ids. nature, theme, status and date are the metadata of the brain's convention, as each document carries them. Filters: theme, nature, status, context, written_by (metadata equal to the value; written_by is the key the gateway wrote with, th/<login>/<brain>) and prefix (ids that start with it). A page holds 50 documents unless limit says otherwise (200 at most); next is the id to pass as after for the following page. Accepted documents are listed unless review_status says otherwise; with proposed or rejected, a curator lists them all and anyone else only those they wrote. unnamed counts the documents whose id the engine sent back as a number; vanished counts the documents of the page gone or changed since; cut says the list may miss documents.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"brain":         map[string]any{"type": "string"},
			"theme":         str("metadata theme equal to this value"),
			"nature":        str("metadata nature equal to this value"),
			"status":        str("metadata status equal to this value"),
			"context":       str("metadata context equal to this value"),
			"written_by":    str("the key that wrote the document, th/<login>/<brain>"),
			"review_status": map[string]any{"type": "string", "enum": []string{"accepted", "proposed", "rejected"}, "description": "default accepted; with proposed or rejected, a curator lists them all, anyone else their own"},
			"prefix":        str("ids that start with it"),
			"after":         str("the next of the previous page"),
			"limit":         map[string]any{"type": "integer", "description": "default 50, at most 200"},
		}, "required": []string{"brain"}}},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args listArgs
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				err = fmt.Errorf("th_list: %w", err)
				s.note(Entry{User: user, Tool: "th_list", Error: err.Error(), Denied: true})
				return errResult(err), nil
			}
			return s.list(ctx, user, args), nil
		})
}

// checkList checks the bounds of each entry, before any brain is asked.
func checkList(a listArgs) error {
	if a.Limit < 0 || a.Limit > listMax {
		return fmt.Errorf("limit must be between 0 and %d", listMax)
	}
	for _, f := range []struct{ name, v string }{{"brain", a.Brain}, {"prefix", a.Prefix}, {"after", a.After}, {"theme", a.Theme}, {"nature", a.Nature}, {"status", a.Status}, {"context", a.Context}, {"written_by", a.WrittenBy}} {
		if len(f.v) > listValueMax {
			return fmt.Errorf("%s is longer than %d bytes", f.name, listValueMax)
		}
	}
	switch a.ReviewStatus {
	case "", "accepted", "proposed", "rejected":
		return nil
	}
	return errors.New("review_status must be accepted, proposed or rejected")
}

// list answers th_list. It is a read: the audit names the listed ids only
// on a brain with audit_reads, and always names a refusal.
func (s *Server) list(ctx context.Context, user string, args listArgs) *mcp.CallToolResult {
	entry := Entry{User: user, Brain: args.Brain, Tool: "th_list"}
	// A refusal of the gateway, before any brain, is a named line.
	refuse := func(err error) *mcp.CallToolResult {
		entry.Error, entry.Denied = err.Error(), true
		s.note(entry)
		return errResult(err)
	}
	// The bounds come first: an error names the brain, and a brain name
	// past the bound would come back whole, and go to the audit.
	if err := checkList(args); err != nil {
		if len(args.Brain) > listValueMax {
			entry.Brain = ""
		}
		return refuse(fmt.Errorf("th_list: %w", err))
	}
	b, err := s.brainFor(user, args.Brain, rights.Read, "th_list")
	if err != nil {
		return refuse(err)
	}
	if args.ReviewStatus == "" {
		args.ReviewStatus = "accepted"
	}
	// A document under review is served to its author and the curators
	// only, as th_get serves it. The author is the key the engine stamped
	// on the write: the gateway sets the filter, and the caller may not
	// name another.
	if access, _ := s.rights().Access(user, args.Brain); args.ReviewStatus != "accepted" && access != rights.Curate {
		own := keys.ID(user, args.Brain)
		if args.WrittenBy != "" && args.WrittenBy != own {
			return refuse(fmt.Errorf("th_list: %s lists its own %s documents only, written by %s", user, args.ReviewStatus, own))
		}
		args.WrittenBy = own
	}
	report, err := s.listReport(ctx, b, user, args)
	if err != nil {
		entry.Error, entry.Denied = err.Error(), denied(err)
		s.note(entry)
		return errResult(fmt.Errorf("th_list: %w", err))
	}
	entry.OK = true
	if len(report.Documents) > 0 {
		ids := make([]string, len(report.Documents))
		for i, d := range report.Documents {
			ids[i] = d.ID
		}
		entry.IDs = map[string]any{"listed": ids}
	}
	s.note(entry)
	return jsonResult(report)
}

// listGroups asks the engine for the documents of the brain, one group
// each. An answer past listRecvMax is asked again for a quarter of the
// groups: it held more than the new limit, so the new answer is full, and
// a full answer may miss documents (cut).
func listGroups(ctx context.Context, call brainCall, filters map[string]string) (groups []group, cut bool, err error) {
	for limit := groupLimit; ; limit /= 4 {
		groups, err = groupsOf(ctx, call, []string{"document_id"}, filters, limit, grpc.MaxCallRecvMsgSize(listRecvMax))
		if tooLong(err) && limit/4 > 0 {
			continue
		}
		return groups, len(groups) >= limit, err
	}
}

// tooLong says the answer was past the bound the gateway reads: gRPC says
// so in its message. A ResourceExhausted of the engine itself (a quota)
// stays an error.
func tooLong(err error) bool {
	return status.Code(err) == codes.ResourceExhausted && strings.Contains(err.Error(), "received message larger than max")
}

func (s *Server) listReport(ctx context.Context, b rights.Brain, user string, args listArgs) (listReport, error) {
	r := listReport{Brain: args.Brain, Documents: []listedDoc{}}
	filters := map[string]string{"_review_status": args.ReviewStatus}
	for _, k := range listFilters {
		if v := args.filter(k); v != "" {
			filters[k] = v
		}
	}
	call, done, err := s.brainCaller(b, user, args.Brain)
	if err != nil {
		return r, err
	}
	defer done()
	groups, cut, err := listGroups(ctx, call, filters)
	if err != nil {
		return r, err
	}
	r.Cut = cut
	var ids []string
	for _, g := range groups {
		// An id the engine read as a number is kept or left by the
		// spelling of the number.
		id, named := g.Keys["document_id"].(string)
		if !named {
			id = g.key("document_id")
		}
		if !strings.HasPrefix(id, args.Prefix) || id <= args.After {
			continue
		}
		if !named {
			r.Unnamed++
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	limit := args.Limit
	if limit == 0 {
		limit = listDefault
	}
	if len(ids) > limit {
		ids = ids[:limit]
		r.Next = ids[limit-1]
	}
	// The list form of knowledge_get reads listRead documents a call. A
	// document that is gone, or no longer in the status asked, is skipped.
	for len(ids) > 0 {
		n := min(len(ids), listRead)
		docs, err := listedOf(ctx, call, ids[:n])
		if err != nil {
			return r, err
		}
		for _, id := range ids[:n] {
			d, found := docs[id]
			if !found || !d.listable(args) {
				r.Vanished++
				continue
			}
			r.Documents = append(r.Documents, d.listedDoc)
		}
		ids = ids[n:]
	}
	return r, nil
}

// listRead is the engine's bound on the ids of one knowledge_get.
const listRead = 100

// readDocument is one document of the page as knowledge_get returns it,
// with what decides whether the caller may see it.
type readDocument struct {
	listedDoc
	review, writtenBy string
}

// listable says the document is still what the list asked for: the same
// review status (a document without one is accepted) and, when the gateway
// set it, the same writer. th_get serves a document under review to its
// author and the curators only; a document that changed since the engine
// grouped it is not shown.
func (d readDocument) listable(args listArgs) bool {
	review := d.review
	if review == "" {
		review = "accepted"
	}
	return review == args.ReviewStatus && (args.WrittenBy == "" || d.writtenBy == args.WrittenBy)
}

// listedOf reads the title and metadata of the page's documents, by id.
// The engine sends the text too: the answer takes the bound of the
// aggregate. knowledge_get takes no collection: the brain's row guard
// checks the documents against the key, and lists the others in missing.
func listedOf(ctx context.Context, call brainCall, ids []string) (map[string]readDocument, error) {
	result, err := call(ctx, "knowledge_get", map[string]any{"knowledge_ids": ids, "collection": nil}, grpc.MaxCallRecvMsgSize(listRecvMax))
	if err != nil {
		return nil, err
	}
	var got struct {
		Knowledges []struct {
			ID       string            `json:"id"`
			Title    string            `json:"title"`
			Metadata map[string]string `json:"metadata"`
		} `json:"knowledges"`
	}
	if err := json.Unmarshal([]byte(result), &got); err != nil {
		return nil, fmt.Errorf("decode knowledge_get: %w", err)
	}
	out := map[string]readDocument{}
	for _, k := range got.Knowledges {
		md := k.Metadata
		out[k.ID] = readDocument{listedDoc{ID: k.ID, Title: k.Title, Nature: md["nature"], Theme: md["theme"], Status: md["status"], Date: md["date"]}, md["_review_status"], md["written_by"]}
	}
	return out, nil
}
