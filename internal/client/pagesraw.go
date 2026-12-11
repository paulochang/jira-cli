package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// MaxRawPages is the most pages PagesRaw fetches before it fails.
const MaxRawPages = 100

// itemKeys are the envelope keys tried first, in order, for the item array.
var itemKeys = []string{"values", "issues", "comments", "worklogs"}

// RawPaged is the result of PagesRaw.
type RawPaged struct {
	// Body is the merged first page (item key holding every item, isLast true,
	// nextPageToken, startAt and maxResults removed), or the response as it
	// came when it is not a paged list. Numbers are json.Number.
	Body any
	// Paged is false for a bare array or an object without a list to merge.
	Paged bool
	Key   string // the item key, when Paged
	Items int    // items in Body, when Paged
	Total int    // the envelope's total, or -1 when it has none
	More  bool   // items exist beyond those in Body (the limit cut them off)
}

// ItemKey returns the key of the array that holds an envelope's items: the
// first of values, issues, comments and worklogs holding an array, else the
// only top-level key holding an array, else "".
func ItemKey(m map[string]any) string {
	for _, k := range itemKeys {
		if _, ok := m[k].([]any); ok {
			return k
		}
	}
	key := ""
	for k, v := range m {
		if _, ok := v.([]any); ok {
			if key != "" {
				return ""
			}
			key = k
		}
	}
	return key
}

// PagesRaw GETs path and follows the paging of a list envelope (isLast,
// total or nextPageToken), at most limit items (0 = all) and MaxRawPages
// pages. The next page comes from the token or startAt arithmetic only: no
// URL in the body (self, nextPage) is ever requested.
func (c *Client) PagesRaw(path string, query url.Values, limit int) (*RawPaged, error) {
	q := url.Values{}
	for k, v := range query {
		q[k] = append([]string(nil), v...)
	}
	var first map[string]any
	var key string
	var items []any
	more := false
	total := -1
	for page := 1; ; page++ {
		var raw json.RawMessage
		if err := c.Do("GET", path, q, nil, &raw); err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		m, ok := v.(map[string]any)
		if !ok { // a bare array or scalar: nothing to page
			return &RawPaged{Body: v, Total: -1}, nil
		}
		if first == nil {
			first = m
			if key = ItemKey(m); key == "" {
				return &RawPaged{Body: m, Total: -1}, nil
			}
			total = IntOf(m["total"], -1)
		}
		page1, _ := m[key].([]any)
		items = append(items, page1...)
		last, hasLast := m["isLast"].(bool)
		token, _ := m["nextPageToken"].(string)
		start := IntOf(m["startAt"], IntOf(q.Get("startAt"), 0))
		next := token != "" || (hasLast && !last) ||
			(!hasLast && m["total"] != nil && start+len(page1) < IntOf(m["total"], 0))
		if limit > 0 && len(items) >= limit {
			more = len(items) > limit || next
			items = items[:limit]
			break
		}
		if !next || len(page1) == 0 {
			break
		}
		if page == MaxRawPages {
			return nil, fmt.Errorf("more than %d pages; narrow the query or pass --limit", MaxRawPages)
		}
		if token != "" {
			q.Set("nextPageToken", token)
		} else {
			q.Set("startAt", strconv.Itoa(start+len(page1)))
		}
	}
	first[key] = items
	first["isLast"] = true
	for _, k := range []string{"nextPageToken", "startAt", "maxResults"} {
		delete(first, k)
	}
	return &RawPaged{Body: first, Paged: true, Key: key, Items: len(items), Total: total, More: more}, nil
}

// IntOf reads a JSON number (json.Number or a string of digits) as an int.
func IntOf(v any, def int) int {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(n); err == nil {
			return i
		}
	}
	return def
}
