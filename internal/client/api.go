package client

import (
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

type Issue struct {
	Key    string         `json:"key"`
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields"`
}

// SearchResult is the combined result of all fetched pages, so Jira's per-page
// startAt/maxResults are deliberately not carried over.
type SearchResult struct {
	Total  int     `json:"total"`
	Issues []Issue `json:"issues"`
}

type Transition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	To   struct {
		Name string `json:"name"`
	} `json:"to"`
}

func (c *Client) Myself() (map[string]any, error) {
	var out map[string]any
	return out, c.Do("GET", "/rest/api/2/myself", nil, nil, &out)
}

func (c *Client) ServerInfo() (map[string]any, error) {
	var out map[string]any
	return out, c.Do("GET", "/rest/api/2/serverInfo", nil, nil, &out)
}

// MyPermissions reports which of perms the current user holds, in project
// (a key) or, with project empty, without a project context.
func (c *Client) MyPermissions(project string, perms []string) (map[string]bool, error) {
	q := url.Values{"permissions": {strings.Join(perms, ",")}}
	if project != "" {
		q.Set("projectKey", project)
	}
	var out struct {
		Permissions map[string]struct {
			HavePermission bool `json:"havePermission"`
		} `json:"permissions"`
	}
	if err := c.Do("GET", "/rest/api/2/mypermissions", q, nil, &out); err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for k, p := range out.Permissions {
		have[k] = p.HavePermission
	}
	return have, nil
}

// Search runs JQL via POST /rest/api/2/search, paginating until limit issues
// are collected (limit <= 0 means all).
func (c *Client) Search(jql string, fields []string, limit int) (*SearchResult, error) {
	const page = 100
	res := &SearchResult{Issues: []Issue{}} // [] not null in --raw
	startAt := 0
	for {
		max := page
		if limit > 0 && limit-len(res.Issues) < max {
			max = limit - len(res.Issues)
		}
		body := map[string]any{"jql": jql, "fields": fields, "startAt": startAt, "maxResults": max}
		var r SearchResult
		if err := c.Do("POST", "/rest/api/2/search", nil, body, &r); err != nil {
			return nil, err
		}
		res.Total = r.Total
		res.Issues = append(res.Issues, r.Issues...)
		startAt += len(r.Issues)
		if len(r.Issues) == 0 || startAt >= r.Total || (limit > 0 && len(res.Issues) >= limit) {
			return res, nil
		}
	}
}

// GetIssueFields fetches an issue, restricted to the given fields when non-empty.
func (c *Client) GetIssueFields(key string, fields []string) (map[string]any, error) {
	var q url.Values
	if len(fields) > 0 {
		q = url.Values{"fields": {strings.Join(fields, ",")}}
	}
	var out map[string]any
	return out, c.Do("GET", "/rest/api/2/issue/"+url.PathEscape(key), q, nil, &out)
}

type CreateParams struct {
	Project, Type, Summary, Description, Assignee string
	Labels                                        []string
	Extra                                         map[string]any // additional fields, e.g. customfield_10010
}

func (c *Client) CreateIssue(p CreateParams) (map[string]any, error) {
	fields := map[string]any{
		"project":   map[string]string{"key": p.Project},
		"issuetype": map[string]string{"name": p.Type},
		"summary":   p.Summary,
	}
	if p.Description != "" {
		fields["description"] = p.Description // wiki markup string in v2
	}
	if p.Assignee != "" {
		fields["assignee"] = map[string]string{"name": p.Assignee}
	}
	if len(p.Labels) > 0 {
		fields["labels"] = p.Labels
	}
	for k, v := range p.Extra {
		fields[k] = v
	}
	var out map[string]any
	return out, c.Do("POST", "/rest/api/2/issue", nil, map[string]any{"fields": fields}, &out)
}

func (c *Client) AddComment(key, body string) error {
	return c.Do("POST", "/rest/api/2/issue/"+url.PathEscape(key)+"/comment", nil, map[string]string{"body": body}, nil)
}

func (c *Client) Assign(key, user string) error {
	// Jira Server uses username; "-1" selects automatic assignee, null unassigns.
	var v any
	if user != "" {
		v = user
	}
	return c.Do("PUT", "/rest/api/2/issue/"+url.PathEscape(key)+"/assignee", nil, map[string]any{"name": v}, nil)
}

func (c *Client) Transitions(key string) ([]Transition, error) {
	var out struct {
		Transitions []Transition `json:"transitions"`
	}
	err := c.Do("GET", "/rest/api/2/issue/"+url.PathEscape(key)+"/transitions", nil, nil, &out)
	return out.Transitions, err
}

// Transition moves an issue by transition name or ID (case-insensitive name match).
func (c *Client) Transition(key, nameOrID string) error {
	ts, err := c.Transitions(key)
	if err != nil {
		return err
	}
	var matches []Transition
	for _, t := range ts {
		if t.ID == nameOrID { // an exact ID always wins over a name
			matches = []Transition{t}
			break
		}
		if strings.EqualFold(t.Name, nameOrID) {
			matches = append(matches, t)
		}
	}
	switch len(matches) {
	case 0:
		return fmt.Errorf("no transition %q for %s (available: %s)", nameOrID, key, describeTransitions(ts, false))
	case 1:
	default:
		return fmt.Errorf("transition %q is ambiguous for %s: %s; pass the ID to --to", nameOrID, key, describeTransitions(matches, true))
	}
	id := matches[0].ID
	body := map[string]any{"transition": map[string]string{"id": id}}
	return c.Do("POST", "/rest/api/2/issue/"+url.PathEscape(key)+"/transitions", nil, body, nil)
}

// describeTransitions renders "name (id)" entries; withTo appends the target status.
func describeTransitions(ts []Transition, withTo bool) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = fmt.Sprintf("%s (%s)", t.Name, t.ID)
		if withTo && t.To.Name != "" {
			parts[i] = fmt.Sprintf("%s (%s -> %s)", t.Name, t.ID, t.To.Name)
		}
	}
	return strings.Join(parts, ", ")
}

// Projects lists visible projects (limit <= 0 means all); withLead adds the
// lead via expand=lead. The endpoint is not paginated, so limit only truncates.
func (c *Client) Projects(withLead bool, limit int) ([]map[string]any, error) {
	var q url.Values
	if withLead {
		q = url.Values{"expand": {"lead"}}
	}
	var out []map[string]any
	if err := c.Do("GET", "/rest/api/2/project", q, nil, &out); err != nil {
		return nil, err
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// paged collects the values of a startAt/maxResults/isLast paginated endpoint
// until limit values are collected (limit <= 0 means all). q holds extra query
// parameters; pageSize is sent as maxResults, shrunk for the last page needed.
func (c *Client) paged(path string, q url.Values, pageSize, limit int) ([]map[string]any, error) {
	if q == nil {
		q = url.Values{}
	}
	var all []map[string]any
	for start := 0; ; {
		size := pageSize
		if limit > 0 && limit-len(all) < size {
			size = limit - len(all)
		}
		q.Set("maxResults", strconv.Itoa(size))
		var r struct {
			Values []map[string]any `json:"values"`
			IsLast bool             `json:"isLast"`
		}
		q.Set("startAt", strconv.Itoa(start))
		if err := c.Do("GET", path, q, nil, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Values...)
		start += len(r.Values)
		// An empty page while isLast is false must not loop forever.
		if r.IsLast || len(r.Values) == 0 || (limit > 0 && len(all) >= limit) {
			if limit > 0 && len(all) > limit {
				all = all[:limit]
			}
			return all, nil
		}
	}
}

// CreateMetaTypes lists the issue types creatable in a project (Jira 9 createmeta).
func (c *Client) CreateMetaTypes(project string) ([]map[string]any, error) {
	return c.paged("/rest/api/2/issue/createmeta/"+url.PathEscape(project)+"/issuetypes", nil, 100, 0)
}

// CreateMetaFields lists the fields (with required flags) for one issue type ID.
func (c *Client) CreateMetaFields(project, typeID string) ([]map[string]any, error) {
	return c.paged("/rest/api/2/issue/createmeta/"+url.PathEscape(project)+"/issuetypes/"+url.PathEscape(typeID), nil, 100, 0)
}

// Boards lists boards, optionally filtered server-side by name substring and
// project key or ID (limit <= 0 means all).
func (c *Client) Boards(name, project string, limit int) ([]map[string]any, error) {
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	}
	if project != "" {
		q.Set("projectKeyOrId", project)
	}
	return c.paged("/rest/agile/1.0/board", q, 50, limit)
}

func (c *Client) Sprints(boardID int, state string, limit int) ([]map[string]any, error) {
	q := url.Values{}
	if state != "" {
		q.Set("state", state)
	}
	return c.paged(fmt.Sprintf("/rest/agile/1.0/board/%d/sprint", boardID), q, 50, limit)
}

// Attach uploads size bytes from r as an attachment named after filename.
func (c *Client) Attach(key, filename string, r io.Reader, size int64) error {
	return c.Upload("/rest/api/2/issue/"+url.PathEscape(key)+"/attachments", filename, r, size)
}

// User looks a user up by username (Jira Server has no accountId); the result's
// "key" is what Tempo calls the worker.
func (c *Client) User(username string) (map[string]any, error) {
	var out map[string]any
	return out, c.Do("GET", "/rest/api/2/user", url.Values{"username": {username}}, nil, &out)
}
