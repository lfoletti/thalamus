package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lfoletti/thalamus/gateway/rights"
)

// th_list names the documents of a brain the caller may read, without
// their text: one aggregate_metadata groups the brain's chunks by
// document, under the caller's key and in the brain's collection. A page
// holds listDefault documents unless limit says otherwise, listMax at
// most; a prefix, a cursor and each filter value are listValueMax bytes
// at most.
const (
	listDefault  = 50
	listMax      = 200
	listValueMax = 256
)

// listFields are the metadata of a document that th_list gives, in the
// order of the engine's group_by after document_id.
var listFields = []string{"title", "nature", "theme", "status", "date"}

// listFilters are the metadata th_list filters on, sent to the engine as
// equality filters.
var listFilters = []string{"theme", "nature", "status", "context"}

type listArgs struct {
	Brain        string `json:"brain"`
	Theme        string `json:"theme,omitempty"`
	Nature       string `json:"nature,omitempty"`
	Status       string `json:"status,omitempty"`
	Context      string `json:"context,omitempty"`
	ReviewStatus string `json:"review_status,omitempty"`
	Prefix       string `json:"prefix,omitempty"`
	After        string `json:"after,omitempty"`
	Limit        int    `json:"limit,omitempty"`
}

// filter is the value of one metadata filter of the call.
func (a listArgs) filter(key string) string {
	return map[string]string{"theme": a.Theme, "nature": a.Nature, "status": a.Status, "context": a.Context}[key]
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
	// number: its spelling is lost, so it is not named.
	Unnamed int `json:"unnamed"`
	// Cut says the engine answered as many groups as one call returns:
	// the list may miss documents.
	Cut bool `json:"cut"`
}

func (s *Server) addListTool(srv *mcp.Server, user string) {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	srv.AddTool(&mcp.Tool{Name: "th_list", Description: "Lists the documents of a brain the caller may read, without their text: id, title, nature, theme, status and date of each, in byte order of the ids. Filters: theme, nature, status, context (metadata equal to the value) and prefix (ids that start with it). A page holds 50 documents unless limit says otherwise (200 at most); next is the id to pass as after for the following page. Only accepted documents are listed; a curator may ask for review_status proposed or rejected. unnamed counts the documents whose id the engine sent back as a number; cut says the brain holds more groups than one call reads.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"brain":         map[string]any{"type": "string"},
			"theme":         str("metadata theme equal to this value"),
			"nature":        str("metadata nature equal to this value"),
			"status":        str("metadata status equal to this value"),
			"context":       str("metadata context equal to this value"),
			"review_status": map[string]any{"type": "string", "enum": []string{"accepted", "proposed", "rejected"}, "description": "default accepted; proposed and rejected for a curator"},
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
	for _, f := range []struct{ name, v string }{{"prefix", a.Prefix}, {"after", a.After}, {"theme", a.Theme}, {"nature", a.Nature}, {"status", a.Status}, {"context", a.Context}} {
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

func (s *Server) list(ctx context.Context, user string, args listArgs) *mcp.CallToolResult {
	b, err := s.brainFor(user, args.Brain, rights.Read, "th_list")
	if err != nil {
		return errResult(err)
	}
	if err := checkList(args); err != nil {
		return errResult(fmt.Errorf("th_list: %w", err))
	}
	entry := Entry{User: user, Brain: args.Brain, Tool: "th_list"}
	// A document that waits for review, or was rejected, is listed to a
	// curator only. The gateway always names the status to the engine, so
	// an engine run without the review gate lists no proposal either.
	if args.ReviewStatus == "" {
		args.ReviewStatus = "accepted"
	}
	if access, _ := s.rights().Access(user, args.Brain); args.ReviewStatus != "accepted" && access != rights.Curate {
		err := fmt.Errorf("th_list: %s is not a curator of %s: review_status %s is for a curator", user, args.Brain, args.ReviewStatus)
		entry.Error, entry.Denied = err.Error(), true
		s.note(entry)
		return errResult(err)
	}
	report, err := s.listReport(ctx, b, user, args)
	if err != nil {
		entry.Error, entry.Denied = err.Error(), denied(err)
		s.note(entry)
		return errResult(fmt.Errorf("th_list: %w", err))
	}
	entry.OK = true
	if len(report.Documents) > 0 {
		var ids []string
		for _, d := range report.Documents {
			ids = append(ids, d.ID)
		}
		entry.IDs = map[string]any{"listed": ids}
	}
	s.note(entry)
	return jsonResult(report)
}

func (s *Server) listReport(ctx context.Context, b rights.Brain, user string, args listArgs) (listReport, error) {
	r := listReport{Brain: args.Brain, Documents: []listedDoc{}}
	filters := map[string]string{"_review_status": args.ReviewStatus}
	for _, k := range listFilters {
		if v := args.filter(k); v != "" {
			filters[k] = v
		}
	}
	groups, err := s.groups(ctx, b, user, args.Brain, append([]string{"document_id"}, listFields...), filters)
	if err != nil {
		return r, err
	}
	r.Cut = len(groups) >= groupLimit
	// The engine groups by the fields: a document whose chunks agree is
	// one group. A document is listed once whatever its chunks say.
	seen := map[string]bool{}
	var docs []listedDoc
	for _, g := range groups {
		id, text := g.Keys["document_id"].(string)
		if !text {
			r.Unnamed++
			continue
		}
		if seen[id] || !strings.HasPrefix(id, args.Prefix) || id <= args.After {
			continue
		}
		seen[id] = true
		docs = append(docs, listedDoc{ID: id, Title: g.key("title"), Nature: g.key("nature"), Theme: g.key("theme"), Status: g.key("status"), Date: g.key("date")})
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	limit := args.Limit
	if limit == 0 {
		limit = listDefault
	}
	if len(docs) > limit {
		docs = docs[:limit]
		r.Next = docs[limit-1].ID
	}
	r.Documents = append(r.Documents, docs...)
	return r, nil
}
