// Package rights reads rights.yaml: the brains an organisation runs, the
// groups of its users, and who may read or write each brain. It is the
// one place the gateway decides access; the engine then enforces it through
// the confined key the gateway issued.
package rights

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/liliang-cn/cortexdb/v2/pkg/authz"
	"gopkg.in/yaml.v3"
)

// Access is what a user may do on a brain. Write implies Read; Curate
// implies Write and adds the review of what others propose.
type Access int

const (
	None Access = iota
	Read
	Write
	Curate
)

func (a Access) String() string {
	switch a {
	case Read:
		return "read"
	case Write:
		return "write"
	case Curate:
		return "curate"
	}
	return "none"
}

// AllowsRead reports whether the access lets the user read the brain.
func (a Access) AllowsRead() bool { return a >= Read }

// AllowsWrite reports whether the access lets the user write to the brain.
func (a Access) AllowsWrite() bool { return a >= Write }

// Clearance is the CortexDB clearance a key issued for this access carries.
// None has no key.
func (a Access) Clearance() authz.Clearance {
	if a.AllowsWrite() {
		return authz.ReadWrite
	}
	return authz.ReadOnly
}

// Brain is one CortexDB server and, when the server is shared between
// brains, the collection this brain lives in. Without a collection the
// brain is the whole server: its keys are not confined. Since CortexDB
// v2.141.0 the engine opens its read-only graph tools to a confined key
// too, walking the key's part of the graph alone.
type Brain struct {
	Addr     string `yaml:"addr"`
	KeysFile string `yaml:"keys_file"`
	// Collection is empty when the brain is the whole server.
	Collection string   `yaml:"collection"`
	Readers    []string `yaml:"readers"`
	Writers    []string `yaml:"writers"`
	// Curators write, and review what the writers propose.
	Curators []string `yaml:"curators"`
	// Instructions say how to use the brain; /mcp gives them, under the
	// brain's name, to every caller who reads it, in its answer to
	// initialize. Optional.
	Instructions string `yaml:"instructions"`
	// RankWeight scales the brain's ranks in a federated recall; nil means 1.
	RankWeight *float64 `yaml:"weight"`
	// AuditReads asks for a named audit line per read of this brain. Without
	// it the reads are counted per day, without a name.
	AuditReads bool `yaml:"audit_reads"`
	// Pyramid is the collection of the brain's syntheses on the same
	// server, when a producer writes them; nil when there is none.
	Pyramid *Pyramid `yaml:"pyramid"`
	// ExcerptWords bounds what th_get and th_descend serve of a source
	// document: its first words, and the address of the original. A
	// publisher sets it when the sources are not its to hand out whole. 0
	// serves them whole.
	ExcerptWords int `yaml:"excerpt_words"`
	// Convention is what every document written to the brain declares: its
	// theme and nature from closed lists, the day of the dated natures, and
	// the likeness from which a new document is a near copy. nil takes any
	// document.
	Convention *Convention `yaml:"convention"`
	// Attribution is the notice that ends every context served from the
	// brain, by language; nil serves none.
	Attribution Attribution `yaml:"attribution"`
}

// Convention is a brain's rule for the documents written to it.
type Convention struct {
	Themes  []string `yaml:"themes"`
	Natures []string `yaml:"natures"`
	// Dated are the natures that must carry their day in metadata date.
	Dated []string `yaml:"dated"`
	// Near is the word likeness, above 0 and at most 1, from which a new
	// document is refused as a near copy of one the brain has; 0 means
	// DefaultNear.
	Near float64 `yaml:"near"`
	// Unsorted is the theme of a document whose theme the brain does not
	// know yet; "" means DefaultUnsorted. It is never one of Themes.
	Unsorted string `yaml:"unsorted"`
	// Emerge is how many documents must propose a theme before th_themes
	// names it a candidate; 0 means DefaultEmerge.
	Emerge int `yaml:"emerge"`
	// Statuses are the values metadata status may take; empty means
	// DefaultStatuses. A declared list must name current, the status of a
	// document written without one, and replaced, which documents already
	// carry: without it they could no longer be corrected or renamed.
	Statuses []string `yaml:"statuses"`
}

// DefaultStatuses are the statuses when a convention names none.
var DefaultStatuses = []string{"current", "replaced"}

// StatusList is the values metadata status may take.
func (c Convention) StatusList() []string {
	if len(c.Statuses) == 0 {
		return slices.Clone(DefaultStatuses)
	}
	return c.Statuses
}

// DefaultUnsorted is the unsorted theme when a convention names none.
const DefaultUnsorted = "unsorted"

// DefaultEmerge is the count of a candidate theme when a convention names none.
const DefaultEmerge = 5

// UnsortedTheme is the theme of a document the brain cannot file yet.
func (c Convention) UnsortedTheme() string {
	if c.Unsorted == "" {
		return DefaultUnsorted
	}
	return c.Unsorted
}

// EmergeAt is how many documents make a proposed theme a candidate.
func (c Convention) EmergeAt() int {
	if c.Emerge == 0 {
		return DefaultEmerge
	}
	return c.Emerge
}

// DefaultNear is the likeness of a near copy when a convention names none.
const DefaultNear = 0.8

// NearBound is the likeness from which a document is a near copy.
func (c Convention) NearBound() float64 {
	if c.Near == 0 {
		return DefaultNear
	}
	return c.Near
}

// key is a lower case word, or words joined by hyphens.
var key = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Name reports whether s may name a theme or a nature: lower case words
// joined by hyphens, and not a number, since the engine groups a value
// that reads as a number (2026, 1e5, inf, nan) as a number.
func Name(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return key.MatchString(s) && err != nil
}

func (c Convention) check() error {
	if len(c.Themes) == 0 {
		return errors.New("the convention needs themes")
	}
	if len(c.Natures) == 0 {
		return errors.New("the convention needs natures")
	}
	for kind, list := range map[string][]string{"theme": c.Themes, "nature": c.Natures, "status": c.Statuses} {
		seen := map[string]bool{}
		for _, v := range list {
			if !Name(v) {
				return fmt.Errorf("%s %q must be lower case words joined by hyphens, not a number", kind, v)
			}
			if seen[v] {
				return fmt.Errorf("%s %q twice", kind, v)
			}
			seen[v] = true
		}
	}
	if len(c.Statuses) > 0 && !(slices.Contains(c.Statuses, "current") && slices.Contains(c.Statuses, "replaced")) {
		return errors.New("the convention's statuses need current and replaced: current is the status of a document written without one, and replaced the one older documents carry")
	}
	if slices.Contains(c.Natures, "theme") {
		return errors.New(`nature "theme" would read as a theme document: every id theme:<subject> declares a theme`)
	}
	for _, d := range c.Dated {
		if !slices.Contains(c.Natures, d) {
			return fmt.Errorf("dated nature %q is not a nature", d)
		}
	}
	if c.Near < 0 || c.Near > 1 {
		return errors.New("near must be between 0 and 1")
	}
	if c.Unsorted != "" && !Name(c.Unsorted) {
		return fmt.Errorf("unsorted %q must be lower case words joined by hyphens, not a number", c.Unsorted)
	}
	if slices.Contains(c.Themes, c.UnsortedTheme()) {
		return fmt.Errorf("unsorted %q is a theme", c.UnsortedTheme())
	}
	if c.Emerge < 0 {
		return errors.New("emerge must not be negative")
	}
	return nil
}

// Pyramid names the collection of a brain's syntheses and the metadata key
// under which a synthesis lists the ids of the documents it cites.
type Pyramid struct {
	Collection string `yaml:"collection"`
	Sources    string `yaml:"sources"`
}

// SourcesKey is the metadata key of the cited documents, "sources" when the
// file says nothing.
func (p *Pyramid) SourcesKey() string {
	if p.Sources == "" {
		return "sources"
	}
	return p.Sources
}

// Collections are the collections a key of the brain is confined to: the
// brain's, then its pyramid's. A whole-server brain confines nothing.
func (b Brain) Collections() []string {
	if b.Collection == "" {
		return nil
	}
	out := []string{b.Collection}
	if b.Pyramid != nil {
		out = append(out, b.Pyramid.Collection)
	}
	return out
}

// Weight is the rank weight of the brain, 1 when the file says nothing.
func (b Brain) Weight() float64 {
	if b.RankWeight == nil {
		return 1
	}
	return *b.RankWeight
}

// members lists every member of the brain's three lists.
func (b Brain) members() []string {
	out := append([]string{}, b.Readers...)
	out = append(out, b.Writers...)
	return append(out, b.Curators...)
}

// WholeServer reports whether the brain is its server's only brain.
func (b Brain) WholeServer() bool { return b.Collection == "" }

// Identity names the OpenID Connect issuer the gateway trusts for
// POST /v1/login: an id_token of this issuer, for this audience, gives the
// login from Claim ("email" by default), with the domain stripped when
// StripDomain is set.
type Identity struct {
	Issuer      string `yaml:"issuer"`
	Audience    string `yaml:"audience"`
	Claim       string `yaml:"claim"`
	StripDomain bool   `yaml:"strip_domain"`
	// Domain is the domain strip_domain removes; strip_domain needs it.
	Domain string `yaml:"domain"`
	// AllowUnverifiedEmail accepts a login from an email claim without
	// email_verified (a provider that never sends it).
	AllowUnverifiedEmail bool `yaml:"allow_unverified_email"`
	// ClientID is the client the provider knows the users' tools by
	// (th-gateway login, the extension); GET /v1/identity hands it out.
	ClientID string `yaml:"client_id"`
}

// Rights is the parsed, validated file.
type Rights struct {
	Brains map[string]Brain    `yaml:"brains"`
	Groups map[string][]string `yaml:"groups"`
	// Identity is optional: without it, /v1/login answers 404.
	Identity *Identity `yaml:"identity"`
	// Audit is optional: without it, the audit keeps every line.
	Audit *AuditPolicy `yaml:"audit"`
	// PersonalKeys is the file of the personal keys, the one key a user
	// presents on /mcp. Optional: without it, the gateway knows the caller
	// by a key of one of the brains only.
	PersonalKeys string `yaml:"personal_keys"`
	// LastUse is the file where the gateway keeps the day of each user's
	// last call, on the gateway and on each brain. Optional: without it,
	// nothing is kept.
	LastUse string `yaml:"last_use"`
	// Anonymous is the login a call to /mcp that shows no key is served as,
	// with that login's rights and keys. Optional: without it, such a call
	// is refused. The login reads at least one brain and writes none.
	Anonymous string `yaml:"anonymous"`
}

// AuditPolicy says how long the audit file keeps its lines.
type AuditPolicy struct {
	RetentionDays int `yaml:"retention_days"`
}

// RetentionDays is how many days the audit keeps a line; 0 keeps every line.
func (r *Rights) RetentionDays() int {
	if r.Audit == nil {
		return 0
	}
	return r.Audit.RetentionDays
}

// Grant is one brain a user may reach, with the access level.
type Grant struct {
	Brain  string
	Access Access
}

// Load reads and validates a rights file.
func Load(path string) (*Rights, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read rights file: %w", err)
	}
	return Parse(data)
}

// Parse validates the file's contents. Unknown fields are an error rather
// than ignored: a misspelled "writers" would otherwise load as a brain nobody
// may write to, and a misspelled "readers" as one nobody may read.
func Parse(data []byte) (*Rights, error) {
	var r Rights
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("parse rights file: %w", err)
	}
	if len(r.Brains) == 0 {
		return nil, errors.New("parse rights file: no brains declared")
	}
	for name, b := range r.Brains {
		for field, value := range map[string]string{"addr": b.Addr, "keys_file": b.KeysFile} {
			if strings.TrimSpace(value) == "" {
				return nil, fmt.Errorf("parse rights file: brain %q has no %s", name, field)
			}
		}
		for _, m := range b.members() {
			if err := r.checkMember(m); err != nil {
				return nil, fmt.Errorf("parse rights file: brain %q: %w", name, err)
			}
		}
		if b.Weight() <= 0 {
			return nil, fmt.Errorf("parse rights file: brain %q: weight must be positive", name)
		}
		if p := b.Pyramid; p != nil && strings.TrimSpace(p.Collection) == "" {
			return nil, fmt.Errorf("parse rights file: brain %q: the pyramid needs a collection", name)
		}
		if b.ExcerptWords < 0 {
			return nil, fmt.Errorf("parse rights file: brain %q: excerpt_words must not be negative", name)
		}
		if c := b.Convention; c != nil {
			if err := c.check(); err != nil {
				return nil, fmt.Errorf("parse rights file: brain %q: %w", name, err)
			}
		}
		if b.Attribution != nil {
			if err := b.Attribution.check(); err != nil {
				return nil, fmt.Errorf("parse rights file: brain %q: %w", name, err)
			}
		}
		if p := b.Pyramid; p != nil && p.Collection == b.Collection {
			return nil, fmt.Errorf("parse rights file: brain %q: the pyramid's collection must differ from the brain's", name)
		}
	}
	if r.Identity != nil && (strings.TrimSpace(r.Identity.Issuer) == "" || strings.TrimSpace(r.Identity.Audience) == "") {
		return nil, errors.New("identity needs issuer and audience")
	}
	if r.Identity != nil && r.Identity.StripDomain && strings.TrimSpace(r.Identity.Domain) == "" {
		return nil, errors.New("identity: strip_domain needs domain, the one domain whose logins lose it")
	}
	if r.Identity != nil {
		if d := strings.TrimSpace(r.Identity.Domain); strings.ContainsAny(d, "@ ") || strings.HasSuffix(d, ".") || strings.HasPrefix(d, ".") {
			return nil, fmt.Errorf("identity: domain %q is a bare domain, as acme.example", d)
		}
	}
	if r.RetentionDays() < 0 {
		return nil, errors.New("parse rights file: audit retention_days must not be negative")
	}
	if err := r.checkFiles(); err != nil {
		return nil, fmt.Errorf("parse rights file: %w", err)
	}
	if err := r.checkAnonymous(); err != nil {
		return nil, fmt.Errorf("parse rights file: %w", err)
	}
	return &r, nil
}

// checkAnonymous refuses an anonymous login that reads no brain, or that
// may write one: a call that shows no key never writes, curates or reviews.
func (r *Rights) checkAnonymous() error {
	if r.Anonymous == "" {
		return nil
	}
	grants := r.BrainsOf(r.Anonymous)
	if len(grants) == 0 {
		return fmt.Errorf("anonymous: %q reads no brain", r.Anonymous)
	}
	for _, g := range grants {
		if g.Access.AllowsWrite() {
			return fmt.Errorf("anonymous: %q may write %s; the login served without a key reads only", r.Anonymous, g.Brain)
		}
	}
	return nil
}

// checkFiles refuses rights that name one path for two kinds of files: the
// personal keys, the last use, and the key file of an engine. Each is
// rewritten whole by its owner, so a shared path would lose the other's
// contents without a word.
func (r *Rights) checkFiles() error {
	same := func(a, b string) bool { return a != "" && b != "" && filepath.Clean(a) == filepath.Clean(b) }
	if same(r.PersonalKeys, r.LastUse) {
		return errors.New("personal_keys and last_use name the same file")
	}
	names := make([]string, 0, len(r.Brains))
	for name := range r.Brains {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for field, path := range map[string]string{"personal_keys": r.PersonalKeys, "last_use": r.LastUse} {
			if same(path, r.Brains[name].KeysFile) {
				return fmt.Errorf("%s and the keys_file of %s name the same file", field, name)
			}
		}
	}
	return nil
}

func (r *Rights) checkMember(m string) error {
	kind, name, ok := strings.Cut(m, ":")
	if !ok || name == "" {
		return fmt.Errorf("member %q must be group:<name> or user:<login>", m)
	}
	switch kind {
	case "user":
		return nil
	case "group":
		if _, declared := r.Groups[name]; !declared {
			return fmt.Errorf("group %q is not declared", name)
		}
		return nil
	}
	return fmt.Errorf("member %q must be group:<name> or user:<login>", m)
}

// Access says what user may do on brain. An unknown brain is an error, so a
// typo is never read as "no access".
func (r *Rights) Access(user, brain string) (Access, error) {
	b, ok := r.Brains[brain]
	if !ok {
		return None, fmt.Errorf("unknown brain %q", brain)
	}
	if r.listed(user, b.Curators) {
		return Curate, nil
	}
	if r.listed(user, b.Writers) {
		return Write, nil
	}
	if r.listed(user, b.Readers) {
		return Read, nil
	}
	return None, nil
}

func (r *Rights) listed(user string, members []string) bool {
	for _, m := range members {
		kind, name, _ := strings.Cut(m, ":")
		switch kind {
		case "user":
			if name == user {
				return true
			}
		case "group":
			for _, u := range r.Groups[name] {
				if u == user {
					return true
				}
			}
		}
	}
	return false
}

// Users lists every login the file names, through a group or directly,
// sorted and once each.
func (r *Rights) Users() []string {
	seen := map[string]bool{}
	for _, members := range r.Groups {
		for _, u := range members {
			seen[u] = true
		}
	}
	for _, b := range r.Brains {
		for _, m := range b.members() {
			if kind, name, _ := strings.Cut(m, ":"); kind == "user" {
				seen[name] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

// BrainsOf lists the brains the user may at least read, sorted by name.
func (r *Rights) BrainsOf(user string) []Grant {
	var out []Grant
	for name := range r.Brains {
		a, _ := r.Access(user, name)
		if a.AllowsRead() {
			out = append(out, Grant{Brain: name, Access: a})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Brain < out[j].Brain })
	return out
}
