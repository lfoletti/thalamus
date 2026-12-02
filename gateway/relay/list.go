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
	// Cut says the list may miss documents: the engine answered as many
	// groups as one call returns, or more than the gateway reads.
	Cut bool `json:"cut"`
}

func (s *Server) addListTool(srv *mcp.Server, user string) {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	srv.AddTool(&mcp.Tool{Name: "th_list", Description: "Lists the documents of a brain the caller may read, without their text: id, title, nature, theme, status and date of each, in byte order of the ids. nature, theme, status and date are the metadata of the brain's convention, as each document carries them. Filters: theme, nature, status, context, written_by (metadata equal to the value; written_by is the key the gateway wrote with, th/<login>/<brain>) and prefix (ids that start with it). A page holds 50 documents unless limit says otherwise (200 at most); next is the id to pass as after for the following page. Accepted documents are listed unless review_status says otherwise; with proposed or rejected, a curator lists them all and anyone else only those they wrote. unnamed counts the documents whose id the engine sent back as a number; cut says the list may miss documents.",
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
				return errResult(fmt.Errorf("th_list: %w", err)), nil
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
	// The bounds come first: an error names the brain, and a brain name
	// past the bound would come back whole.
	if err := checkList(args); err != nil {
		return errResult(fmt.Errorf("th_list: %w", err))
	}
	b, err := s.brainFor(user, args.Brain, rights.Read, "th_list")
	if err != nil {
		return errResult(err)
	}
	entry := Entry{User: user, Brain: args.Brain, Tool: "th_list"}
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
			err := fmt.Errorf("th_list: %s lists its own %s documents only, written by %s", user, args.ReviewStatus, own)
			entry.Error, entry.Denied = err.Error(), true
			s.note(entry)
			return errResult(err)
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
		if status.Code(err) == codes.ResourceExhausted && limit/4 > 0 {
			continue
		}
		return groups, len(groups) >= limit, err
	}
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
	for _, id := range ids {
		d, err := listedOf(ctx, call, id)
		if err != nil {
			return r, err
		}
		r.Documents = append(r.Documents, d)
	}
	return r, nil
}

// listedOf reads the metadata of one document of the page. knowledge_get
// takes no collection: the brain's row guard checks the document against
// the key.
func listedOf(ctx context.Context, call brainCall, id string) (listedDoc, error) {
	result, err := call(ctx, "knowledge_get", map[string]any{"knowledge_id": id, "collection": nil})
	if err != nil {
		return listedDoc{}, err
	}
	var got struct {
		Knowledge struct {
			Title    string            `json:"title"`
			Metadata map[string]string `json:"metadata"`
		} `json:"knowledge"`
	}
	if err := json.Unmarshal([]byte(result), &got); err != nil {
		return listedDoc{}, fmt.Errorf("decode knowledge_get %s: %w", id, err)
	}
	md := got.Knowledge.Metadata
	return listedDoc{ID: id, Title: got.Knowledge.Title, Nature: md["nature"], Theme: md["theme"], Status: md["status"], Date: md["date"]}, nil
}
