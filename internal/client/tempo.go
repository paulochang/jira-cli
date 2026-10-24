package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
)

// Worklog is a Tempo worklog as the CLI reads it. Started keeps Tempo's
// timestamp text ("2026-10-01 09:00:00.000", local time, no offset); callers
// take the date from its first 10 bytes. UnmarshalJSON maps Tempo's read
// shape; it also keeps what the write shape needs in unexported fields, so
// they never show up in --json.
type Worklog struct {
	ID              int
	Started         string
	Seconds         int
	BillableSeconds int
	Comment         string
	Issue           struct{ Key, Summary string }
	Worker, Account string

	originTaskID   int64 // the issue id (a number), the write shape's originTaskId
	contractAttrID int   // workAttributeId of _Contract_
}

// UnmarshalJSON reads the search / GET-one shape of Tempo Timesheets Server 4.
func (w *Worklog) UnmarshalJSON(data []byte) error {
	var a struct {
		ID              int    `json:"tempoWorklogId"`
		Started         string `json:"started"`
		Seconds         int    `json:"timeSpentSeconds"`
		BillableSeconds int    `json:"billableSeconds"`
		Comment         string `json:"comment"`
		Issue           struct {
			Key     string `json:"key"`
			Summary string `json:"summary"`
		} `json:"issue"`
		Worker       string `json:"worker"`
		OriginTaskID int64  `json:"originTaskId"`
		Attributes   map[string]struct {
			WorkAttributeID int    `json:"workAttributeId"`
			Value           string `json:"value"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*w = Worklog{
		ID: a.ID, Started: a.Started, Seconds: a.Seconds, BillableSeconds: a.BillableSeconds,
		Comment: a.Comment, Worker: a.Worker, originTaskID: a.OriginTaskID,
	}
	w.Issue.Key, w.Issue.Summary = a.Issue.Key, a.Issue.Summary
	if c, ok := a.Attributes["_Contract_"]; ok {
		w.Account, w.contractAttrID = c.Value, c.WorkAttributeID
	}
	return nil
}

// ScheduleDay is one day of the user's Tempo work schedule. RequiredSeconds
// is 0 on a non-working day or holiday. Holiday is the holiday's name, if any.
type ScheduleDay struct {
	Date, Type, Holiday string
	RequiredSeconds     int
}

// UnmarshalJSON reads one element of the schedule's "days" array.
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

// WorklogQuery selects worklogs. From and To are inclusive YYYY-MM-DD dates.
// Workers (user keys, not usernames) is required: a search without a worker
// returns other users' worklogs.
type WorklogQuery struct {
	From, To string
	Workers  []string
	Issues   []string
}

// SearchWorklogs returns the matching worklogs sorted by Started, then ID.
// The endpoint neither pages nor caps the date span.
func (c *Client) SearchWorklogs(q WorklogQuery) ([]Worklog, error) {
	if len(q.Workers) == 0 {
		return nil, errors.New("tempo search: at least one worker is required")
	}
	body := map[string]any{"from": q.From, "to": q.To, "worker": q.Workers}
	if len(q.Issues) > 0 {
		body["taskKey"] = q.Issues
	}
	out := []Worklog{}
	if err := c.Do("POST", "/rest/tempo-timesheets/4/worklogs/search", nil, body, &out); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Started != out[j].Started {
			return out[i].Started < out[j].Started
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Schedule returns the user's schedule days from..to (inclusive).
func (c *Client) Schedule(userKey, from, to string) ([]ScheduleDay, error) {
	q := url.Values{"user": {userKey}, "from": {from}, "to": {to}}
	var out struct {
		Days []ScheduleDay `json:"days"`
	}
	if err := c.Do("GET", "/rest/tempo-core/1/user/schedule", q, nil, &out); err != nil {
		return nil, err
	}
	if out.Days == nil {
		out.Days = []ScheduleDay{}
	}
	return out.Days, nil
}

// Period returns the approval period containing date (YYYY-MM-DD), or the
// current period when date is empty.
func (c *Client) Period(userKey, date string) (map[string]any, error) {
	q := url.Values{"userKey": {userKey}}
	if date != "" {
		q.Set("periodStartDate", date)
	}
	var out map[string]any
	return out, c.Do("GET", "/rest/tempo-timesheets/4/timesheet-approval/current", q, nil, &out)
}

// Account is an account (Tempo's "Contract" work attribute value) an issue may
// be booked on. Selected marks the issue's own Account field value.
type Account struct {
	Key, Name        string
	Selected, Global bool
}

const tempoAccountFieldType = "com.tempoplugin.tempo-accounts:accounts.customfield"

// Accounts lists the accounts a worklog on issueKey may use through public
// APIs only: the project's OPEN accounts sorted by key, then the issue's own
// Account field value (marked Selected, and appended when it isn't a project
// account). Three requests: the field list (to find the Account field's id),
// the issue, and the project's accounts.
//
// Gap: global accounts are returned only if the project's account list holds
// them. No probed issue had one.
func (c *Client) Accounts(issueKey string) ([]Account, error) {
	var fields []struct {
		ID     string `json:"id"`
		Schema struct {
			Custom string `json:"custom"`
		} `json:"schema"`
	}
	if err := c.Do("GET", "/rest/api/2/field", nil, nil, &fields); err != nil {
		return nil, err
	}
	fieldID := ""
	for _, f := range fields {
		if f.Schema.Custom == tempoAccountFieldType {
			fieldID = f.ID
			break
		}
	}
	if fieldID == "" {
		return nil, errors.New("no Tempo Account field found in /rest/api/2/field")
	}

	var issue struct {
		Fields map[string]json.RawMessage `json:"fields"`
	}
	if err := c.Do("GET", "/rest/api/2/issue/"+url.PathEscape(issueKey),
		url.Values{"fields": {"project," + fieldID}}, nil, &issue); err != nil {
		return nil, err
	}
	var project struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(issue.Fields["project"], &project); err != nil || project.ID == "" {
		return nil, errors.New("issue " + issueKey + " has no project id")
	}
	var selected struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	if raw := issue.Fields[fieldID]; len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &selected); err != nil {
			return nil, err
		}
	}

	var list []struct {
		Key    string `json:"key"`
		Name   string `json:"name"`
		Status string `json:"status"`
		Global bool   `json:"global"`
	}
	if err := c.Do("GET", "/rest/tempo-accounts/1/account/project/"+url.PathEscape(project.ID), nil, nil, &list); err != nil {
		return nil, err
	}
	out := []Account{}
	for _, a := range list {
		if a.Status == "OPEN" {
			out = append(out, Account{Key: a.Key, Name: a.Name, Global: a.Global, Selected: a.Key == selected.Key})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if selected.Key != "" {
		found := false
		for _, a := range out {
			found = found || a.Selected
		}
		if !found {
			out = append(out, Account{Key: selected.Key, Name: selected.Name, Selected: true})
		}
	}
	return out, nil
}

// ContractAttr is the key of Tempo's one work attribute, the account.
const ContractAttr = "_Contract_"

// AttributeValue is one work attribute of a new worklog.
type AttributeValue struct {
	Name            string `json:"name"`
	WorkAttributeID int    `json:"workAttributeId"`
	Value           string `json:"value"`
}

// NewWorklog is the body of a worklog create. BillableSeconds is left out when
// nil, so Tempo applies its own default. OriginTaskID is the issue key for new
// entries (toWrite uses the issue id from a read worklog instead).
type NewWorklog struct {
	Worker           string                    `json:"worker"`
	OriginTaskID     string                    `json:"originTaskId"`
	Started          string                    `json:"started"` // "YYYY-MM-DD HH:MM:00.000"
	TimeSpentSeconds int                       `json:"timeSpentSeconds"`
	BillableSeconds  *int                      `json:"billableSeconds,omitempty"`
	Comment          string                    `json:"comment"`
	Attributes       map[string]AttributeValue `json:"attributes"`
}

// NewContract builds the attributes map holding the account.
func NewContract(attrID int, account string) map[string]AttributeValue {
	return map[string]AttributeValue{ContractAttr: {Name: "Contract", WorkAttributeID: attrID, Value: account}}
}

// toWrite maps a read worklog to the write shape, keeping its billable seconds.
func toWrite(w Worklog, attrID int) NewWorklog {
	b := w.BillableSeconds
	return NewWorklog{
		Worker:           w.Worker,
		OriginTaskID:     strconv.FormatInt(w.originTaskID, 10),
		Started:          w.Started,
		TimeSpentSeconds: w.Seconds,
		BillableSeconds:  &b,
		Comment:          w.Comment,
		Attributes:       NewContract(attrID, w.Account),
	}
}

// WorkAttributeID returns the id of the "_Contract_" work attribute.
func (c *Client) WorkAttributeID() (int, error) {
	var attrs []struct {
		ID  int    `json:"id"`
		Key string `json:"key"`
	}
	if err := c.Do("GET", "/rest/tempo-core/1/work-attribute", nil, nil, &attrs); err != nil {
		return 0, err
	}
	for _, a := range attrs {
		if a.Key == ContractAttr {
			return a.ID, nil
		}
	}
	return 0, errors.New("work attribute id unknown")
}

// CreateWorklog creates a worklog. The response shape is unverified, so it
// accepts a JSON array of worklogs or a single worklog object (an empty body
// gives no worklogs).
func (c *Client) CreateWorklog(w NewWorklog) ([]Worklog, error) {
	var raw json.RawMessage
	if err := c.Do("POST", "/rest/tempo-timesheets/4/worklogs", nil, w, &raw); err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	out := []Worklog{}
	switch {
	case len(raw) == 0 || string(raw) == "null":
	case raw[0] == '[':
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
	case raw[0] == '{':
		var one Worklog
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		out = append(out, one)
	default:
		return nil, fmt.Errorf("tempo create: unexpected response %s", raw)
	}
	return out, nil
}

// GetWorklog reads one worklog by its Tempo id.
// A missing worklog is a 400 with an empty Jira-shaped body; that becomes
// "worklog N not found" instead of the bare body.
func (c *Client) GetWorklog(id int) (Worklog, error) {
	var w Worklog
	err := c.Do("GET", "/rest/tempo-timesheets/4/worklogs/"+strconv.Itoa(id), nil, nil, &w)
	var e *Error
	if errors.As(err, &e) && e.Status == 400 && emptyErrorBody(e.Raw) {
		return w, fmt.Errorf("tempo: worklog %d not found", id)
	}
	return w, err
}

// emptyErrorBody reports whether raw is a Jira error body with no messages.
func emptyErrorBody(raw string) bool {
	var p struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
		Message       string            `json:"message"`
	}
	return json.Unmarshal([]byte(raw), &p) == nil && len(p.ErrorMessages) == 0 && len(p.Errors) == 0 && p.Message == ""
}

// UpdateWorklog replaces a worklog with w (a full PUT body). The response is
// ignored: an empty body or any JSON is success.
func (c *Client) UpdateWorklog(id int, w NewWorklog) error {
	return c.Do("PUT", "/rest/tempo-timesheets/4/worklogs/"+strconv.Itoa(id), nil, w, nil)
}

// DeleteWorklog deletes a worklog. An empty body or any JSON is success.
func (c *Client) DeleteWorklog(id int) error {
	return c.Do("DELETE", "/rest/tempo-timesheets/4/worklogs/"+strconv.Itoa(id), nil, nil, nil)
}

// WriteBody maps a read worklog to the write shape (see toWrite).
func (w Worklog) WriteBody(attrID int) NewWorklog { return toWrite(w, attrID) }
