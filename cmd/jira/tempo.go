package main

import (
	"flag"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

// now is the clock; tests pin it.
var now = time.Now

func cmdTempo(args []string) error {
	if err := checkGroup("tempo", args); err != nil {
		return err
	}
	rest := args[1:]
	switch args[0] {
	case "list":
		return tempoList(rest)
	case "day":
		return tempoDay(rest)
	case "period":
		return tempoPeriod(rest)
	case "accounts":
		return tempoAccounts(rest)
	case "log":
		return tempoLog(rest)
	case "edit":
		return tempoEdit(rest)
	case "delete":
		return tempoDelete(rest)
	}
	return unknownSub("tempo", args[0])
}

// who is the Tempo worker: the Jira accountId and the time zone of the
// current user's Jira profile, in which Tempo's local times and "today" are
// meant (also with --user, as before).
type who struct {
	ID   string
	Name string
	Loc  *time.Location
}

// whoami resolves the worker. A missing Tempo token fails first, before any
// request. It always calls Myself for the time zone; the worker is the current
// user unless spec names someone else (me, accountId, email or name).
func whoami(cl *client.Client, spec string) (who, error) {
	if err := cl.RequireTempo(); err != nil {
		return who{}, err
	}
	me, err := cl.Myself()
	if err != nil {
		return who{}, err
	}
	u := userOf(me)
	if spec != "" {
		if u, err = resolveUser(cl, spec, userScope{}); err != nil {
			return who{}, err
		}
	}
	if u.AccountID == "" {
		return who{}, fmt.Errorf("no accountId found for %q", orDefault(spec, "the current user"))
	}
	w := who{ID: u.AccountID, Name: orDefault(u.DisplayName, u.AccountID)}
	w.Loc = userZone(me)
	return w, nil
}

// userZone is the time zone of a Jira profile (myself), or the local one,
// with a warning, when it is missing or unknown.
func userZone(me map[string]any) *time.Location {
	loc, err := time.LoadLocation(str(me, "timeZone"))
	if err != nil {
		fmt.Fprintln(stderr, "warning: using local time zone")
		return time.Local
	}
	return loc
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// weekOf returns the Monday and Sunday of t's week, in t's own location.
func weekOf(t time.Time) (from, to string) {
	back := (int(t.Weekday()) + 6) % 7
	mon := time.Date(t.Year(), t.Month(), t.Day()-back, 0, 0, 0, 0, t.Location())
	sun := time.Date(mon.Year(), mon.Month(), mon.Day()+6, 0, 0, 0, 0, t.Location())
	return mon.Format("2006-01-02"), sun.Format("2006-01-02")
}

// rangeFlags registers --from and --to. The returned func resolves them for a
// zone: a missing side defaults to that side of the current week there.
func rangeFlags(fs *flag.FlagSet) func(loc *time.Location) (from, to string, err error) {
	var from, to string
	fs.StringVar(&from, "from", "", "first day, YYYY-MM-DD (default: Monday of this week)")
	fs.StringVar(&to, "to", "", "last day, YYYY-MM-DD (default: Sunday of this week)")
	return func(loc *time.Location) (string, string, error) {
		for _, f := range []struct{ name, v string }{{"--from", from}, {"--to", to}} {
			if f.v != "" && !validDate(f.v) {
				return "", "", usageError(fmt.Sprintf("%s must be YYYY-MM-DD, got %q", f.name, f.v))
			}
		}
		wf, wt := weekOf(now().In(loc))
		f, t := orDefault(from, wf), orDefault(to, wt)
		if f > t {
			return "", "", usageError(fmt.Sprintf("--from %s is after --to %s", f, t))
		}
		return f, t, nil
	}
}

// hoursText prints seconds as decimal hours: 8, 1.5, 0.25.
func hoursText(sec int) string {
	return strconv.FormatFloat(float64(sec)/3600, 'f', -1, 64)
}

func hoursOf(sec int) float64 { return float64(sec) / 3600 }

// commentCell makes a worklog comment fit one table cell: line breaks become
// " ⏎ ", tabs (which would break the TSV) become spaces, and it is cut to 80
// runes, the last being "…". Not str(): that collapses the newlines this converts.
func commentCell(s string) string {
	s, _ = commentCellCut(s)
	return s
}

// commentCellCut is commentCell that also says whether it cut the comment.
func commentCellCut(s string) (string, bool) {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", " ").Replace(s)
	s = strings.ReplaceAll(s, "\n", " ⏎ ")
	return truncRunes(s, cutWidth)
}

// cutWidth is the longest value a text view shows, "…" included.
const cutWidth = 80

// truncRunes keeps at most n runes; when it has to cut, the last of the n is
// "…". The bool says whether it cut.
func truncRunes(s string, n int) (string, bool) {
	i := 0
	for pos := range s {
		if i == n-1 && len([]rune(s)) > n {
			return s[:pos] + "…", true
		}
		i++
	}
	return s, false
}

// noteCut says once, on stderr, how many values a text view cut.
func noteCut(n int) {
	if n > 0 {
		fmt.Fprintf(stderr, "note: %d values cut to %d chars; --json shows them whole\n", n, cutWidth)
	}
}

// startOf is a worklog's start as "2026-10-01 09:00".
func startOf(w client.Worklog) string {
	return strings.TrimSpace(w.StartDate + " " + cut(w.StartTime, 5))
}

func cut(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

// fillIssues sets the issue key and summary of worklogs, which Tempo knows by
// id only, with one Jira search. An issue Jira doesn't return shows as #id.
func fillIssues(cl *client.Client, ws []client.Worklog) error {
	ids := make([]int64, len(ws))
	for i, w := range ws {
		ids[i] = w.IssueID
	}
	info, err := cl.IssueInfos(ids)
	if err != nil {
		return fmt.Errorf("issue keys: %w", err)
	}
	for i := range ws {
		if is, ok := info[ws[i].IssueID]; ok {
			ws[i].Issue.Key, ws[i].Issue.Summary = is.Key, is.Summary
		} else {
			ws[i].Issue.Key = "#" + strconv.FormatInt(ws[i].IssueID, 10)
		}
	}
	return nil
}

// lookback reads the worker's worklogs of the 365 days before today with one
// search: the account of the latest one per issue id, and the date of the
// latest worklog of any kind (empty when there is none).
func lookback(cl *client.Client, accountID string, today time.Time) (last map[int64]string, lastBooked string, err error) {
	ws, err := cl.SearchWorklogs(client.WorklogQuery{
		From:      today.AddDate(0, 0, -365).Format("2006-01-02"),
		To:        today.Format("2006-01-02"),
		AuthorIDs: []string{accountID},
	})
	if err != nil {
		return nil, "", err
	}
	last = map[int64]string{}
	for _, w := range ws { // sorted oldest first, so later ones overwrite
		if w.Account != "" {
			last[w.IssueID] = w.Account
		}
		lastBooked = w.StartDate
	}
	return last, lastBooked, nil
}

// tempoParse parses the flags every read command shares (--user plus whatever
// extra registers) and checks there are no positionals beyond want.
type tempoOpts struct {
	c    *common
	user string
	pos  []string
}

func tempoParse(name string, args []string, wantPos int, extra func(*flag.FlagSet)) (*tempoOpts, error) {
	fs, c := newFlags(name)
	o := &tempoOpts{c: c}
	fs.StringVar(&o.user, "user", "", "me, an accountId, an email or a name (default: you)")
	if extra != nil {
		extra(fs)
	}
	pos, err := parse(fs, args)
	if err != nil {
		return nil, err
	}
	if wantPos == 0 && len(pos) > 0 {
		return nil, usageError(name + ": unexpected argument " + pos[0])
	}
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "user" })
	if set && strings.TrimSpace(o.user) == "" {
		return nil, usageError(name + ": --user is empty; leave the flag out for yourself")
	}
	o.pos = pos
	return o, nil
}

type worklogOut struct {
	ID            int     `json:"id"`
	Started       string  `json:"started"`
	Issue         string  `json:"issue"`
	Summary       string  `json:"summary"`
	Hours         float64 `json:"hours"`
	BillableHours float64 `json:"billableHours,omitempty"`
	Account       string  `json:"account"`
	Comment       string  `json:"comment"`
}

func tempoList(args []string) error {
	var issues multi
	var rng func(*time.Location) (string, string, error)
	o, err := tempoParse("tempo list", args, 0, func(fs *flag.FlagSet) {
		fs.Var(&issues, "issue", "only this issue key (repeatable)")
		rng = rangeFlags(fs)
	})
	if err != nil {
		return err
	}
	if _, _, err := rng(time.UTC); err != nil { // usage errors before any request
		return err
	}
	cl, err := o.c.client()
	if err != nil {
		return err
	}
	me, err := whoami(cl, o.user)
	if err != nil {
		return err
	}
	from, to, err := rng(me.Loc)
	if err != nil {
		return err
	}
	ws, err := cl.SearchWorklogs(client.WorklogQuery{From: from, To: to, AuthorIDs: []string{me.ID}})
	if err != nil {
		return err
	}
	if err := fillIssues(cl, ws); err != nil {
		return err
	}
	if len(issues) > 0 {
		want := map[string]bool{}
		for _, k := range issues {
			want[strings.ToUpper(k)] = true
		}
		kept := ws[:0]
		for _, w := range ws {
			if want[strings.ToUpper(w.Issue.Key)] {
				kept = append(kept, w)
			}
		}
		ws = kept
	}
	if o.c.json {
		out := make([]worklogOut, len(ws))
		for i, w := range ws {
			out[i] = worklogOut{w.ID, startOf(w), w.Issue.Key, w.Issue.Summary, hoursOf(w.Seconds),
				billableOut(w), w.Account, w.Comment}
		}
		return o.c.printJSON(out)
	}
	rows := make([][]string, len(ws))
	cuts := 0
	for i, w := range ws {
		cm, cutIt := commentCellCut(w.Comment)
		if cutIt {
			cuts++
		}
		rows[i] = []string{strconv.Itoa(w.ID), w.StartDate, w.Issue.Key, hoursText(w.Seconds), w.Account, cm}
	}
	table([]string{"ID", "DATE", "ISSUE", "HOURS", "ACCOUNT", "COMMENT"}, rows)
	noteCut(cuts)
	return nil
}

// billableOut is the billable hours, left out when they equal the time spent.
func billableOut(w client.Worklog) float64 {
	if w.BillableSeconds == w.Seconds {
		return 0
	}
	return hoursOf(w.BillableSeconds)
}

func tempoDay(args []string) error {
	var rng func(*time.Location) (string, string, error)
	o, err := tempoParse("tempo day", args, 0, func(fs *flag.FlagSet) { rng = rangeFlags(fs) })
	if err != nil {
		return err
	}
	if _, _, err := rng(time.UTC); err != nil {
		return err
	}
	cl, err := o.c.client()
	if err != nil {
		return err
	}
	me, err := whoami(cl, o.user)
	if err != nil {
		return err
	}
	from, to, err := rng(me.Loc)
	if err != nil {
		return err
	}
	sched, err := cl.Schedule(me.ID, from, to)
	if err != nil {
		return err
	}
	ws, err := cl.SearchWorklogs(client.WorklogQuery{From: from, To: to, AuthorIDs: []string{me.ID}})
	if err != nil {
		return err
	}
	logged := map[string]int{}
	for _, w := range ws {
		logged[w.StartDate] += w.Seconds
	}
	type dayOut struct {
		Date      string  `json:"date"`
		Type      string  `json:"type"`
		Required  float64 `json:"required"`
		Logged    float64 `json:"logged"`
		Remaining float64 `json:"remaining"`
	}
	out := make([]dayOut, len(sched))
	rows := make([][]string, len(sched))
	for i, d := range sched {
		typ := orDefault(d.Holiday, d.Type)
		l := logged[d.Date]
		out[i] = dayOut{d.Date, typ, hoursOf(d.RequiredSeconds), hoursOf(l), hoursOf(d.RequiredSeconds - l)}
		rows[i] = []string{d.Date, typ, hoursText(d.RequiredSeconds), hoursText(l), hoursText(d.RequiredSeconds - l)}
	}
	if o.c.json {
		return o.c.printJSON(out)
	}
	table([]string{"DATE", "TYPE", "REQUIRED", "LOGGED", "REMAINING"}, rows)
	return nil
}

func tempoPeriod(args []string) error {
	var date string
	o, err := tempoParse("tempo period", args, 0, func(fs *flag.FlagSet) {
		fs.StringVar(&date, "date", "", "show the period containing this day, YYYY-MM-DD (default: today)")
	})
	if err != nil {
		return err
	}
	if date != "" && !validDate(date) {
		return usageError(fmt.Sprintf("--date must be YYYY-MM-DD, got %q", date))
	}
	cl, err := o.c.client()
	if err != nil {
		return err
	}
	me, err := whoami(cl, o.user)
	if err != nil {
		return err
	}
	if date == "" {
		date = now().In(me.Loc).Format("2006-01-02")
	}
	ap, err := cl.Approval(me.ID, date)
	if err != nil {
		return err
	}
	if o.c.raw {
		return o.c.printJSON(ap.Raw)
	}
	m := map[string]any{
		"period":   ap.From + ".." + ap.To,
		"status":   ap.Status,
		"worked":   hoursOf(ap.SpentSeconds),
		"required": hoursOf(ap.RequiredSeconds),
	}
	if o.c.json {
		return o.c.printJSON(m)
	}
	kv(m, "period", "status", "worked", "required")
	return nil
}

func tempoAccounts(args []string) error {
	var all bool
	o, err := tempoParse("tempo accounts", args, 1, func(fs *flag.FlagSet) {
		fs.BoolVar(&all, "all", false, "also list accounts that are not OPEN, with their STATUS")
	})
	if err != nil {
		return err
	}
	if err := needArgs(o.pos, 1, "tempo accounts KEY [--user U] [--all]"); err != nil {
		return err
	}
	cl, err := o.c.client()
	if err != nil {
		return err
	}
	me, err := whoami(cl, o.user)
	if err != nil {
		return err
	}
	ti, err := cl.TempoIssue(strings.ToUpper(o.pos[0]))
	if err != nil {
		return err
	}
	accts, err := cl.Accounts(ti)
	if err != nil {
		return err
	}
	last, _, err := lookback(cl, me.ID, now().In(me.Loc))
	if err != nil {
		return err
	}
	isOpen := func(a client.Account) bool { return a.Status == "" || a.Status == "OPEN" }
	hidden := 0
	var shown []client.Account
	for _, a := range accts {
		if all || isOpen(a) {
			shown = append(shown, a)
		} else {
			hidden++
		}
	}
	if all { // OPEN first, then by key
		sort.SliceStable(shown, func(i, j int) bool {
			if oi, oj := isOpen(shown[i]), isOpen(shown[j]); oi != oj {
				return oi
			}
			return shown[i].Key < shown[j].Key
		})
	}
	type acctOut struct {
		Key      string `json:"key"`
		Name     string `json:"name"`
		Status   string `json:"status,omitempty"`
		Selected bool   `json:"selected,omitempty"`
		Last     bool   `json:"last,omitempty"`
		Global   bool   `json:"global,omitempty"`
	}
	out := make([]acctOut, len(shown))
	rows := make([][]string, len(shown))
	for i, a := range shown {
		isLast := last[ti.ID] == a.Key
		sel := a.Selected && isOpen(a)
		st := ""
		if all {
			st = orDefault(a.Status, "OPEN")
		}
		out[i] = acctOut{a.Key, a.Name, st, sel, isLast, a.Global}
		if all {
			rows[i] = []string{a.Key, a.Name, st, yes(sel), yes(isLast)}
		} else {
			rows[i] = []string{a.Key, a.Name, yes(sel), yes(isLast)}
		}
	}
	if hidden > 0 {
		fmt.Fprintf(stderr, "more: %d non-OPEN accounts, --all\n", hidden)
	}
	if o.c.json {
		return o.c.printJSON(out)
	}
	if all {
		table([]string{"KEY", "NAME", "STATUS", "DEFAULT", "LAST"}, rows)
	} else {
		table([]string{"KEY", "NAME", "DEFAULT", "LAST"}, rows)
	}
	return nil
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}
