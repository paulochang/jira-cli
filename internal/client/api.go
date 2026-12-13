package client

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// ErrNoTransition is wrapped by FindTransition when no transition matches.
var ErrNoTransition = errors.New("no transition")

// IssueNotFound adds the way forward to a 404 on an issue key; Jira's own
// message stays, since it also says the cause may be a missing permission.
func IssueNotFound(key string, err error) error {
	var e *Error
	if errors.As(err, &e) && e.Status == 404 && e.Service != "tempo" {
		return fmt.Errorf("issue %s not found; find it with jira issue list --jql ...: %w", key, err)
	}
	return err
}

type Issue struct {
	Key    string         `json:"key"`
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields"`
}

// SearchResult is the combined result of all fetched pages. Jira Cloud's
// search/jql has no total, so none is carried; More only says that Jira had
// further pages when the limit stopped the loop.
type SearchResult struct {
	Issues []Issue `json:"issues"`
	More   bool    `json:"-"`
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

// Search runs JQL via POST /rest/api/2/search/jql, following nextPageToken
// until limit issues are collected (limit <= 0 means all). fields must not be
// empty: Cloud returns only the issue id otherwise.
func (c *Client) Search(jql string, fields []string, limit int) (*SearchResult, error) {
	const page = 100
	res := &SearchResult{Issues: []Issue{}} // [] not null in --raw
	token := ""
	for {
		max := page
		if limit > 0 && limit-len(res.Issues) < max {
			max = limit - len(res.Issues)
		}
		body := map[string]any{"jql": jql, "fields": fields, "maxResults": max}
		if token != "" {
			body["nextPageToken"] = token
		}
		var r struct {
			Issues        []Issue `json:"issues"`
			NextPageToken string  `json:"nextPageToken"`
			IsLast        bool    `json:"isLast"`
		}
		if err := c.Do("POST", "/rest/api/2/search/jql", nil, body, &r); err != nil {
			return nil, err
		}
		res.Issues = append(res.Issues, r.Issues...)
		more := !r.IsLast && r.NextPageToken != "" && len(r.Issues) > 0
		if !more || (limit > 0 && len(res.Issues) >= limit) {
			res.More = more
			return res, nil
		}
		token = r.NextPageToken
	}
}

// GetIssueFields fetches an issue, restricted to the given fields when non-empty.
func (c *Client) GetIssueFields(key string, fields []string) (map[string]any, error) {
	var q url.Values
	if len(fields) > 0 {
		q = url.Values{"fields": {strings.Join(fields, ",")}}
	}
	var out map[string]any
	err := c.Do("GET", "/rest/api/2/issue/"+url.PathEscape(key), q, nil, &out)
	return out, IssueNotFound(key, err)
}

type CreateParams struct {
	Project, Type, Summary, Description string
	Assignee                            string // accountId
	Labels                              []string
	Extra                               map[string]any // additional fields, e.g. customfield_10010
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
		fields["assignee"] = map[string]string{"accountId": p.Assignee} // an accountId, or "-1" for automatic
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
	return IssueNotFound(key, c.Do("POST", "/rest/api/2/issue/"+url.PathEscape(key)+"/comment", nil, map[string]string{"body": body}, nil))
}

// Assign sets the assignee to accountID; "-1" selects the project's automatic
// assignee and "" unassigns.
func (c *Client) Assign(key, accountID string) error {
	var v any
	if accountID != "" {
		v = accountID
	}
	return IssueNotFound(key, c.Do("PUT", "/rest/api/2/issue/"+url.PathEscape(key)+"/assignee", nil, map[string]any{"accountId": v}, nil))
}

func (c *Client) Transitions(key string) ([]Transition, error) {
	var out struct {
		Transitions []Transition `json:"transitions"`
	}
	err := c.Do("GET", "/rest/api/2/issue/"+url.PathEscape(key)+"/transitions", nil, nil, &out)
	return out.Transitions, IssueNotFound(key, err)
}

// FindTransition resolves a transition name or ID (an exact ID wins; names
// match case-insensitively) among the issue's current transitions.
func (c *Client) FindTransition(key, nameOrID string) (Transition, error) {
	ts, err := c.Transitions(key)
	if err != nil {
		return Transition{}, err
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
		return Transition{}, fmt.Errorf("%w %q for %s (available: %s)", ErrNoTransition, nameOrID, key, describeTransitions(ts, false))
	case 1:
		return matches[0], nil
	}
	return Transition{}, fmt.Errorf("transition %q is ambiguous for %s: %s; pass the ID to --to", nameOrID, key, describeTransitions(matches, true))
}

// DoTransition performs the transition with the given ID.
func (c *Client) DoTransition(key, id string) error {
	body := map[string]any{"transition": map[string]string{"id": id}}
	return IssueNotFound(key, c.Do("POST", "/rest/api/2/issue/"+url.PathEscape(key)+"/transitions", nil, body, nil))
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

// Projects lists visible projects (limit <= 0 means all) through the paged
// project/search endpoint; withLead adds the lead via expand=lead.
func (c *Client) Projects(withLead bool, limit int) ([]map[string]any, PageInfo, error) {
	q := url.Values{}
	if withLead {
		q.Set("expand", "lead")
	}
	return c.paged("/rest/api/2/project/search", q, 50, limit)
}

// PageInfo says whether a paged list was cut off by its limit. Total is the
// endpoint's total, or 0 when it gave none.
type PageInfo struct {
	Total int
	More  bool
}

// paged collects the items of a startAt/maxResults paginated endpoint until
// limit items are collected (limit <= 0 means all). The items sit under
// "values", or under "issueTypes"/"fields" for Cloud's createmeta. q holds
// extra query parameters; pageSize is sent as maxResults, shrunk for the last
// page needed. It stops on isLast, or, for endpoints without isLast
// (createmeta), once total is reached. The PageInfo says whether items exist
// beyond those returned, from isLast or total, without another request.
func (c *Client) paged(path string, q url.Values, pageSize, limit int) ([]map[string]any, PageInfo, error) {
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
			Values     []map[string]any `json:"values"`
			IssueTypes []map[string]any `json:"issueTypes"`
			Fields     []map[string]any `json:"fields"`
			IsLast     *bool            `json:"isLast"`
			Total      *int             `json:"total"`
		}
		q.Set("startAt", strconv.Itoa(start))
		if err := c.Do("GET", path, q, nil, &r); err != nil {
			return nil, PageInfo{}, err
		}
		page := r.Values
		if page == nil {
			page = append(r.IssueTypes, r.Fields...)
		}
		all = append(all, page...)
		start += len(page)
		last := r.IsLast != nil && *r.IsLast
		if r.IsLast == nil && r.Total != nil && start >= *r.Total {
			last = true
		}
		// An empty page while isLast is false must not loop forever.
		if last || len(page) == 0 || (limit > 0 && len(all) >= limit) {
			info := PageInfo{More: !last && len(page) > 0}
			if r.Total != nil {
				info.Total = *r.Total
			}
			if limit > 0 && len(all) > limit {
				all = all[:limit]
				info.More = true
			}
			return all, info, nil
		}
	}
}

// CreateMetaTypes lists the issue types creatable in a project (Jira Cloud createmeta).
func (c *Client) CreateMetaTypes(project string) ([]map[string]any, error) {
	items, _, err := c.paged("/rest/api/2/issue/createmeta/"+url.PathEscape(project)+"/issuetypes", nil, 50, 0)
	return items, err
}

// CreateMetaFields lists the fields (with required flags) for one issue type ID.
func (c *Client) CreateMetaFields(project, typeID string) ([]map[string]any, error) {
	items, _, err := c.paged("/rest/api/2/issue/createmeta/"+url.PathEscape(project)+"/issuetypes/"+url.PathEscape(typeID), nil, 50, 0)
	return items, err
}

// Boards lists boards, optionally filtered server-side by name substring and
// project key or ID (limit <= 0 means all).
func (c *Client) Boards(name, project string, limit int) ([]map[string]any, PageInfo, error) {
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	}
	if project != "" {
		q.Set("projectKeyOrId", project)
	}
	return c.paged("/rest/agile/1.0/board", q, 50, limit)
}

func (c *Client) Sprints(boardID int, state string, limit int) ([]map[string]any, PageInfo, error) {
	q := url.Values{}
	if state != "" {
		q.Set("state", state)
	}
	return c.paged(fmt.Sprintf("/rest/agile/1.0/board/%d/sprint", boardID), q, 50, limit)
}

// fieldPageSize is /field/search's own default maxResults; it is never raised.
const fieldPageSize = 50

// Fields lists field definitions through /field/search, sorted by name.
// custom restricts to custom fields (server-side type=custom). Without search
// the server orders and pages (limit <= 0 means all). With search, /field/search
// matches names and descriptions only, never IDs, so the matches for
// query=search (all pages) and, when search has no spaces, id=search (an exact
// ID) are merged, narrowed to fields whose name or ID contains search
// (case-insensitive), sorted by name and then cut to limit. Total is the match
// count in that case.
func (c *Client) Fields(search string, custom bool, limit int) ([]map[string]any, PageInfo, error) {
	q := url.Values{}
	if custom {
		q.Set("type", "custom")
	}
	if search == "" {
		q.Set("orderBy", "name")
		return c.paged("/rest/api/2/field/search", q, fieldPageSize, limit)
	}
	var all []map[string]any
	seen := map[string]bool{}
	add := func(extra string, val string) error {
		qq := url.Values{}
		for k, v := range q {
			qq[k] = v
		}
		qq.Set(extra, val)
		items, _, err := c.paged("/rest/api/2/field/search", qq, fieldPageSize, 0)
		for _, it := range items {
			id, _ := it["id"].(string)
			name, _ := it["name"].(string)
			if seen[id] || !(containsFold(id, search) || containsFold(name, search)) {
				continue
			}
			seen[id] = true
			all = append(all, it)
		}
		return err
	}
	if err := add("query", search); err != nil {
		return nil, PageInfo{}, err
	}
	if !strings.ContainsAny(search, " \t") {
		if err := add("id", search); err != nil {
			return nil, PageInfo{}, err
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, _ := all[i]["name"].(string)
		b, _ := all[j]["name"].(string)
		return strings.ToLower(a) < strings.ToLower(b)
	})
	info := PageInfo{Total: len(all)}
	if limit > 0 && len(all) > limit {
		all = all[:limit]
		info.More = true
	}
	return all, info, nil
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// Attach uploads size bytes from r as an attachment named after filename.
func (c *Client) Attach(key, filename string, r io.Reader, size int64) error {
	return c.Upload("/rest/api/2/issue/"+url.PathEscape(key)+"/attachments", filename, r, size)
}

// UsersBulk looks up users by accountId through /user/bulk, 200 ids per
// request (the maximum), following the endpoint's own paging. Unknown ids are
// simply absent from the result.
func (c *Client) UsersBulk(ids []string) ([]map[string]any, error) {
	const chunk = 200
	var out []map[string]any
	for i := 0; i < len(ids); i += chunk {
		part := ids[i:min(i+chunk, len(ids))]
		for start := 0; ; {
			q := url.Values{"accountId": part, "maxResults": {strconv.Itoa(chunk)}, "startAt": {strconv.Itoa(start)}}
			var r struct {
				Values []map[string]any `json:"values"`
				IsLast bool             `json:"isLast"`
			}
			if err := c.Do("GET", "/rest/api/2/user/bulk", q, nil, &r); err != nil {
				return out, err
			}
			out = append(out, r.Values...)
			start += len(r.Values)
			if r.IsLast || len(r.Values) == 0 {
				break
			}
		}
	}
	return out, nil
}

// UserByAccountID fetches one user by Atlassian accountId.
func (c *Client) UserByAccountID(accountID string) (map[string]any, error) {
	var out map[string]any
	return out, c.Do("GET", "/rest/api/2/user", url.Values{"accountId": {accountID}}, nil, &out)
}

// SearchUsers finds users whose display name or (visible) email matches query.
func (c *Client) SearchUsers(query string) ([]map[string]any, error) {
	var out []map[string]any
	return out, c.Do("GET", "/rest/api/2/user/search", url.Values{"query": {query}}, nil, &out)
}

// AssignableUsers finds users that can be assigned in an issue (issueKey) or,
// for a not yet created issue, in a project (key). One of them is required.
func (c *Client) AssignableUsers(issueKey, project, query string) ([]map[string]any, error) {
	q := url.Values{"query": {query}}
	if issueKey != "" {
		q.Set("issueKey", issueKey)
	} else {
		q.Set("project", project)
	}
	var out []map[string]any
	return out, c.Do("GET", "/rest/api/2/user/assignable/search", q, nil, &out)
}
