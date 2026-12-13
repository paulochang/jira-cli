package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Tempo Cloud v4 (https://apidocs.tempo.io, OpenAPI file tempo-openapi.yaml).
// Every Tempo request goes through DoTempo against the configured base, and no
// link from a response (self, metadata.next) is ever requested: Tempo builds
// them on another host (api.eu.tempo.io), so following them would send the
// token somewhere nobody configured.

// WorklogNotFoundError is what GetWorklog returns when Tempo answers 404.
type WorklogNotFoundError struct{ ID int }

func (e *WorklogNotFoundError) Error() string {
	return fmt.Sprintf("tempo: worklog %d not found", e.ID)
}

// tempoPageSize is the limit sent with paged Tempo requests; a variable so
// tests can force several pages.
var tempoPageSize = 50

// tempoCache holds answers that don't change during one run.
type tempoCache struct {
	attrKey    string
	acctField  string
	acctFieldK bool // acctField has been looked up (it may be empty)
	accounts   map[int]Account
	closed     map[string]bool // keys of accounts seen with a status other than OPEN
}

// Attribute is one work attribute value of a worklog.
type Attribute struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Worklog is a Tempo worklog as the CLI reads it. Tempo knows the issue by its
// numeric id and the author by accountId only: the command layer fills
// Issue from Jira.
type Worklog struct {
	ID                   int
	IssueID              int64
	Author               string // accountId
	StartDate, StartTime string // "2026-12-01", "08:00:00" (the author's local time)
	Seconds              int
	BillableSeconds      int
	Comment              string
	Attrs                []Attribute
	Account              string // value of the ACCOUNT work attribute (AttrKey)
	AttrKey              string // key of that attribute, found at run time
	Issue                struct{ Key, Summary string }
}

// UnmarshalJSON reads Tempo Cloud's worklog shape.
func (w *Worklog) UnmarshalJSON(data []byte) error {
	var a struct {
		ID    int `json:"tempoWorklogId"`
		Issue struct {
			ID int64 `json:"id"`
		} `json:"issue"`
		Author struct {
			AccountID string `json:"accountId"`
		} `json:"author"`
		StartDate       string `json:"startDate"`
		StartTime       string `json:"startTime"`
		Seconds         int    `json:"timeSpentSeconds"`
		BillableSeconds int    `json:"billableSeconds"`
		Description     string `json:"description"`
		Attributes      struct {
			Values []Attribute `json:"values"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*w = Worklog{
		ID: a.ID, IssueID: a.Issue.ID, Author: a.Author.AccountID,
		StartDate: a.StartDate, StartTime: a.StartTime, Seconds: a.Seconds,
		BillableSeconds: a.BillableSeconds, Comment: a.Description, Attrs: a.Attributes.Values,
	}
	return nil
}

// fill sets AttrKey and Account on worklogs read from Tempo. The key of the
// ACCOUNT attribute is looked up once per run, and only if there is a worklog.
func (c *Client) fill(ws []Worklog) error {
	if len(ws) == 0 {
		return nil
	}
	key, err := c.AccountAttrKey()
	if err != nil {
		return err
	}
	for i := range ws {
		ws[i].AttrKey = key
		for _, a := range ws[i].Attrs {
			if a.Key == key {
				ws[i].Account = a.Value
			}
		}
	}
	return nil
}

// ScheduleDay is one day of the user's Tempo work schedule. RequiredSeconds
// is 0 on a non-working day or holiday. Type is WORKING_DAY, NON_WORKING_DAY,
// HOLIDAY or HOLIDAY_AND_NON_WORKING_DAY; Holiday is the holiday's name.
type ScheduleDay struct {
	Date, Type, Holiday string
	RequiredSeconds     int
}

// UnmarshalJSON reads one element of the schedule's "results" array.
func (d *ScheduleDay) UnmarshalJSON(data []byte) error {
	var a struct {
		Date            string `json:"date"`
		Type            string `json:"type"`
		RequiredSeconds int    `json:"requiredSeconds"`
		Holiday         *struct {
			Name string `json:"name"`
		} `json:"holiday"`
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*d = ScheduleDay{Date: a.Date, Type: a.Type, RequiredSeconds: a.RequiredSeconds}
	if a.Holiday != nil {
		d.Holiday = a.Holiday.Name
	}
	return nil
}

// tempoPages reads every page of a paged Tempo request with offset/limit and
// returns the concatenated "results". Only the presence of metadata.next
// matters, to know there is more; its URL is never requested.
func (c *Client) tempoPages(method, path string, q url.Values, body any) ([]json.RawMessage, error) {
	var all []json.RawMessage
	offset := 0
	for {
		qq := url.Values{}
		for k, v := range q {
			qq[k] = v
		}
		qq.Set("offset", strconv.Itoa(offset))
		qq.Set("limit", strconv.Itoa(tempoPageSize))
		var r struct {
			Metadata struct {
				Next string `json:"next"`
			} `json:"metadata"`
			Results []json.RawMessage `json:"results"`
		}
		if err := c.DoTempo(method, path, qq, body, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Results...)
		if r.Metadata.Next == "" || len(r.Results) == 0 {
			return all, nil
		}
		offset += len(r.Results)
	}
}

func decodeAll[T any](raws []json.RawMessage) ([]T, error) {
	out := make([]T, 0, len(raws))
	for _, r := range raws {
		var v T
		if err := json.Unmarshal(r, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// WorklogQuery selects worklogs. From and To are inclusive YYYY-MM-DD dates.
// AuthorIDs (accountIds) is required: without it the search would not be
// limited to the user.
type WorklogQuery struct {
	From, To  string
	AuthorIDs []string
	IssueIDs  []int64
}

// SearchWorklogs returns the matching worklogs sorted by start, then ID.
func (c *Client) SearchWorklogs(q WorklogQuery) ([]Worklog, error) {
	if len(q.AuthorIDs) == 0 {
		return nil, errors.New("tempo search: at least one author is required")
	}
	body := map[string]any{"authorIds": q.AuthorIDs, "from": q.From, "to": q.To}
	if len(q.IssueIDs) > 0 {
		body["issueIds"] = q.IssueIDs
	}
	raws, err := c.tempoPages("POST", "/worklogs/search", nil, body)
	if err != nil {
		return nil, err
	}
	out, err := decodeAll[Worklog](raws)
	if err != nil {
		return nil, err
	}
	if err := c.fill(out); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.StartDate != b.StartDate {
			return a.StartDate < b.StartDate
		}
		if a.StartTime != b.StartTime {
			return a.StartTime < b.StartTime
		}
		return a.ID < b.ID
	})
	return out, nil
}

// GetWorklog reads one worklog by its Tempo id; a 404 is "worklog N not found".
func (c *Client) GetWorklog(id int) (Worklog, error) {
	var w Worklog
	err := c.DoTempo("GET", "/worklogs/"+strconv.Itoa(id), nil, nil, &w)
	var e *Error
	if errors.As(err, &e) && e.Status == 404 {
		return Worklog{}, &WorklogNotFoundError{ID: id}
	}
	if err != nil {
		return Worklog{}, err
	}
	ws := []Worklog{w}
	if err := c.fill(ws); err != nil {
		return Worklog{}, err
	}
	return ws[0], nil
}

// NewWorklog is the body of a worklog create or update. IssueID is for create
// only (an update can't change it, so it is left zero there). BillableSeconds
// is left out when nil, so Tempo applies its own default.
type NewWorklog struct {
	IssueID          int64       `json:"issueId,omitempty"`
	AuthorAccountID  string      `json:"authorAccountId"`
	StartDate        string      `json:"startDate"`
	StartTime        string      `json:"startTime,omitempty"` // HH:MM:SS
	TimeSpentSeconds int         `json:"timeSpentSeconds"`
	BillableSeconds  *int        `json:"billableSeconds,omitempty"`
	Description      string      `json:"description"`
	Attributes       []Attribute `json:"attributes,omitempty"`
}

// WriteBody maps a read worklog to a full update body: every field is sent
// from what was read, with the account in its attribute (other attributes are
// kept as read).
func (w Worklog) WriteBody() NewWorklog {
	b := w.BillableSeconds
	attrs := make([]Attribute, 0, len(w.Attrs)+1)
	found := false
	for _, a := range w.Attrs {
		if w.AttrKey != "" && a.Key == w.AttrKey {
			a.Value, found = w.Account, true
		}
		attrs = append(attrs, a)
	}
	if !found && w.AttrKey != "" && w.Account != "" {
		attrs = append(attrs, Attribute{w.AttrKey, w.Account})
	}
	return NewWorklog{
		AuthorAccountID: w.Author, StartDate: w.StartDate, StartTime: w.StartTime,
		TimeSpentSeconds: w.Seconds, BillableSeconds: &b, Description: w.Comment, Attributes: attrs,
	}
}

// CreateWorklog creates a worklog and returns it as Tempo answers.
func (c *Client) CreateWorklog(w NewWorklog) (Worklog, error) {
	var out Worklog
	err := c.DoTempo("POST", "/worklogs", nil, w, &out)
	return out, err
}

// UpdateWorklog replaces a worklog with w (a full PUT body).
func (c *Client) UpdateWorklog(id int, w NewWorklog) error {
	w.IssueID = 0
	return c.DoTempo("PUT", "/worklogs/"+strconv.Itoa(id), nil, w, nil)
}

// DeleteWorklog deletes a worklog (Tempo answers 204).
func (c *Client) DeleteWorklog(id int) error {
	return c.DoTempo("DELETE", "/worklogs/"+strconv.Itoa(id), nil, nil, nil)
}

// Schedule returns the user's schedule days from..to (inclusive).
func (c *Client) Schedule(accountID, from, to string) ([]ScheduleDay, error) {
	var out struct {
		Results []ScheduleDay `json:"results"`
	}
	q := url.Values{"from": {from}, "to": {to}}
	if err := c.DoTempo("GET", "/user-schedule/"+url.PathEscape(accountID), q, nil, &out); err != nil {
		return nil, err
	}
	if out.Results == nil {
		out.Results = []ScheduleDay{}
	}
	return out.Results, nil
}

// Approval is a user's timesheet approval for one period.
type Approval struct {
	From, To        string
	Status          string // OPEN, IN_REVIEW or APPROVED
	RequiredSeconds int
	SpentSeconds    int
	Raw             map[string]any
}

// Approval finds the approval period containing date (YYYY-MM-DD) and reads
// the user's approval for it. Tempo wants the exact period bounds, so the
// period comes from /periods first.
func (c *Client) Approval(accountID, date string) (Approval, error) {
	var ps struct {
		Periods []struct{ From, To string } `json:"periods"`
	}
	if err := c.DoTempo("GET", "/periods", url.Values{"from": {date}, "to": {date}}, nil, &ps); err != nil {
		return Approval{}, err
	}
	var from, to string
	for _, p := range ps.Periods {
		if p.From <= date && date <= p.To {
			from, to = p.From, p.To
			break
		}
	}
	if from == "" {
		return Approval{}, fmt.Errorf("tempo: no approval period contains %s", date)
	}
	var raw json.RawMessage
	q := url.Values{"from": {from}, "to": {to}}
	if err := c.DoTempo("GET", "/timesheet-approvals/user/"+url.PathEscape(accountID), q, nil, &raw); err != nil {
		return Approval{}, err
	}
	var a struct {
		Period struct{ From, To string } `json:"period"`
		Req    int                       `json:"requiredSeconds"`
		Spent  int                       `json:"timeSpentSeconds"`
		Status struct{ Key string }      `json:"status"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return Approval{}, err
	}
	out := Approval{From: orStr(a.Period.From, from), To: orStr(a.Period.To, to), Status: a.Status.Key,
		RequiredSeconds: a.Req, SpentSeconds: a.Spent}
	_ = json.Unmarshal(raw, &out.Raw)
	return out, nil
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// AccountAttrKey returns the key of the work attribute of type ACCOUNT (today
// "_Contract_"), which holds the account of a worklog. Never hard-coded.
func (c *Client) AccountAttrKey() (string, error) {
	if c.tc.attrKey != "" {
		return c.tc.attrKey, nil
	}
	raws, err := c.tempoPages("GET", "/work-attributes", nil, nil)
	if err != nil {
		return "", err
	}
	attrs, err := decodeAll[struct{ Key, Type string }](raws)
	if err != nil {
		return "", err
	}
	for _, a := range attrs {
		if a.Type == "ACCOUNT" {
			c.tc.attrKey = a.Key
			return a.Key, nil
		}
	}
	return "", errors.New("tempo: no work attribute of type ACCOUNT found")
}

// IssueInfo is what a Tempo worklog's issue id stands for in Jira.
type IssueInfo struct {
	ID           int64
	Key, Summary string
}

// IssueInfos looks up issues by numeric id with one JQL search. Ids Jira
// doesn't return (no permission, deleted) are missing from the map.
func (c *Client) IssueInfos(ids []int64) (map[int64]IssueInfo, error) {
	set := map[int64]bool{}
	var list []string
	for _, id := range ids {
		if id > 0 && !set[id] {
			set[id] = true
			list = append(list, strconv.FormatInt(id, 10))
		}
	}
	out := map[int64]IssueInfo{}
	if len(list) == 0 {
		return out, nil
	}
	sort.Strings(list)
	res, err := c.Search("id in ("+strings.Join(list, ",")+")", []string{"summary"}, len(list))
	if err != nil {
		return nil, err
	}
	for _, is := range res.Issues {
		id, err := strconv.ParseInt(is.ID, 10, 64)
		if err != nil {
			continue
		}
		s, _ := is.Fields["summary"].(string)
		out[id] = IssueInfo{ID: id, Key: is.Key, Summary: s}
	}
	return out, nil
}

// Account is a Tempo account an issue may be booked on. Selected marks the
// issue's own Account field value.
type Account struct {
	ID               int
	Key, Name        string
	Selected, Global bool
	Status           string // as Tempo reports it; empty for an issue's own value without one
}

// TempoIssue is an issue as a write needs it: its numeric id, its project and
// the value of its own Account field, if set.
type TempoIssue struct {
	IssueInfo
	ProjectID string
	Own       *Account
}

// accountFieldRe matches the schema.custom of the Forge Account field.
var accountFieldRe = regexp.MustCompile(`^ari:cloud:ecosystem::extension/.+/static/account$`)

// accountFieldID finds the Jira field that holds the issue's Account (empty
// when the site has none).
func (c *Client) accountFieldID() (string, error) {
	if c.tc.acctFieldK {
		return c.tc.acctField, nil
	}
	var fields []struct {
		ID     string `json:"id"`
		Schema struct {
			Custom string `json:"custom"`
		} `json:"schema"`
	}
	if err := c.Do("GET", "/rest/api/2/field", nil, nil, &fields); err != nil {
		return "", err
	}
	for _, f := range fields {
		if accountFieldRe.MatchString(f.Schema.Custom) {
			c.tc.acctField = f.ID
			break
		}
	}
	c.tc.acctFieldK = true
	return c.tc.acctField, nil
}

// TempoIssue reads an issue's id, canonical key, summary, project id and own
// Account.
func (c *Client) TempoIssue(key string) (TempoIssue, error) {
	field, err := c.accountFieldID()
	if err != nil {
		return TempoIssue{}, err
	}
	fields := "summary,project"
	if field != "" {
		fields += "," + field
	}
	var is struct {
		ID     string                     `json:"id"`
		Key    string                     `json:"key"`
		Fields map[string]json.RawMessage `json:"fields"`
	}
	if err := c.Do("GET", "/rest/api/2/issue/"+url.PathEscape(key), url.Values{"fields": {fields}}, nil, &is); err != nil {
		return TempoIssue{}, fmt.Errorf("issue %s: %w", key, err)
	}
	id, err := strconv.ParseInt(is.ID, 10, 64)
	if err != nil {
		return TempoIssue{}, fmt.Errorf("issue %s: bad id %q", key, is.ID)
	}
	var summary string
	_ = json.Unmarshal(is.Fields["summary"], &summary)
	var project struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(is.Fields["project"], &project); err != nil || project.ID == "" {
		return TempoIssue{}, fmt.Errorf("issue %s has no project id", key)
	}
	ti := TempoIssue{IssueInfo: IssueInfo{ID: id, Key: is.Key, Summary: summary}, ProjectID: project.ID}
	if raw := is.Fields[field]; field != "" && len(raw) > 0 && string(raw) != "null" {
		var v struct {
			ID         int    `json:"id"`
			Value      string `json:"value"`
			Properties struct {
				ID     int    `json:"id"`
				Status string `json:"status"`
				Key    string `json:"key"`
				Name   string `json:"name"`
				Global bool   `json:"global"`
			} `json:"optionProperties"`
		}
		if err := json.Unmarshal(raw, &v); err == nil && v.Properties.Key != "" {
			ti.Own = &Account{Key: v.Properties.Key, Name: orStr(v.Properties.Name, v.Value), Global: v.Properties.Global, Selected: true, Status: v.Properties.Status, ID: orInt(v.Properties.ID, v.ID)}
		}
	}
	return ti, nil
}

var accountSelfRe = regexp.MustCompile(`/accounts/(\d+)$`)

// account reads one Tempo account by its numeric id (cached per run).
func (c *Client) account(id int) (Account, string, error) {
	if a, ok := c.tc.accounts[id]; ok {
		return a, a.Status, nil
	}
	var a struct {
		ID     int    `json:"id"`
		Key    string `json:"key"`
		Name   string `json:"name"`
		Status string `json:"status"`
		Global bool   `json:"global"`
	}
	if err := c.DoTempo("GET", "/accounts/"+strconv.Itoa(id), nil, nil, &a); err != nil {
		return Account{}, "", err
	}
	acct := Account{ID: a.ID, Key: a.Key, Name: a.Name, Global: a.Global, Status: a.Status}
	if a.Status != "OPEN" {
		c.markClosed(a.Key)
	}
	if c.tc.accounts == nil {
		c.tc.accounts = map[int]Account{}
	}
	c.tc.accounts[id] = acct
	return acct, a.Status, nil
}

func (c *Client) markClosed(key string) {
	if c.tc.closed == nil {
		c.tc.closed = map[string]bool{}
	}
	c.tc.closed[key] = true
}

// IsClosedAccount reports whether an account key was seen in this run (as a
// linked account, or as an issue's own value) with a status other than OPEN.
// Accounts still lists it, with its Status.
func (c *Client) IsClosedAccount(key string) bool { return c.tc.closed[key] }

// Accounts lists every account linked to the issue's project, whatever its
// Status, sorted by key, plus the issue's own Account field value (appended
// when the project doesn't link it). Selected marks the issue's own account
// and is only ever set for an OPEN one; callers filter on Status. One
// request for the links and one per linked account (cached).
func (c *Client) Accounts(ti TempoIssue) ([]Account, error) {
	raws, err := c.tempoPages("GET", "/account-links/project/"+url.PathEscape(ti.ProjectID), nil, nil)
	if err != nil {
		return nil, err
	}
	links, err := decodeAll[struct {
		Account struct{ Self string } `json:"account"`
	}](raws)
	if err != nil {
		return nil, err
	}
	out := []Account{}
	seen := map[int]bool{}
	for _, l := range links {
		m := accountSelfRe.FindStringSubmatch(l.Account.Self) // the URL is parsed, never requested
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		if seen[id] {
			continue
		}
		seen[id] = true
		a, status, err := c.account(id)
		if err != nil {
			return nil, fmt.Errorf("tempo account %d: %w", id, err)
		}
		a.Selected = status == "OPEN" && ti.Own != nil && a.Key == ti.Own.Key
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if ti.Own != nil {
		found := false
		for _, a := range out {
			found = found || a.Key == ti.Own.Key
		}
		if !found {
			// Not linked to the project: ask Tempo for its status rather than
			// trusting the Forge field's copy. A closed account is listed but
			// is never the default.
			own := *ti.Own
			if own.ID != 0 {
				if _, st, err := c.account(own.ID); err == nil {
					own.Status = st
				}
			}
			if own.Status != "" && own.Status != "OPEN" {
				c.markClosed(own.Key)
				own.Selected = false
			}
			out = append(out, own)
		}
	}
	return out, nil
}

func orInt(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}
