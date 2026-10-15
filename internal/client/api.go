package client

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

type Issue struct {
	Key    string         `json:"key"`
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields"`
	Raw    map[string]any `json:"-"`
}

type SearchResult struct {
	StartAt    int     `json:"startAt"`
	MaxResults int     `json:"maxResults"`
	Total      int     `json:"total"`
	Issues     []Issue `json:"issues"`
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

// Search runs JQL via POST /rest/api/2/search, paginating until limit issues
// are collected (limit <= 0 means all).
func (c *Client) Search(jql string, fields []string, limit int) (*SearchResult, error) {
	const page = 100
	res := &SearchResult{}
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

func (c *Client) GetIssue(key string) (map[string]any, error) {
	return c.GetIssueFields(key, nil)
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
	var id string
	for _, t := range ts {
		if t.ID == nameOrID || strings.EqualFold(t.Name, nameOrID) {
			id = t.ID
			break
		}
	}
	if id == "" {
		names := make([]string, len(ts))
		for i, t := range ts {
			names[i] = t.Name
		}
		return fmt.Errorf("no transition %q for %s (available: %s)", nameOrID, key, strings.Join(names, ", "))
	}
	body := map[string]any{"transition": map[string]string{"id": id}}
	return c.Do("POST", "/rest/api/2/issue/"+url.PathEscape(key)+"/transitions", nil, body, nil)
}

// Projects lists visible projects; withLead adds the lead via expand=lead.
func (c *Client) Projects(withLead bool) ([]map[string]any, error) {
	var q url.Values
	if withLead {
		q = url.Values{"expand": {"lead"}}
	}
	var out []map[string]any
	return out, c.Do("GET", "/rest/api/2/project", q, nil, &out)
}

// paged collects all values of a startAt/maxResults/isLast paginated endpoint.
func (c *Client) paged(path string) ([]map[string]any, error) {
	var all []map[string]any
	for start := 0; ; {
		var r struct {
			Values []map[string]any `json:"values"`
			IsLast bool             `json:"isLast"`
		}
		q := url.Values{"startAt": {strconv.Itoa(start)}, "maxResults": {"100"}}
		if err := c.Do("GET", path, q, nil, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Values...)
		start += len(r.Values)
		if r.IsLast || len(r.Values) == 0 {
			return all, nil
		}
	}
}

// CreateMetaTypes lists the issue types creatable in a project (Jira 9 createmeta).
func (c *Client) CreateMetaTypes(project string) ([]map[string]any, error) {
	return c.paged("/rest/api/2/issue/createmeta/" + url.PathEscape(project) + "/issuetypes")
}

// CreateMetaFields lists the fields (with required flags) for one issue type ID.
func (c *Client) CreateMetaFields(project, typeID string) ([]map[string]any, error) {
	return c.paged("/rest/api/2/issue/createmeta/" + url.PathEscape(project) + "/issuetypes/" + url.PathEscape(typeID))
}

func (c *Client) Boards() ([]map[string]any, error) {
	var all []map[string]any
	for start := 0; ; {
		var r struct {
			Values []map[string]any `json:"values"`
			IsLast bool             `json:"isLast"`
		}
		q := url.Values{"startAt": {strconv.Itoa(start)}, "maxResults": {"50"}}
		if err := c.Do("GET", "/rest/agile/1.0/board", q, nil, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Values...)
		start += len(r.Values)
		if r.IsLast || len(r.Values) == 0 {
			return all, nil
		}
	}
}

func (c *Client) Sprints(boardID int, state string) ([]map[string]any, error) {
	var all []map[string]any
	for start := 0; ; {
		var r struct {
			Values []map[string]any `json:"values"`
			IsLast bool             `json:"isLast"`
		}
		q := url.Values{"startAt": {strconv.Itoa(start)}, "maxResults": {"50"}}
		if state != "" {
			q.Set("state", state)
		}
		if err := c.Do("GET", fmt.Sprintf("/rest/agile/1.0/board/%d/sprint", boardID), q, nil, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Values...)
		start += len(r.Values)
		if r.IsLast || len(r.Values) == 0 {
			return all, nil
		}
	}
}

func (c *Client) Attach(key, filename string, data []byte) error {
	return c.Upload("/rest/api/2/issue/"+url.PathEscape(key)+"/attachments", filename, data, nil)
}
