package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"time"

	"github.com/lfoletti/thalamus/gateway/keys"
	"github.com/lfoletti/thalamus/gateway/lastuse"
	"github.com/lfoletti/thalamus/gateway/rights"
)

// keyPersonal issues, renews or revokes the personal key of a user. Issue
// and renew print the secret alone on stdout, the only time it is known. A
// personal key gives no right, so it goes only to a user the rights name on
// a brain; revoking needs no right.
func keyPersonal(r *rights.Rights, verb, user string, out io.Writer) error {
	if r.PersonalKeys == "" {
		return errors.New("the rights file declares no personal_keys: no personal key in this gateway")
	}
	if verb == "revoke" {
		if err := keys.RevokePersonal(r.PersonalKeys, user); err != nil {
			return err
		}
		fmt.Fprintf(out, "revoked the personal key of %s\n", user)
		return nil
	}
	if user == r.Anonymous {
		return fmt.Errorf("%s is the anonymous login: no personal key issued", user)
	}
	if len(r.BrainsOf(user)) == 0 {
		return fmt.Errorf("%s has access to no brain: no personal key issued", user)
	}
	issue := keys.IssuePersonal
	if verb == "renew" {
		issue = keys.RenewPersonal
	}
	secret, err := issue(r.PersonalKeys, user, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintln(out, secret)
	return nil
}

// stalePersonal lists the holders of a personal key the rights name on no
// brain any more.
func stalePersonal(r *rights.Rights) ([]string, error) {
	if r.PersonalKeys == "" {
		return nil, nil
	}
	held, err := keys.ListPersonal(r.PersonalKeys)
	if err != nil {
		return nil, err
	}
	var gone []string
	for _, k := range held {
		if len(r.BrainsOf(k.User)) == 0 {
			gone = append(gone, k.User)
		}
	}
	return gone, nil
}

type stateBrain struct {
	Brain      string `json:"brain"`
	Access     string `json:"access"`
	Key        bool   `json:"key"`
	LastAccess string `json:"last_access,omitempty"`
}

type stateUser struct {
	User              string       `json:"user"`
	PersonalKeyIssued string       `json:"personal_key_issued,omitempty"`
	LastUse           string       `json:"last_use,omitempty"`
	Brains            []stateBrain `json:"brains"`
}

// keyState prints, as JSON, what the page of the keys shows: per user, the
// date of the personal key, the day of the last use, and per brain the
// access, whether the engine holds a key, and the day of the last access.
// It holds no secret and no hash.
func keyState(r *rights.Rights, out io.Writer) error {
	var personal []keys.Personal
	if r.PersonalKeys != "" {
		var err error
		if personal, err = keys.ListPersonal(r.PersonalKeys); err != nil {
			return err
		}
	}
	last, err := lastuse.Read(r.LastUse)
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for _, name := range sortedBrains(r) {
		held, _, err := keys.List(r.Brains[name].KeysFile)
		if err != nil {
			return err
		}
		for _, h := range held {
			has[h.ID] = true
		}
	}
	issued := map[string]string{}
	users := r.Users()
	for _, k := range personal {
		issued[k.User] = k.Issued.UTC().Format(time.RFC3339)
		users = append(users, k.User)
	}
	sort.Strings(users)
	state := struct {
		Users []stateUser `json:"users"`
	}{Users: []stateUser{}}
	for _, user := range slices.Compact(users) {
		u := stateUser{User: user, PersonalKeyIssued: issued[user], LastUse: last[user].Gateway, Brains: []stateBrain{}}
		for _, g := range r.BrainsOf(user) {
			u.Brains = append(u.Brains, stateBrain{Brain: g.Brain, Access: g.Access.String(), Key: has[keys.ID(user, g.Brain)], LastAccess: last[user].Brains[g.Brain]})
		}
		state.Users = append(state.Users, u)
	}
	data, _ := json.MarshalIndent(state, "", " ")
	fmt.Fprintln(out, string(data))
	return nil
}
