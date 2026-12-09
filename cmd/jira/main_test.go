package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPrune(t *testing.T) {
	in := `{"self":"u","key":"K-1","fields":{"summary":"s","assignee":null,"labels":[],
	"status":{"self":"u","name":"Open","statusCategory":{"id":1},"iconUrl":"i","description":""},
	"reporter":{"name":"r","avatarUrls":{"48x48":"x"}}},"expand":"a"}`
	var v any
	if err := json.Unmarshal([]byte(in), &v); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(prune(v))
	want := `{"fields":{"reporter":{"name":"r"},"status":{"name":"Open"},"summary":"s"},"key":"K-1"}`
	if string(got) != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	if prune(map[string]any{"self": "x"}) != nil {
		t.Fatal("fully pruned map should become nil")
	}
}

func TestDate(t *testing.T) {
	cases := map[string]string{
		"2026-10-14T16:17:46.706+0200": "2026-10-14",
		"2026-10-14":                   "2026-10-14",
		"Open":                         "Open",
		"":                             "",
	}
	for in, want := range cases {
		if got := date(in); got != want {
			t.Errorf("date(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCompactWiki(t *testing.T) {
	in := "{panel:title=Bug Description|borderStyle=dashed|bgColor=#fff}\r\nHello,  \n\n\n\nBody\n{panel}\n\n\n{panel:Plain}\nx\n{panel}\n"
	want := "{panel:Bug Description}\nHello,\n\nBody\n{panel}\n\n{panel:Plain}\nx\n{panel}"
	if got := compactWiki(in); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestSplitFields(t *testing.T) {
	got := splitFields(" summary, status ,,customfield_1 ")
	want := []string{"summary", "status", "customfield_1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if splitFields("") != nil {
		t.Fatal("empty input should give nil")
	}
}

func TestFlat(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, ""},
		{" hi ", "hi"},
		{float64(9170004), "9170004"},
		{map[string]any{"name": "Open", "id": "1"}, "Open"},
		{map[string]any{"displayName": "Alice", "name": "alice.example"}, "Alice"}, // not user-shaped
		{map[string]any{"displayName": "Alice", "accountId": "557058:p", "emailAddress": "p@x"}, "Alice"},
		{map[string]any{"displayName": "Alice", "accountId": "557058:p"}, "Alice"},
		{[]any{map[string]any{"name": "9.8.0"}, map[string]any{"name": "9.9.0"}, nil}, "9.8.0,9.9.0"},
		{[]any{}, ""},
		{map[string]any{"x": 1.0}, `{"x":1}`},
		{true, "true"},
	}
	for _, c := range cases {
		if got := flat(c.in); got != c.want {
			t.Errorf("flat(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseExtra(t *testing.T) {
	got, err := parseExtra([]string{
		`customfield_1=plain text`,
		`customfield_2={"value":"X"}`,
		`customfield_3=42`,
		`customfield_4=["a","b"]`,
		`customfield_5="quoted"`,
		`customfield_6=a=b`,
		`customfield_7=12345678901234567890`,
		`customfield_8=1 2`,
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	want := `{"customfield_1":"plain text","customfield_2":{"value":"X"},"customfield_3":42,"customfield_4":["a","b"],"customfield_5":"quoted","customfield_6":"a=b","customfield_7":12345678901234567890,"customfield_8":"1 2"}`
	if string(b) != want {
		t.Fatalf("got %s\nwant %s", b, want)
	}
	if _, err := parseExtra([]string{"novalue"}); err == nil {
		t.Fatal("expected error for missing '='")
	}
	if _, err := parseExtra([]string{"=x"}); err == nil {
		t.Fatal("expected error for empty id")
	}
	if m, err := parseExtra(nil); m != nil || err != nil {
		t.Fatal("nil input should give nil, nil")
	}
}

func TestAllowedNames(t *testing.T) {
	vals := []any{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		vals = append(vals, map[string]any{"name": n})
	}
	if got, want := allowedNames(vals), "a|b|c|d|e|f|g|h|i|j"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if allowedNames(nil) != "" {
		t.Fatal("nil should give empty string")
	}
}
