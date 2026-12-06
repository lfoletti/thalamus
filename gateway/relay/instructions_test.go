package relay

import (
	"strings"
	"testing"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/rights"
)

// A brain may say how to use it: /mcp answers initialize with the
// instructions of the brains the caller reads, each under its name, in the
// order of the brains, and with none for a caller who reads no such brain.
func TestInitializeCarriesTheInstructionsOfTheCallersBrains(t *testing.T) {
	b := startWith(t, func(y string) string {
		y = strings.Replace(y, "    collection: team-acme\n", "    collection: team-acme\n    instructions: Query team/acme first.\n", 1)
		y = strings.Replace(y, "    collection: other\n", "    collection: other\n    instructions: Other, second.\n", 1)
		return strings.Replace(y, "groups: {}", "groups: {}\nanonymous: mdupont", 1)
	})
	if got := b.keyless(t).InitializeResult().Instructions; got != "[team/acme] Query team/acme first." {
		t.Fatalf("mdupont: %q", got)
	}
	k := issue(t, b, "lfoletti", "team/acme")
	if got := b.federated(t, k).InitializeResult().Instructions; got != "[team/acme] Query team/acme first.\n\n[team/other] Other, second." {
		t.Fatalf("lfoletti: %q", got)
	}
	// The instructions follow the rights: an edited text is served at the
	// next initialize, and a brain the caller no longer reads gives none.
	acme := b.rights.Brains["team/acme"]
	acme.Instructions = "Edited."
	b.rights.Brains["team/acme"] = acme
	other := b.rights.Brains["team/other"]
	other.Writers = nil
	b.rights.Brains["team/other"] = other
	if got := b.federated(t, k).InitializeResult().Instructions; got != "[team/acme] Edited." {
		t.Fatalf("after the rights changed: %q", got)
	}
	// A text of blanks only is none.
	acme.Instructions = "  \n "
	b.rights.Brains["team/acme"] = acme
	if got := b.keyless(t).InitializeResult().Instructions; got != "" {
		t.Fatalf("blanks: %q", got)
	}
	plain := start(t)
	k2 := issue(t, plain, "lfoletti", "team/acme")
	if got := plain.federated(t, k2).InitializeResult().Instructions; got != "" {
		t.Fatalf("without instructions: %q", got)
	}
}

func issue(t *testing.T, b *bench, user, brain string) string {
	t.Helper()
	k, err := keys.Issue(b.keysFile, user, brain, map[string]string{"team/acme": "team-acme", "team/other": "other"}[brain], rights.Write)
	if err != nil {
		t.Fatal(err)
	}
	return k.Secret
}
