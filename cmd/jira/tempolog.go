package main

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

// defaultStart is where every entry without a start begins. Tempo accepts
// overlapping starts, so entries are not stacked.
const defaultStart = "09:00"

// singleFlags are the flags that describe one entry; --plan excludes them.
var singleFlags = []string{"issue", "date", "hours", "comment", "account", "start", "billable"}

func tempoLog(args []string) error {
	fs, c := newFlags("tempo log")
	var issue, date, hoursArg, comment, account, start, billArg, planFile string
	var force, apply bool
	fs.StringVar(&issue, "issue", "", "issue key")
	fs.StringVar(&date, "date", "", "day, YYYY-MM-DD")
	fs.StringVar(&hoursArg, "hours", "", `hours, or "fill" for the rest of the day`)
	fs.StringVar(&comment, "comment", "", "worklog comment")
	fs.StringVar(&account, "account", "", "account key (default: last used on the issue, then the issue's own Account field)")
	fs.StringVar(&start, "start", "", "start time HH:MM (default 09:00)")
	fs.StringVar(&billArg, "billable", "", "billable hours; 0 is non-billable (default: not sent, and Tempo sets it to the hours)")
	fs.StringVar(&planFile, "plan", "", "plan file (JSON), or - for stdin")
	fs.BoolVar(&force, "force", false, "when applying, allow approved/submitted periods")
	fs.BoolVar(&apply, "apply", false, "write the worklogs (default: dry run)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("tempo log: unexpected argument " + pos[0])
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	var entries []planEntry
	if planFile != "" {
		for _, n := range singleFlags {
			if set[n] {
				return usageError("tempo log: --plan cannot be combined with --" + n)
			}
		}
		r := os.Stdin
		if planFile != "-" {
			f, err := os.Open(planFile)
			if err != nil {
				return err
			}
			defer f.Close()
			r = f
		}
		entries, err = decodePlanEntries(r)
		if err != nil {
			return usageError("tempo log: " + err.Error())
		}
	} else {
		for _, n := range []string{"issue", "date", "hours"} {
			if !set[n] {
				return usageError("tempo log: --" + n + " is required (or use --plan)")
			}
		}
		e := planEntry{Date: date, Issue: issue, Comment: comment, Account: account, Start: start}
		if hoursArg == "fill" {
			e.Hours = hours{Fill: true}
		} else {
			h, err := strconv.ParseFloat(hoursArg, 64)
			if err != nil {
				return usageError(fmt.Sprintf(`tempo log: --hours must be a number or "fill", got %q`, hoursArg))
			}
			sec, err := secondsOf(h)
			if err != nil {
				return usageError("tempo log: --hours: " + err.Error())
			}
			e.Hours = hours{Seconds: sec}
		}
		if set["billable"] {
			b, err := strconv.ParseFloat(billArg, 64)
			if err != nil {
				return usageError(fmt.Sprintf("tempo log: --billable must be a number, got %q", billArg))
			}
			e.Billable = &b
		}
		entries = []planEntry{e}
	}
	if len(entries) == 0 {
		return usageError("tempo log: plan has no entries")
	}
	for i := range entries {
		if err := normaliseEntry(&entries[i]); err != nil {
			return usageError("tempo log: " + err.Error())
		}
	}

	cl, err := c.client()
	if err != nil {
		return err
	}
	p, err := buildLogPlan(cl, entries, force, apply)
	if err != nil {
		return err
	}
	if !apply || len(p.errors) > 0 {
		if err := p.printDryRun(c); err != nil {
			return err
		}
		if n := len(p.errors); n > 0 {
			return fmt.Errorf("%d error(s) in the plan, nothing written", n)
		}
		if len(p.resolved) == 0 {
			fmt.Fprintf(stderr, "nothing to do: %d already logged\n", len(p.skipped))
		} else {
			dryRunHint()
		}
		return nil
	}
	for _, w := range p.warnings {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	return p.apply(c, cl)
}

// normaliseEntry checks the parts of an entry that need no server and puts them
// in canonical form (upper-case issue key, HH:MM start).
func normaliseEntry(e *planEntry) error {
	e.Issue = strings.ToUpper(strings.TrimSpace(e.Issue))
	if e.Issue == "" {
		return errors.New("an entry has no issue")
	}
	if !validDate(e.Date) {
		return fmt.Errorf("%s: date must be YYYY-MM-DD, got %q", e.Issue, e.Date)
	}
	if !e.Hours.Fill && e.Hours.Seconds <= 0 {
		return fmt.Errorf("%s %s: hours is required (a number or \"fill\")", e.Date, e.Issue)
	}
	if e.Start != "" {
		t, err := time.Parse("15:04", e.Start)
		if err != nil {
			return fmt.Errorf("%s %s: start must be HH:MM, got %q", e.Date, e.Issue, e.Start)
		}
		e.Start = t.Format("15:04")
	}
	if e.Billable != nil && (math.IsNaN(*e.Billable) || math.IsInf(*e.Billable, 0) || *e.Billable < 0 || *e.Billable*3600 > math.MaxInt32) {
		return fmt.Errorf("%s %s: billable must be 0 or more hours, got %v", e.Date, e.Issue, *e.Billable)
	}
	return nil
}

// logPlan is a fully resolved and checked plan, ready to print or write.
type logPlan struct {
	me       who
	res      planResult
	resolved []planEntry
	issues   map[string]client.TempoIssue // by canonical key
	skipped  []skip
	warnings []string
	errors   []string
}

func addDays(date string, n int) string {
	t, _ := time.Parse("2006-01-02", date)
	return t.AddDate(0, 0, n).Format("2006-01-02")
}

// buildLogPlan runs the shared pipeline for single and --plan mode. It sends
// only reads. Problems with the plan itself land in p.errors; a failing
// request is returned.
func buildLogPlan(cl *client.Client, entries []planEntry, force, apply bool) (*logPlan, error) {
	p := &logPlan{issues: map[string]client.TempoIssue{}}
	me, err := whoami(cl, "")
	if err != nil {
		return nil, err
	}
	p.me = me
	// Resolve every issue once: its numeric id, canonical key, project and own
	// Account. Entries are then keyed by the canonical key.
	canon := map[string]string{}
	var inKeys []string
	for _, e := range entries {
		if _, ok := canon[e.Issue]; !ok {
			canon[e.Issue] = ""
			inKeys = append(inKeys, e.Issue)
		}
	}
	sort.Strings(inKeys)
	for _, k := range inKeys {
		ti, err := cl.TempoIssue(k)
		if err != nil {
			return nil, err
		}
		canon[k] = ti.Key
		p.issues[ti.Key] = ti
	}
	for i := range entries {
		entries[i].Issue = canon[entries[i].Issue]
		entries[i].issueID = p.issues[entries[i].Issue].ID
	}
	minD, maxD := entries[0].Date, entries[0].Date
	for _, e := range entries {
		if e.Date < minD {
			minD = e.Date
		}
		if e.Date > maxD {
			maxD = e.Date
		}
	}
	sched, err := cl.Schedule(me.ID, addDays(minD, -7), addDays(maxD, 7))
	if err != nil {
		return nil, err
	}
	existing, err := cl.SearchWorklogs(client.WorklogQuery{From: minD, To: maxD, AuthorIDs: []string{me.ID}})
	if err != nil {
		return nil, err
	}
	if err := fillIssues(cl, existing); err != nil {
		return nil, err
	}
	today := now().In(me.Loc)
	lastByID, lastBooked, err := lookback(cl, me.ID, today)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(p.issues))
	for k := range p.issues {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	allowed := map[string][]string{}
	selected := map[string]string{}
	status := map[string]string{}
	last := map[string]string{}
	for _, k := range keys {
		ti := p.issues[k]
		last[k] = lastByID[ti.ID]
		accts, err := cl.Accounts(ti)
		if err != nil {
			return nil, fmt.Errorf("accounts of %s: %w", k, err)
		}
		list := []string{}
		for _, a := range accts {
			status[a.Key] = a.Status
			if a.Status != "" && a.Status != "OPEN" {
				continue // listed by Tempo, but never allowed by default
			}
			list = append(list, a.Key)
			if a.Selected {
				selected[k] = a.Key
			}
		}
		allowed[k] = list
	}

	missing := map[string]bool{}
	closedSeen := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Account != "":
			e.src = "flag"
		case last[e.Issue] != "" && !cl.IsClosedAccount(last[e.Issue]):
			e.Account, e.src = last[e.Issue], "last-used"
		case selected[e.Issue] != "":
			e.Account, e.src = selected[e.Issue], "issue default"
		default:
			e.src = "none"
			if !missing[e.Issue] {
				missing[e.Issue] = true
				p.warnings = append(p.warnings, fmt.Sprintf("%s: no account, sent without one; Tempo may reject it at --apply", e.Issue))
			}
		}
		if e.Account != "" && e.src == "flag" && cl.IsClosedAccount(e.Account) && !closedSeen[e.Account] {
			closedSeen[e.Account] = true
			p.warnings = append(p.warnings, closedWarning(e.Account, status[e.Account]))
		}
		if e.Start == "" {
			e.Start = defaultStart
		}
	}

	res, err := planAll(entries, planCtx{Schedule: sched, Existing: existing, Today: today.Format("2006-01-02"),
		LastBooked: lastBooked, Allowed: allowed})
	if err != nil {
		return nil, err
	}
	p.res = res
	p.errors = append(p.errors, res.Errors...)
	p.resolved = res.Resolved()
	for _, d := range res.Days {
		p.warnings = append(p.warnings, d.Warnings...)
		p.skipped = append(p.skipped, d.Skipped...)
	}
	for _, e := range p.resolved {
		if e.Billable != nil && *e.Billable*3600 > float64(e.Hours.Seconds) {
			p.warnings = append(p.warnings, fmt.Sprintf("%s %s: billable %sh exceeds the %s logged", e.Date, e.Issue,
				strconv.FormatFloat(*e.Billable, 'f', -1, 64), fmtHM(e.Hours.Seconds)))
		}
	}

	// Approval.
	var dates []string
	for _, e := range p.resolved {
		dates = append(dates, e.Date)
	}
	aw, ae, err := approvalCheck(cl, me.ID, dates, force, apply)
	if err != nil {
		return nil, err
	}
	p.warnings = append(p.warnings, aw...)
	p.errors = append(p.errors, ae...)
	return p, nil
}

// approvalCheck checks the approval periods containing dates: only an OPEN
// period may be written to. Any other status is a warning in a dry run and an
// error at --apply unless force. One request pair per distinct period.
func approvalCheck(cl *client.Client, accountID string, dates []string, force, apply bool) (warnings, errs []string, err error) {
	sorted := append([]string(nil), dates...)
	sort.Strings(sorted)
	type span struct{ from, to string }
	var spans []span
	for _, d := range sorted {
		covered := false
		for _, s := range spans {
			covered = covered || (s.from <= d && d <= s.to)
		}
		if covered {
			continue
		}
		ap, err := cl.Approval(accountID, d)
		if err != nil {
			return nil, nil, fmt.Errorf("approval period of %s: %w", d, err)
		}
		s := span{ap.From, ap.To}
		spans = append(spans, s)
		if ap.Status == "OPEN" {
			continue
		}
		msg := fmt.Sprintf("approval: period %s..%s is %s", ap.From, ap.To, orDefault(ap.Status, "unknown"))
		if apply && !force {
			errs = append(errs, msg+", pass --force to write anyway")
		} else {
			warnings = append(warnings, msg)
		}
	}
	return warnings, errs, nil
}

type acctOut struct {
	Issue   string `json:"issue"`
	Account string `json:"account"`
	Source  string `json:"source"`
}

type skipOut struct {
	Entry planEntry `json:"entry"`
	ID    int       `json:"id"`
	Note  string    `json:"note"`
}

type dayOut struct {
	Date     string    `json:"date"`
	Logged   float64   `json:"logged"`
	New      float64   `json:"new"`
	Required float64   `json:"required"`
	Accounts []acctOut `json:"accounts"`
}

func (p *logPlan) dayOuts() []dayOut {
	out := []dayOut{}
	for _, d := range p.res.Days {
		o := dayOut{Date: d.Date, Logged: hoursOf(d.Logged), New: hoursOf(d.New), Required: hoursOf(d.Required), Accounts: []acctOut{}}
		seen := map[acctOut]bool{}
		for _, e := range d.Resolved {
			a := acctOut{e.Issue, e.Account, e.src}
			if !seen[a] {
				seen[a] = true
				o.Accounts = append(o.Accounts, a)
			}
		}
		out = append(out, o)
	}
	return out
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// printDryRun prints what would be written. Text goes to stdout with the
// warnings and errors on stderr; --json is one object on stdout whose
// "entries" can be fed back to --plan.
func (p *logPlan) printDryRun(c *common) error {
	if c.json {
		entries := p.resolved
		if entries == nil {
			entries = []planEntry{}
		}
		skipped := []skipOut{}
		for _, s := range p.skipped {
			skipped = append(skipped, skipOut{s.Entry, s.ID, s.Note})
		}
		s, err := encodeJSON(map[string]any{"entries": entries, "days": p.dayOuts(), "skipped": skipped,
			"warnings": nonNil(p.warnings), "errors": nonNil(p.errors)})
		if err != nil {
			return err
		}
		fmt.Println(s)
		return nil
	}
	for _, d := range p.res.Days {
		fmt.Printf("%s %s→%s (+%s) / %s\n", d.Date, hoursText(d.Logged), hoursText(d.Logged+d.New), hoursText(d.New), hoursText(d.Required))
		for _, e := range d.Resolved {
			acct := e.Account
			if acct == "" {
				acct = "-"
			}
			fmt.Printf("  %s\t%s\t%s(%s)\t%s\n", e.Issue, hoursText(e.Hours.Seconds), acct, e.src, commentCell(e.Comment))
		}
	}
	for _, s := range p.skipped {
		h := "fill"
		if !s.Entry.Hours.Fill {
			h = hoursText(s.Entry.Hours.Seconds)
		}
		fmt.Printf("skip\t%s\t%s\t%s\t%s\n", s.Entry.Date, s.Entry.Issue, h, s.Note)
	}
	for _, w := range p.warnings {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	for i, e := range capLines(p.errors) {
		if i < maxErrLines {
			e = "error: " + e
		}
		fmt.Fprintln(stderr, e)
	}
	fmt.Fprintln(stderr, "note: account allocation is checked by Tempo at create time")
	return nil
}

// newWorklog builds the create body for a resolved entry.
func newWorklog(worker string, issueID int64, attrKey string, e planEntry) client.NewWorklog {
	w := client.NewWorklog{
		IssueID:          issueID,
		AuthorAccountID:  worker,
		StartDate:        e.Date,
		StartTime:        e.Start + ":00",
		TimeSpentSeconds: e.Hours.Seconds,
		Description:      e.Comment,
	}
	if e.Account != "" {
		w.Attributes = []client.Attribute{{Key: attrKey, Value: e.Account}}
	}
	if e.Billable != nil {
		b := int(math.Round(*e.Billable * 3600))
		w.BillableSeconds = &b
	}
	return w
}

// apply writes the resolved entries in order and stops at the first failure.
func (p *logPlan) apply(c *common, cl *client.Client) error {
	if len(p.resolved) == 0 {
		return nothingToDo(c, fmt.Sprintf("%d already logged", len(p.skipped)))
	}
	attrKey := ""
	for _, e := range p.resolved {
		if e.Account != "" {
			var err error
			if attrKey, err = cl.AccountAttrKey(); err != nil {
				return err
			}
			break
		}
	}
	ids := []int{}
	for i, e := range p.resolved {
		w, err := cl.CreateWorklog(newWorklog(p.me.ID, p.issues[e.Issue].ID, attrKey, e))
		if err != nil {
			if c.json {
				s, jerr := encodeJSON(map[string]any{"created": ids, "failed": e})
				if jerr != nil {
					return jerr
				}
				fmt.Println(s)
			} else {
				fmt.Println(summary(len(ids), len(p.resolved), ids))
			}
			return fmt.Errorf("%s %s %sh failed (%d of %d written): %w", e.Date, e.Issue, hoursText(e.Hours.Seconds), i, len(p.resolved), err)
		}
		if w.ID != 0 {
			ids = append(ids, w.ID)
		}
	}
	return done(c, map[string]any{"created": ids}, summary(len(p.resolved), len(p.resolved), ids))
}

func summary(n, total int, ids []int) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.Itoa(id)
	}
	head := fmt.Sprintf("logged %d worklog%s", n, map[bool]string{true: "", false: "s"}[n == 1])
	if n != total {
		head = fmt.Sprintf("logged %d of %d worklogs", n, total)
	}
	if len(s) == 0 {
		return head
	}
	return head + ": " + strings.Join(s, ", ")
}

// closedWarning words the warning for an explicit account that isn't OPEN;
// status is empty when it isn't at hand.
func closedWarning(account, status string) string {
	if status == "" || status == "OPEN" {
		return fmt.Sprintf("account %s is not OPEN; Tempo may reject it at --apply", account)
	}
	return fmt.Sprintf("account %s is %s, not OPEN; Tempo may reject it at --apply", account, status)
}
