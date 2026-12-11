package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/paulochang/jira-cli/internal/client"
)

// userRef is a resolved Jira Cloud user.
type userRef struct {
	AccountID   string
	DisplayName string
	Email       string
}

// String is "displayName <email> accountId" without the parts that are empty
// (Atlassian hides emails behind privacy settings).
func (u userRef) String() string {
	parts := []string{}
	if u.DisplayName != "" {
		parts = append(parts, u.DisplayName)
	}
	if u.Email != "" {
		parts = append(parts, "<"+u.Email+">")
	}
	parts = append(parts, u.AccountID)
	return strings.Join(parts, " ")
}

func userOf(m map[string]any) userRef {
	return userRef{AccountID: str(m, "accountId"), DisplayName: str(m, "displayName"), Email: str(m, "emailAddress")}
}

// hexIDRe is the older 24-hex-digit accountId form (newer ones contain a colon).
var hexIDRe = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)

func looksLikeAccountID(s string) bool {
	return strings.Contains(s, ":") || hexIDRe.MatchString(s)
}

// userScope says where a user will be used, which selects the search endpoint:
// with an issue or project, only users assignable there are considered.
type userScope struct {
	IssueKey, Project string
	// Write is set when the user is about to be stored (assign, create): a
	// name must then match exactly, never by being the only fuzzy candidate.
	Write bool
}

func (s userScope) assignable() bool { return s.IssueKey != "" || s.Project != "" }

// resolveUser turns a user flag value into an accountId:
//
//	me                       the current user
//	an accountId             a colon, or 24 hex digits: looked up, not searched
//	an email                 user search, exact email match
//	anything else            user search by name; the candidates whose
//	                         displayName equals it (case-insensitive), else, for
//	                         reads only (not scope.Write), the only candidate
//
// Writes consider only active users. Reads match the active ones first and
// fall back to inactive users only when no active one matches. Zero or
// several matches are an error that lists every candidate as
// "displayName <email> accountId".
func resolveUser(cl *client.Client, spec string, scope userScope) (userRef, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return userRef{}, usageError("empty user")
	}
	switch {
	case strings.EqualFold(spec, "me"):
		me, err := cl.Myself()
		if err != nil {
			return userRef{}, err
		}
		return userOf(me), nil
	case looksLikeAccountID(spec):
		u, err := cl.UserByAccountID(spec)
		if err != nil {
			// Jira accepts a raw accountId even when the user can't be read
			// (privacy settings, missing scope): go on without a display name.
			var ce *client.Error
			if errors.As(err, &ce) && (ce.Status == 404 || ce.Status == 403) {
				return userRef{AccountID: spec}, nil
			}
			return userRef{}, fmt.Errorf("user %q: %w", spec, err)
		}
		if u := userOf(u); u.AccountID != "" {
			return u, nil
		}
		return userRef{AccountID: spec}, nil
	}
	var found []map[string]any
	var err error
	if scope.assignable() {
		found, err = cl.AssignableUsers(scope.IssueKey, scope.Project, spec)
	} else {
		found, err = cl.SearchUsers(spec)
	}
	if err != nil {
		return userRef{}, err
	}
	var active, all []userRef
	for _, m := range found {
		u := userOf(m)
		if u.AccountID == "" {
			continue
		}
		all = append(all, u)
		if a, ok := m["active"].(bool); !ok || a {
			active = append(active, u)
		}
	}
	// Writes only ever consider active users (Jira refuses inactive ones as
	// assignees); reads try the active ones first, then everyone.
	cands := active
	match := matchUsers(cands, spec, scope.Write)
	if len(match) == 0 && !scope.Write && len(all) > len(active) {
		cands = all
		match = matchUsers(cands, spec, false)
	}
	switch len(match) {
	case 1:
		return match[0], nil
	case 0:
		if len(cands) == 0 {
			return userRef{}, fmt.Errorf("no user matches %q", spec)
		}
		return userRef{}, fmt.Errorf("no exact match for %q; candidates: %s", spec, listUsers(cands))
	}
	return userRef{}, fmt.Errorf("user %q is ambiguous; candidates: %s", spec, listUsers(match))
}

// matchUsers picks the candidates equal to spec: by email when spec has an
// "@", else by displayName, else (not for writes) the only candidate.
func matchUsers(cands []userRef, spec string, write bool) []userRef {
	var match []userRef
	if strings.Contains(spec, "@") {
		for _, u := range cands {
			if strings.EqualFold(u.Email, spec) {
				match = append(match, u)
			}
		}
		return match
	}
	for _, u := range cands {
		if strings.EqualFold(u.DisplayName, spec) {
			match = append(match, u)
		}
	}
	if len(match) == 0 && len(cands) == 1 && !write {
		match = cands
	}
	return match
}

func listUsers(us []userRef) string {
	const max = 10
	parts := make([]string, 0, max+1)
	for i, u := range us {
		if i == max {
			parts = append(parts, fmt.Sprintf("... and %d more", len(us)-max))
			break
		}
		parts = append(parts, u.String())
	}
	return strings.Join(parts, "; ")
}
