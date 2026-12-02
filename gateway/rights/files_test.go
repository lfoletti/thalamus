package rights

import (
	"strings"
	"testing"
)

const twoFiles = `
brains:
  team/acme:
    addr: 127.0.0.1:1
    keys_file: /etc/th/keys.json
    readers: [user:anne]
  team/other:
    addr: 127.0.0.1:1
    keys_file: /etc/th/keys.json
    readers: [user:anne]
`

// The personal keys, the last use and the key files of the engines are
// three kinds of files: one written over another would lose keys without a
// word, so the rights that name one path for two of them are refused.
func TestTheFilesOfTheGatewayAreDistinct(t *testing.T) {
	r, err := Parse([]byte(twoFiles + "personal_keys: /etc/th/personal.json\nlast_use: /etc/th/last.json\n"))
	if err != nil || r.PersonalKeys != "/etc/th/personal.json" || r.LastUse != "/etc/th/last.json" {
		t.Fatalf("distinct files: %+v, %v", r, err)
	}
	// Two brains of one server share a key file: that stays allowed.
	if _, err := Parse([]byte(twoFiles)); err != nil {
		t.Fatalf("neither declared: %v", err)
	}
	for _, c := range []struct{ tail, want string }{
		{"personal_keys: /etc/th/x.json\nlast_use: /etc/th/x.json\n", "personal_keys and last_use"},
		{"personal_keys: /etc/th/sub/../x.json\nlast_use: /etc/th/x.json\n", "personal_keys and last_use"},
		{"personal_keys: /etc/th/x.json\nlast_use: /etc/th/./x.json\n", "personal_keys and last_use"},
		{"personal_keys: /etc/th/keys.json\n", "personal_keys and the keys_file of team/acme"},
		{"last_use: /etc/th/./keys.json\n", "last_use and the keys_file of team/acme"},
	} {
		if _, err := Parse([]byte(twoFiles + c.tail)); err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "same file") {
			t.Fatalf("%q: %v", c.tail, err)
		}
	}
}
