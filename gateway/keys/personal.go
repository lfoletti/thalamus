package keys

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// A personal key is the one key a user presents to the gateway, on /mcp. It
// is the gateway's own: no engine knows it, and the gateway calls each brain
// with the key it holds for the user there (SecretOf). Withdrawing a brain
// from a user therefore leaves the personal key alone, and renewing or
// revoking the personal key is one write in one file.

// PersonalPrefix starts every personal secret, so a key says what it is.
const PersonalPrefix = "thp_"

// ErrUnknownKey is a secret no key file holds.
var ErrUnknownKey = errors.New("unknown key")

// Personal is one personal key as the file holds it: the holder, the hash
// of the secret, and the time of the issue. The secret is not kept.
type Personal struct {
	User   string    `json:"user"`
	Hash   string    `json:"hash"`
	Issued time.Time `json:"issued"`
}

type personalFile struct {
	Keys []Personal `json:"keys"`
}

func readPersonal(path string) (*personalFile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &personalFile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var f personalFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &f, nil
}

func writePersonal(path string, f *personalFile) error {
	sort.Slice(f.Keys, func(i, j int) bool { return f.Keys[i].User < f.Keys[j].User })
	data, _ := json.MarshalIndent(f, "", " ")
	return replace(path, data)
}

func hashOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func newPersonal(user string, now time.Time) (Personal, string) {
	secret := PersonalPrefix + rand.Text() + rand.Text()
	return Personal{User: user, Hash: hashOf(secret), Issued: now.UTC()}, secret
}

// IssuePersonal writes a personal key for user and returns its secret, the
// only time it is known. A user holds one personal key: renew it or revoke
// it first.
func IssuePersonal(path, user string, now time.Time) (string, error) {
	if user == "" || strings.ContainsAny(user, " \t\r\n:/") {
		return "", fmt.Errorf("%q is not a login: no personal key issued", user)
	}
	f, err := readPersonal(path)
	if err != nil {
		return "", err
	}
	for _, k := range f.Keys {
		if k.User == user {
			return "", fmt.Errorf("a personal key is already issued to %s: renew it or revoke it first", user)
		}
	}
	k, secret := newPersonal(user, now)
	f.Keys = append(f.Keys, k)
	if err := writePersonal(path, f); err != nil {
		return "", err
	}
	return secret, nil
}

// RenewPersonal replaces the user's personal key in one write and returns
// the new secret: the old one stops as the new one starts.
func RenewPersonal(path, user string, now time.Time) (string, error) {
	f, err := readPersonal(path)
	if err != nil {
		return "", err
	}
	for i, k := range f.Keys {
		if k.User != user {
			continue
		}
		fresh, secret := newPersonal(user, now)
		f.Keys[i] = fresh
		if err := writePersonal(path, f); err != nil {
			return "", err
		}
		return secret, nil
	}
	return "", fmt.Errorf("no personal key issued to %s", user)
}

// RevokePersonal removes the user's personal key.
func RevokePersonal(path, user string) error {
	f, err := readPersonal(path)
	if err != nil {
		return err
	}
	kept := f.Keys[:0:0]
	for _, k := range f.Keys {
		if k.User != user {
			kept = append(kept, k)
		}
	}
	if len(kept) == len(f.Keys) {
		return fmt.Errorf("no personal key issued to %s", user)
	}
	f.Keys = kept
	return writePersonal(path, f)
}

// ListPersonal reads the personal keys of a file, sorted by user. A missing
// file is an empty list.
func ListPersonal(path string) ([]Personal, error) {
	f, err := readPersonal(path)
	if err != nil {
		return nil, err
	}
	sort.Slice(f.Keys, func(i, j int) bool { return f.Keys[i].User < f.Keys[j].User })
	return f.Keys, nil
}

// PersonalHolder maps a secret presented to the gateway back to its user.
// A secret the file does not hold is ErrUnknownKey; a file that cannot be
// read is an error of its own.
func PersonalHolder(path, secret string) (string, error) {
	if !strings.HasPrefix(secret, PersonalPrefix) {
		return "", ErrUnknownKey
	}
	f, err := readPersonal(path)
	if err != nil {
		return "", err
	}
	hash := hashOf(secret)
	user := ""
	for _, k := range f.Keys {
		// Every key is compared, in constant time: the answer's delay says
		// nothing of the file.
		if subtle.ConstantTimeCompare([]byte(k.Hash), []byte(hash)) == 1 {
			user = k.User
		}
	}
	if user == "" {
		return "", ErrUnknownKey
	}
	return user, nil
}
