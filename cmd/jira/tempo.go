package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/client"
)

// now is the clock; tests pin it.
var now = time.Now

func cmdTempo(args []string) error {
	if len(args) > 0 {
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
	}
	return usageError("tempo: expected subcommand list, day, period, accounts, log, edit or delete")
}

// who is the Tempo worker: the Jira user key (not always the username) and the
// time zone of the user's Jira profile, in which Tempo's local timestamps and
// "today" are meant.
type who struct {
	Key string
	Loc *time.Location
}

// whoami resolves the worker. It always calls Myself for the time zone; the key
// comes from there too unless username names someone else (looked up via User).
func whoami(cl *client.Client, username string) (who, error) {
	me, err := cl.Myself()
	if err != nil {
		return who{}, err
	}
	w := who{Key: str(me, "key")}
	if username != "" {
		u, err := cl.User(username)
		if err != nil {
			return who{}, err
		}
		w.Key = str(u, "key")
	}
	if w.Key == "" {
		return who{}, fmt.Errorf("no user key found for %q", orDefault(username, "the current user"))
	}
	loc, err := time.LoadLocation(str(me, "timeZone"))
	if err != nil {
		fmt.Fprintln(stderr, "warning: using local time zone")
		loc = time.Local
	}
	w.Loc = loc
	return w, nil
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
// runes. Not str(): that collapses the newlines this converts.
func commentCell(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", " ").Replace(s)
	s = strings.ReplaceAll(s, "\n", " ⏎ ")
	return truncRunes(s, 80)
}

// truncRunes keeps at most n runes, adding "..." when it cut anything.
func truncRunes(s string, n int) string {
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos] + "..."
		}
		i++
	}
	return s
}

// dayOf is the date of a Tempo timestamp ("2026-10-01 09:00:00.000"); minuteOf
// trims it to "2026-10-01 09:00". Neither can use date(), which wants a "T".
func dayOf(started string) string    { return cut(started, 10) }
func minuteOf(started string) string { return cut(started, 16) }

func cut(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

// lastUsed maps issue key to the account of the user's most recent worklog on
// it, from one search over the 365 days before today (no issue filter).
func lastUsed(cl *client.Client, key string, today time.Time) (map[string]string, error) {
	last, _, err := lookback(cl, key, today)
	return last, err
}

// lookback is lastUsed plus the date of the user's latest worklog of any kind
// (empty when there is none), from the same single search.
func lookback(cl *client.Client, key string, today time.Time) (last map[string]string, lastBooked string, err error) {
	ws, err := cl.SearchWorklogs(client.WorklogQuery{
		From:    today.AddDate(0, 0, -365).Format("2006-01-02"),
		To:      today.Format("2006-01-02"),
		Workers: []string{key},
	})
	if err != nil {
		return nil, "", err
	}
	last = map[string]string{}
	for _, w := range ws { // sorted oldest first, so later ones overwrite
		if w.Account != "" {
			last[w.Issue.Key] = w.Account
		}
		lastBooked = dayOf(w.Started)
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
	fs.StringVar(&o.user, "user", "", "username (default: you)")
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
	ws, err := cl.SearchWorklogs(client.WorklogQuery{From: from, To: to, Workers: []string{me.Key}, Issues: issues})
	if err != nil {
		return err
	}
	if o.c.json {
		out := make([]worklogOut, len(ws))
		for i, w := range ws {
			out[i] = worklogOut{w.ID, minuteOf(w.Started), w.Issue.Key, w.Issue.Summary, hoursOf(w.Seconds),
				billableOut(w), w.Account, w.Comment}
		}
		return o.c.printJSON(out)
	}
	rows := make([][]string, len(ws))
	for i, w := range ws {
		rows[i] = []string{strconv.Itoa(w.ID), dayOf(w.Started), w.Issue.Key, hoursText(w.Seconds), w.Account, commentCell(w.Comment)}
	}
	table([]string{"ID", "DATE", "ISSUE", "HOURS", "ACCOUNT", "COMMENT"}, rows)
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
	sched, err := cl.Schedule(me.Key, from, to)
	if err != nil {
		return err
	}
	ws, err := cl.SearchWorklogs(client.WorklogQuery{From: from, To: to, Workers: []string{me.Key}})
	if err != nil {
		return err
	}
	logged := map[string]int{}
	for _, w := range ws {
		logged[dayOf(w.Started)] += w.Seconds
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
		fs.StringVar(&date, "date", "", "show the period containing this day, YYYY-MM-DD (default: current)")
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
	resp, err := cl.Period(me.Key, date)
	if err != nil {
		return err
	}
	if o.c.raw {
		return o.c.printJSON(resp)
	}
	sec := func(k string) any {
		if f, ok := resp[k].(float64); ok {
			return hoursOf(int(f))
		}
		return nil
	}
	m := map[string]any{
		"period":    str(resp, "period", "dateFrom") + ".." + str(resp, "period", "dateTo"),
		"status":    str(resp, "status"),
		"worked":    sec("workedSeconds"),
		"submitted": sec("submittedSeconds"),
		"required":  sec("requiredSeconds"),
	}
	if r := str(resp, "action", "reviewer", "name"); r != "" {
		m["reviewer"] = r
	}
	if o.c.json {
		return o.c.printJSON(m)
	}
	kv(m, "period", "status", "worked", "submitted", "required", "reviewer")
	return nil
}

func tempoAccounts(args []string) error {
	o, err := tempoParse("tempo accounts", args, 1, nil)
	if err != nil {
		return err
	}
	if err := needArgs(o.pos, 1, "tempo accounts KEY [--user U]"); err != nil {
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
	key := strings.ToUpper(o.pos[0]) // worklogs carry the canonical upper-case key
	accts, err := cl.Accounts(key)
	if err != nil {
		return err
	}
	last, err := lastUsed(cl, me.Key, now().In(me.Loc))
	if err != nil {
		return err
	}
	type acctOut struct {
		Key      string `json:"key"`
		Name     string `json:"name"`
		Selected bool   `json:"selected,omitempty"`
		Last     bool   `json:"last,omitempty"`
		Global   bool   `json:"global,omitempty"`
	}
	out := make([]acctOut, len(accts))
	rows := make([][]string, len(accts))
	for i, a := range accts {
		isLast := last[key] == a.Key
		out[i] = acctOut{a.Key, a.Name, a.Selected, isLast, a.Global}
		rows[i] = []string{a.Key, a.Name, yes(a.Selected), yes(isLast)}
	}
	if o.c.json {
		return o.c.printJSON(out)
	}
	table([]string{"KEY", "NAME", "DEFAULT", "LAST"}, rows)
	return nil
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}
