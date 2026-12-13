package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

const (
	changelogPage     = 100 // the most entries asked for in one request
	changelogMaxPages = 100 // a guard against a runaway walk
	changelogCut      = 80  // longest value shown in the text view
)

// clItem is one changed field of a changelog entry.
type clItem struct {
	Field      string `json:"field"`
	FieldID    string `json:"fieldId"`
	From       string `json:"from"`
	FromString string `json:"fromString"`
	To         string `json:"to"`
	ToString   string `json:"toString"`
}

// clEntry is a changelog entry, with the raw JSON it came from.
type clEntry struct {
	Created string `json:"created"`
	Author  struct {
		AccountID   string `json:"accountId"`
		DisplayName string `json:"displayName"`
	} `json:"author"`
	Items []clItem `json:"items"`
	raw   json.RawMessage
}

type clPage struct {
	Total  int               `json:"total"`
	Values []json.RawMessage `json:"values"`
}

// changelogTime parses a Jira timestamp (2026-12-10T09:15:00.000+0100).
func changelogTime(s string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02T15:04:05.000-0700", "2006-01-02T15:04:05-0700", time.RFC3339Nano} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// matches reports whether an item is one of the --field names (a field name
// or id, case-insensitive). With no names every item matches.
func (it clItem) matches(names []string) bool {
	if len(names) == 0 {
		return true
	}
	for _, n := range names {
		if strings.EqualFold(n, it.Field) || strings.EqualFold(n, it.FieldID) {
			return true
		}
	}
	return false
}

// fetchChangelog returns up to limit entries (0 = all), newest first, that
// have an item matching names and are not older than since (zero = no bound),
// and whether older matching entries exist. Jira lists a changelog oldest
// first and has no filter, so it reads total with maxResults=0 and walks back
// from the end in chunks. total is the changelog's entry count.
func fetchChangelog(cl *client.Client, key string, names []string, since time.Time, limit int) (got []clEntry, more bool, total int, err error) {
	path := "/rest/api/2/issue/" + url.PathEscape(key) + "/changelog"
	var probe clPage
	if err = cl.Do("GET", path, url.Values{"startAt": {"0"}, "maxResults": {"0"}}, nil, &probe); err != nil {
		err = client.IssueNotFound(key, err)
		return
	}
	total = probe.Total
	end := total
	// Without a filter every entry counts, so the entries beyond the limit
	// need no look. With one, the next entry that matches is looked for.
	filtered := len(names) > 0 || !since.IsZero()
	size := changelogPage
	if limit > 0 && limit < size {
		size = limit
	}
	for pages := 0; end > 0; pages++ {
		if pages == changelogMaxPages {
			return nil, false, total, fmt.Errorf("more than %d pages; narrow with --since or --field", changelogMaxPages)
		}
		if limit > 0 && len(got) >= limit && !filtered {
			return got, true, total, nil
		}
		start := max(end-size, 0)
		var pg clPage
		q := url.Values{"startAt": {strconv.Itoa(start)}, "maxResults": {strconv.Itoa(end - start)}}
		if err = cl.Do("GET", path, q, nil, &pg); err != nil {
			return nil, false, total, err
		}
		for i := len(pg.Values) - 1; i >= 0; i-- {
			var e clEntry
			if err = json.Unmarshal(pg.Values[i], &e); err != nil {
				return nil, false, total, err
			}
			e.raw = pg.Values[i]
			if !since.IsZero() {
				if t, ok := changelogTime(e.Created); ok && t.Before(since) {
					return got, more, total, nil // older than the bound: stop
				}
			}
			var items []clItem
			for _, it := range e.Items {
				if it.matches(names) {
					items = append(items, it)
				}
			}
			if len(items) == 0 {
				continue
			}
			if limit > 0 && len(got) >= limit {
				return got, true, total, nil
			}
			e.Items = items
			got = append(got, e)
		}
		end = start
		size = changelogPage
	}
	return got, false, total, nil
}

// clCut collapses whitespace and cuts a value to changelogCut characters, the
// last being "…".
func clCut(s string) string {
	s, _ = clCutN(s)
	return s
}

// clCutN is clCut that also says whether it cut.
func clCutN(s string) (string, bool) {
	return truncRunes(strings.Join(strings.Fields(s), " "), changelogCut)
}

// issueChangelog is `jira issue changelog KEY`.
func issueChangelog(args []string) error {
	fs, c := newFlags("issue changelog")
	var names multi
	fs.Var(&names, "field", "only changes of this field, by name or id, case-insensitive (repeatable)")
	limit := fs.Int("limit", 20, "max entries, newest first (default 20, 0 = all)")
	since := fs.String("since", "", "only entries from this day on, YYYY-MM-DD, in your time zone")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue changelog KEY [--field F]... [--limit N] [--since D]"); err != nil {
		return err
	}
	if *limit < 0 {
		return usageError("--limit must be >= 0")
	}
	var day time.Time
	if *since != "" {
		if day, err = time.Parse("2006-01-02", *since); err != nil {
			return usageError("--since must be YYYY-MM-DD, got " + strconv.Quote(*since))
		}
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	var bound time.Time
	if !day.IsZero() {
		me, err := cl.Myself()
		if err != nil {
			return err
		}
		bound = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, userZone(me))
	}
	got, more, total, err := fetchChangelog(cl, pos[0], names, bound, *limit)
	if err != nil {
		return err
	}
	for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 { // print oldest to newest
		got[i], got[j] = got[j], got[i]
	}
	switch {
	case c.raw:
		raws := make([]json.RawMessage, len(got))
		for i, e := range got {
			raws[i] = e.raw
		}
		err = c.printJSON(raws)
	case c.json:
		list := make([]any, len(got))
		for i, e := range got {
			items := make([]any, len(e.Items))
			for k, it := range e.Items {
				items[k] = map[string]any{"field": it.Field, "from": it.FromString, "to": it.ToString,
					"fromId": it.From, "toId": it.To}
			}
			list[i] = map[string]any{"created": e.Created, "author": e.Author.DisplayName,
				"authorId": e.Author.AccountID, "items": items}
		}
		err = c.printJSON(list)
	case len(got) == 0:
		noResults()
	default:
		cuts := 0
		cell := func(v string) string {
			s, cutIt := clCutN(v)
			if cutIt {
				cuts++
			}
			return orDash(s)
		}
		for _, e := range got {
			who := orDefault(e.Author.DisplayName, "unknown")
			for _, it := range e.Items {
				fmt.Printf("%s %s: %s %s → %s\n", date(e.Created), who, it.Field, cell(it.FromString), cell(it.ToString))
			}
		}
		noteCut(cuts)
	}
	if err != nil {
		return err
	}
	if len(names) > 0 || bound != (time.Time{}) {
		total = 0 // the changelog total says nothing about the filtered count
	}
	printMore(moreHint(len(got), total, more))
	return nil
}
