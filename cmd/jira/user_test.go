package main

// Tests for the user resolver (resolveUser), against the Cloud user fixtures.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

// resolverFixture serves list as the answer to user/search and
// user/assignable/search, myself and user?accountId=, and records the calls.
func resolverClient(t *testing.T, list []any) (*client.Client, *[]call) {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, call{Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery})
		switch r.URL.Path {
		case "/rest/api/2/myself":
			json.NewEncoder(w).Encode(fixture(t, "myself"))
		case "/rest/api/2/user":
			if strings.Contains(r.URL.Query().Get("accountId"), "gone") {
				w.WriteHeader(404)
				w.Write([]byte(`{"errorMessages":["User not found"],"errors":{}}`))
				return
			}
			json.NewEncoder(w).Encode(fixture(t, "user_other"))
		default:
			json.NewEncoder(w).Encode(list)
		}
	}))
	t.Cleanup(srv.Close)
	cl, err := client.New(&config.Config{URL: srv.URL, APIURL: srv.URL, Email: "e@example.com", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	return cl, &calls
}

func user(id, name, email string, active bool) map[string]any {
	m := map[string]any{"accountId": "557058:" + id, "displayName": name, "active": active, "accountType": "atlassian"}
	if email != "" {
		m["emailAddress"] = email
	}
	return m
}

func TestResolveUserMe(t *testing.T) {
	cl, calls := resolverClient(t, nil)
	for _, spec := range []string{"me", "ME"} {
		u, err := resolveUser(cl, spec, userScope{})
		if err != nil || u.AccountID != acct1 || u.DisplayName != "User 1" {
			t.Fatalf("%s: %+v %v", spec, u, err)
		}
	}
	if len(*calls) != 2 || (*calls)[0].Path != "/rest/api/2/myself" {
		t.Errorf("calls = %+v", *calls)
	}
}

func TestResolveUserAccountIDIsLookedUpNotSearched(t *testing.T) {
	for _, id := range []string{acct3, "5f0000000000000000000001", "712020:abc"} {
		cl, calls := resolverClient(t, nil)
		u, err := resolveUser(cl, id, userScope{IssueKey: "K-1"})
		if err != nil || u.AccountID != acct3 { // the fake always answers with user 3
			t.Fatalf("%s: %+v %v", id, u, err)
		}
		if len(*calls) != 1 || (*calls)[0].Path != "/rest/api/2/user" || !strings.Contains((*calls)[0].RawQuery, "accountId=") {
			t.Errorf("%s: calls = %+v", id, *calls)
		}
	}
}

func TestResolveUserUnreadableAccountIDFallsBack(t *testing.T) {
	cl, _ := resolverClient(t, nil)
	u, err := resolveUser(cl, "557058:gone", userScope{Write: true})
	if err != nil || u.AccountID != "557058:gone" || u.DisplayName != "" {
		t.Fatalf("%+v %v", u, err)
	}
}

func TestResolveUserWriteNeedsExactName(t *testing.T) {
	cl, _ := resolverClient(t, []any{user("9", "Maria Garcia", "", true)})
	_, err := resolveUser(cl, "garcia", userScope{Project: "ACM", Write: true})
	if err == nil || !strings.Contains(err.Error(), `no exact match for "garcia"; candidates: Maria Garcia 557058:9`) {
		t.Fatalf("err = %v", err)
	}
	if u, err := resolveUser(cl, "maria garcia", userScope{Project: "ACM", Write: true}); err != nil || u.AccountID != "557058:9" {
		t.Fatalf("exact: %+v %v", u, err)
	}
	// reads keep the single-candidate rule
	if u, err := resolveUser(cl, "garcia", userScope{}); err != nil || u.AccountID != "557058:9" {
		t.Fatalf("read: %+v %v", u, err)
	}
}

func TestResolveUserEmailExactMatch(t *testing.T) {
	list := []any{user("1", "Ann", "ann@example.com", true), user("2", "Ann B", "ann@example.com.au", true)}
	cl, calls := resolverClient(t, list)
	u, err := resolveUser(cl, "Ann@Example.com", userScope{})
	if err != nil || u.AccountID != "557058:1" {
		t.Fatalf("%+v %v", u, err)
	}
	if q, _ := url.ParseQuery((*calls)[0].RawQuery); (*calls)[0].Path != "/rest/api/2/user/search" || q.Get("query") != "Ann@Example.com" {
		t.Errorf("calls = %+v", *calls)
	}
	// a hidden email can never match, even with a single candidate
	cl, _ = resolverClient(t, []any{user("3", "Hidden", "", true)})
	if _, err := resolveUser(cl, "hidden@example.com", userScope{}); err == nil || !strings.Contains(err.Error(), "no exact match") ||
		!strings.Contains(err.Error(), "Hidden 557058:3") {
		t.Errorf("err = %v", err)
	}
}

func TestResolveUserNameRules(t *testing.T) {
	list := []any{user("1", "User 1", "u1@example.com", true), user("15", "User 15", "u15@example.com", true), user("17", "User 17", "", true)}
	cl, _ := resolverClient(t, list)
	// an exact displayName wins over the substring matches, case-insensitively
	if u, err := resolveUser(cl, "user 1", userScope{}); err != nil || u.AccountID != "557058:1" {
		t.Fatalf("exact: %+v %v", u, err)
	}
	// no exact match and several candidates: ambiguous, every candidate listed, no email when hidden
	_, err := resolveUser(cl, "User", userScope{})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"User 1 <u1@example.com> 557058:1", "User 15 <u15@example.com> 557058:15", "User 17 557058:17"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, lacks %q", err, want)
		}
	}
	// a single non-exact candidate is accepted
	cl, _ = resolverClient(t, []any{user("9", "Maria Garcia", "", true)})
	if u, err := resolveUser(cl, "garcia", userScope{}); err != nil || u.AccountID != "557058:9" {
		t.Fatalf("single: %+v %v", u, err)
	}
	// two users with the same displayName are ambiguous even though both are exact
	cl, _ = resolverClient(t, []any{user("4", "Sam", "a@x", true), user("5", "Sam", "b@x", true)})
	if _, err := resolveUser(cl, "sam", userScope{}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("duplicate names: err = %v", err)
	}
	// no candidates
	cl, _ = resolverClient(t, []any{})
	if _, err := resolveUser(cl, "nobody", userScope{}); err == nil || err.Error() != `no user matches "nobody"` {
		t.Errorf("none: err = %v", err)
	}
}

func TestResolveUserInactive(t *testing.T) {
	cl, _ := resolverClient(t, []any{user("1", "Old Timer", "o@x", false), user("2", "Old Timer", "o2@x", true)})
	if u, err := resolveUser(cl, "Old Timer", userScope{}); err != nil || u.AccountID != "557058:2" {
		t.Fatalf("%+v %v", u, err)
	}
	// writes never take an inactive user
	cl, _ = resolverClient(t, []any{user("1", "Gone", "g@x", false)})
	if _, err := resolveUser(cl, "Gone", userScope{Write: true}); err == nil || !strings.Contains(err.Error(), "no user matches") {
		t.Fatalf("a write must not resolve an inactive user: %v", err)
	}
	// reads fall back to inactive users when no active one matches
	if u, err := resolveUser(cl, "Gone", userScope{}); err != nil || u.AccountID != "557058:1" {
		t.Fatalf("read fallback: %+v %v", u, err)
	}
	cl, _ = resolverClient(t, []any{user("1", "Gone", "g@x", false)})
	if u, err := resolveUser(cl, "g@x", userScope{}); err != nil || u.AccountID != "557058:1" {
		t.Fatalf("read fallback by email: %+v %v", u, err)
	}
}

func TestResolveUserScopePicksTheEndpoint(t *testing.T) {
	list := []any{user("1", "Ann", "", true)}
	for _, tc := range []struct {
		scope userScope
		path  string
		key   string
		val   string
	}{
		{userScope{}, "/rest/api/2/user/search", "", ""},
		{userScope{IssueKey: "K-1"}, "/rest/api/2/user/assignable/search", "issueKey", "K-1"},
		{userScope{Project: "ACM"}, "/rest/api/2/user/assignable/search", "project", "ACM"},
	} {
		cl, calls := resolverClient(t, list)
		if _, err := resolveUser(cl, "Ann", tc.scope); err != nil {
			t.Fatal(err)
		}
		q, _ := url.ParseQuery((*calls)[0].RawQuery)
		if (*calls)[0].Path != tc.path || q.Get("query") != "Ann" || (tc.key != "" && q.Get(tc.key) != tc.val) {
			t.Errorf("%+v: call = %+v", tc.scope, (*calls)[0])
		}
	}
}

func TestLooksLikeAccountID(t *testing.T) {
	for s, want := range map[string]bool{
		"557058:00000000-0000-0000-0000-000000000001": true,
		"5f0000000000000000000001":                    true,
		"5B10AC8D82E05B22CC7D4EF5":                    true,
		"User 1":                                      false,
		"jdoe":                                        false,
		"abcdef":                                      false,
		"user1@example.com":                           false,
	} {
		if got := looksLikeAccountID(s); got != want {
			t.Errorf("looksLikeAccountID(%q) = %v", s, got)
		}
	}
}
