package rights

import (
	"strings"
	"testing"
)

// anonymous names the login a call to /mcp without a key is served as. It
// reads at least one brain and writes none: a call that shows no key may
// never write, curate or review.
func TestAnonymousNamesAReadOnlyLogin(t *testing.T) {
	r := parse(t, sample+"anonymous: guest\n")
	if r.Anonymous != "guest" {
		t.Fatalf("anonymous %q", r.Anonymous)
	}
	if r := parse(t, sample); r.Anonymous != "" {
		t.Fatalf("without the field: %q", r.Anonymous)
	}
	for _, c := range []struct{ text, want string }{
		{sample + "anonymous: kmlead\n", `anonymous: "kmlead" may write org/reference`},
		{sample + "anonymous: lfoletti\n", `anonymous: "lfoletti" may write team/acme`},
		{sample + "anonymous: nobody\n", `anonymous: "nobody" reads no brain`},
		{strings.Replace(sample, "readers: [group:acme, user:guest]", "readers: [group:acme, user:guest]\n    curators: [user:guest]", 1) + "anonymous: guest\n", `anonymous: "guest" may write team/acme`},
	} {
		_, err := Parse([]byte(c.text))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("got %v, want %q", err, c.want)
		}
	}
}
