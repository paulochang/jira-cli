package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

// planEntry is one planned worklog. Its JSON form is the plan file schema; a
// dry run's resolved entries use only these keys so they can be fed back.
type planEntry struct {
	Date     string   `json:"date"`
	Issue    string   `json:"issue"`
	Hours    hours    `json:"hours"` // number or "fill"
	Comment  string   `json:"comment"`
	Account  string   `json:"account,omitempty"`
	Start    string   `json:"start,omitempty"` // HH:MM
	Billable *float64 `json:"billable,omitempty"`

	issueID int64  // numeric issue id, when known; duplicates are matched on it first
	src     string // where Account came from (flag, last-used, issue default, none); not part of the JSON
}

// hours is a duration in whole seconds, or the placeholder "fill".
type hours struct {
	Seconds int
	Fill    bool
}

// secondsOf converts hours to whole seconds. h must be positive and must not
// round to zero seconds.
func secondsOf(h float64) (int, error) {
	if math.IsNaN(h) || math.IsInf(h, 0) || h <= 0 {
		return 0, fmt.Errorf("hours must be greater than 0, got %v", h)
	}
	s := math.Round(h * 3600)
	if s < 1 {
		return 0, fmt.Errorf("hours must be greater than 0, got %v", h)
	}
	if s > math.MaxInt32 {
		return 0, fmt.Errorf("hours out of range: %v", h)
	}
	return int(s), nil
}

func (h *hours) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s != "fill" {
			return fmt.Errorf(`hours must be a number or "fill", got string %q`, s)
		}
		*h = hours{Fill: true}
		return nil
	}
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf(`hours must be a number or "fill", got %s`, b)
	}
	s, err := secondsOf(f)
	if err != nil {
		return err
	}
	*h = hours{Seconds: s}
	return nil
}

func (h hours) MarshalJSON() ([]byte, error) {
	if h.Fill && h.Seconds == 0 {
		return []byte(`"fill"`), nil
	}
	return []byte(strconv.FormatFloat(float64(h.Seconds)/3600, 'f', -1, 64)), nil
}

// normComment normalises a comment for duplicate matching: CRLF to LF,
// trailing whitespace trimmed per line and at the end. An empty comment
// becomes the text Tempo stores by default.
func normComment(issue, s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r\f\v")
	}
	s = strings.TrimRight(strings.Join(lines, "\n"), " \t\r\n\f\v")
	if s == "" {
		return "Working on issue " + issue
	}
	return s
}

// requiredOn returns the required seconds for date and its day type (the
// holiday name when there is one). A non-working day returns 0 seconds. A date
// missing from the schedule also returns 0 seconds, with missing set.
func requiredOn(sched []client.ScheduleDay, date string) (secs int, dayType string, missing bool) {
	for _, day := range sched {
		if day.Date == date {
			t := day.Type
			if day.Holiday != "" {
				t = day.Holiday
			}
			return day.RequiredSeconds, t, false
		}
	}
	return 0, "", true
}

// dayInput is what planDay needs about one day.
type dayInput struct {
	Date       string
	Required   int
	DayType    string              // schedule day type or holiday, for messages
	NoSchedule bool                // the date is missing from the schedule
	Existing   []client.Worklog    // existing worklogs; only those started on Date count
	Today      string              // YYYY-MM-DD; empty disables the check
	LastBooked string              // YYYY-MM-DD; empty disables the check
	Allowed    map[string][]string // issue -> account keys
}

// skip is an entry that is not written because it already exists.
type skip struct {
	Entry planEntry
	ID    int // the existing worklog
	Note  string
}

// dayResult is the outcome of planning one day. On error it is partial.
type dayResult struct {
	Date     string
	Resolved []planEntry // entries to write, with concrete hours
	Skipped  []skip
	Warnings []string
	Logged   int // seconds already logged that day, all issues
	New      int // seconds of Resolved
	Required int
}

const fillSkipNote = "fill skipped: an entry with the same issue and comment exists"

// planDay applies the guards to the entries of one day: duplicates, required
// hours, fill, then warnings.
func planDay(in dayInput, entries []planEntry) (dayResult, error) {
	res := dayResult{Date: in.Date, Required: in.Required}
	var existing []client.Worklog
	for _, w := range in.Existing {
		if w.StartDate == in.Date {
			existing = append(existing, w)
			res.Logged += w.Seconds
		}
	}
	type key struct {
		issue, comment string
		seconds        int
	}
	seen := map[key]bool{}
	fills := 0
	for _, e := range entries {
		if e.Date != in.Date {
			return res, fmt.Errorf("entry for %s planned on %s", e.Date, in.Date)
		}
		if e.Issue == "" {
			return res, fmt.Errorf("%s: entry without issue", e.Date)
		}
		if e.Hours.Fill {
			fills++
		} else if e.Hours.Seconds <= 0 {
			return res, fmt.Errorf("%s %s: hours must be greater than 0", e.Date, e.Issue)
		}
		k := key{e.Issue, normComment(e.Issue, e.Comment), e.Hours.Seconds}
		if e.Hours.Fill {
			k.seconds = -1
		}
		if seen[k] {
			return res, fmt.Errorf("dup-in-plan: %s %s %q appears twice; give the entries different comments", e.Date, e.Issue, k.comment)
		}
		seen[k] = true
	}
	if fills > 1 {
		return res, fmt.Errorf("%s: more than one fill entry", in.Date)
	}

	// 1. Duplicates of existing worklogs are skipped, before fill is resolved.
	var live []planEntry
	for _, e := range entries {
		nc := normComment(e.Issue, e.Comment)
		var hit *client.Worklog
		for i := range existing {
			w := &existing[i]
			if sameIssue(w, e) && normComment(e.Issue, w.Comment) == nc &&
				(e.Hours.Fill || w.Seconds == e.Hours.Seconds) {
				hit = w
				break
			}
		}
		if hit == nil {
			live = append(live, e)
			continue
		}
		note := fmt.Sprintf("skip: already logged as ID %d", hit.ID)
		if e.Hours.Fill {
			note = fillSkipNote
		}
		res.Skipped = append(res.Skipped, skip{Entry: e, ID: hit.ID, Note: note})
	}

	// 2. Over the required hours is a warning, never an error.
	sum, explicit := res.Logged, 0
	for _, e := range live {
		if !e.Hours.Fill {
			sum += e.Hours.Seconds
			explicit += e.Hours.Seconds
		}
	}
	if in.Required > 0 && sum > in.Required {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %s logged plus %s new is over the %s required",
			in.Date, fmtHM(res.Logged), fmtHM(explicit), fmtHM(in.Required)))
	}
	if in.NoSchedule && explicit > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s: no schedule in Tempo", in.Date))
	} else if in.Required == 0 && explicit > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s: non-working day (%s), no hours are required", in.Date, orDefault(in.DayType, "no type")))
	}

	// 3. Resolve fill.
	for _, e := range live {
		if e.Hours.Fill {
			if in.NoSchedule {
				return res, fmt.Errorf("%s: no schedule in Tempo, give explicit hours instead of fill", in.Date)
			}
			if in.Required == 0 {
				return res, fmt.Errorf("%s: no required hours (%s), give explicit hours instead of fill", in.Date, orDefault(in.DayType, "no type"))
			}
			rest := in.Required - sum
			if rest <= 0 {
				return res, fmt.Errorf("%s: day already full", in.Date)
			}
			e.Hours = hours{Seconds: rest}
		}
		res.New += e.Hours.Seconds
		res.Resolved = append(res.Resolved, e)
	}

	// 4. Warnings.
	for _, e := range res.Resolved {
		if e.Hours.Seconds%1800 != 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s %s: %s is not a multiple of 0.5h", e.Date, e.Issue, fmtHM(e.Hours.Seconds)))
		}
		if strings.TrimSpace(e.Comment) == "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s %s: empty comment, Tempo will store %q", e.Date, e.Issue, "Working on issue "+e.Issue))
		}
		if in.Today != "" && e.Date >= in.Today {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s %s: date is today or in the future, the note may be unfinished", e.Date, e.Issue))
		}
		if in.LastBooked != "" && e.Date < in.LastBooked {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s %s: date is before the last booked day %s (backfill)", e.Date, e.Issue, in.LastBooked))
		}
		if allowed, ok := in.Allowed[e.Issue]; ok && e.Account != "" && !containsStr(allowed, e.Account) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s %s: account %s is not in the issue's account list", e.Date, e.Issue, e.Account))
		}
	}
	return res, nil
}

// sameIssue matches a worklog to an entry by numeric issue id when both have
// one (the key of a worklog can be unknown, or the issue renamed), else by key.
func sameIssue(w *client.Worklog, e planEntry) bool {
	if w.IssueID != 0 && e.issueID != 0 {
		return w.IssueID == e.issueID
	}
	return w.Issue.Key == e.Issue
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// fmtHM renders seconds as hours, e.g. 5400 -> "1.5h".
func fmtHM(s int) string {
	return strconv.FormatFloat(float64(s)/3600, 'f', -1, 64) + "h"
}

// planCtx carries what planAll needs besides the entries.
type planCtx struct {
	Schedule   []client.ScheduleDay
	Existing   []client.Worklog // all existing worklogs in the plan's date range
	Today      string
	LastBooked string
	Allowed    map[string][]string
}

// planResult is the outcome of a whole plan. If Errors is not empty, nothing
// may be written.
type planResult struct {
	Days   []dayResult // in date order
	Errors []string
}

// Resolved returns the entries to write, in date then plan order.
func (r planResult) Resolved() []planEntry {
	var out []planEntry
	for _, d := range r.Days {
		out = append(out, d.Resolved...)
	}
	return out
}

// planAll groups entries by date (date order, plan order within a day) and
// plans each day. Errors from every day are collected.
func planAll(entries []planEntry, ctx planCtx) (planResult, error) {
	var res planResult
	if len(entries) == 0 {
		return res, errors.New("plan has no entries")
	}
	byDate := map[string][]planEntry{}
	for _, e := range entries {
		byDate[e.Date] = append(byDate[e.Date], e)
	}
	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	for _, date := range dates {
		if _, err := time.Parse("2006-01-02", date); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("bad date %q (want YYYY-MM-DD)", date))
			continue
		}
		req, dt, noSched := requiredOn(ctx.Schedule, date)
		day, err := planDay(dayInput{
			Date: date, Required: req, DayType: dt, NoSchedule: noSched, Existing: ctx.Existing,
			Today: ctx.Today, LastBooked: ctx.LastBooked, Allowed: ctx.Allowed,
		}, byDate[date])
		res.Days = append(res.Days, day)
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
		}
	}
	return res, nil
}

// decodePlanEntries reads a plan: a bare JSON array of entries, or an object
// (such as a dry run's output) whose "entries" key holds them. Entries are
// decoded with unknown fields rejected, so a typo is an error.
func decodePlanEntries(r io.Reader) ([]planEntry, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, errors.New("empty plan")
	}
	if data[0] == '{' {
		var env struct {
			Entries json.RawMessage `json:"entries"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			return nil, fmt.Errorf("plan: %v", err)
		}
		if len(env.Entries) == 0 {
			return nil, errors.New(`plan: object has no "entries"`)
		}
		data = env.Entries
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var entries []planEntry
	if err := dec.Decode(&entries); err != nil {
		return nil, fmt.Errorf("plan: %v", err)
	}
	if dec.More() {
		return nil, errors.New("plan: trailing data after the entries")
	}
	return entries, nil
}
