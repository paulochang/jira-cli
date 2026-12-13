package main

import (
	"errors"
	"flag"
	"fmt"
	"reflect"
	"strconv"

	"github.com/paulochang/jira-cli/internal/client"
)

// worklogID parses the one positional ID of tempo edit/delete.
func worklogID(cmd string, pos []string) (int, error) {
	if len(pos) != 1 {
		return 0, usageError("tempo " + cmd + ": expected exactly one worklog ID")
	}
	id, err := strconv.Atoi(pos[0])
	if err != nil || id <= 0 {
		return 0, usageError(fmt.Sprintf("tempo %s: worklog ID must be a positive number, got %q", cmd, pos[0]))
	}
	return id, nil
}

// worklogIDs parses the positional IDs of tempo delete: one or more.
func worklogIDs(cmd string, pos []string) ([]int, error) {
	if len(pos) == 0 {
		return nil, usageError("tempo " + cmd + ": expected one or more worklog IDs")
	}
	ids := make([]int, len(pos))
	for i, p := range pos {
		id, err := strconv.Atoi(p)
		if err != nil || id <= 0 {
			return nil, usageError(fmt.Sprintf("tempo %s: worklog ID must be a positive number, got %q", cmd, p))
		}
		ids[i] = id
	}
	return ids, nil
}

// fetchOwn reads worklog id and refuses someone else's unless force.
func fetchOwn(cl *client.Client, id int, force bool) (who, client.Worklog, error) {
	me, err := whoami(cl, "")
	if err != nil {
		return me, client.Worklog{}, err
	}
	w, err := cl.GetWorklog(id)
	if err != nil {
		return me, w, err
	}
	if w.Author != me.ID && !force {
		return me, w, fmt.Errorf("worklog %d belongs to %s, not to you (%s); pass --force to change it anyway", id, orDefault(w.Author, "someone else"), me.ID)
	}
	ws := []client.Worklog{w}
	if err := fillIssues(cl, ws); err != nil {
		return me, w, err
	}
	return me, ws[0], nil
}

// worklogView is how edit and delete show a worklog.
func worklogView(w client.Worklog) map[string]any {
	return map[string]any{"id": w.ID, "date": w.StartDate, "start": cut(w.StartTime, 5), "issue": w.Issue.Key,
		"hours": hoursOf(w.Seconds), "billable": hoursOf(w.BillableSeconds), "account": w.Account, "comment": w.Comment}
}

// printWorklog prints the view as key: value lines under an optional heading.
func printWorklog(heading string, w client.Worklog, keys ...string) {
	prefix := ""
	if heading != "" {
		fmt.Println(heading + ":")
		prefix = "  "
	}
	v := worklogView(w)
	for _, k := range keys {
		switch k {
		case "hours":
			fmt.Printf("%s%s: %s\n", prefix, k, hoursText(w.Seconds))
		case "billable":
			fmt.Printf("%s%s: %s\n", prefix, k, hoursText(w.BillableSeconds))
		case "comment":
			fmt.Printf("%s%s: %s\n", prefix, k, commentCell(w.Comment))
		default:
			fmt.Printf("%s%s: %v\n", prefix, k, v[k])
		}
	}
}

// checkApproval applies U7 to the worklog's day: warnings on stderr, errors returned.
func checkApproval(cl *client.Client, w client.Worklog, force, apply bool) error {
	warns, errs, err := approvalCheck(cl, w.Author, []string{w.StartDate}, force, apply)
	if err != nil {
		return err
	}
	for _, m := range warns {
		fmt.Fprintln(stderr, "warning: "+m)
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", errs[0])
	}
	return nil
}

func tempoEdit(args []string) error {
	fs, c := newFlags("tempo edit")
	var hoursArg, comment, account string
	var force, apply bool
	fs.StringVar(&hoursArg, "hours", "", "new hours")
	fs.StringVar(&comment, "comment", "", "new comment (may be empty)")
	fs.StringVar(&account, "account", "", "new account key")
	fs.BoolVar(&force, "force", false, "allow someone else's worklog and approved/submitted periods")
	fs.BoolVar(&apply, "apply", false, "write the change (default: dry run)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	id, err := worklogID("edit", pos)
	if err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !set["hours"] && !set["comment"] && !set["account"] {
		return usageError("tempo edit: pass at least one of --hours, --comment, --account")
	}
	newSec := 0
	if set["hours"] {
		h, err := strconv.ParseFloat(hoursArg, 64)
		if err != nil {
			return usageError(fmt.Sprintf("tempo edit: --hours must be a number, got %q", hoursArg))
		}
		if newSec, err = secondsOf(h); err != nil {
			return usageError("tempo edit: --hours: " + err.Error())
		}
	}
	if set["account"] && account == "" {
		return usageError("tempo edit: --account must not be empty")
	}

	cl, err := c.client()
	if err != nil {
		return err
	}
	_, before, err := fetchOwn(cl, id, force)
	if err != nil {
		var nf *client.WorklogNotFoundError
		if errors.As(err, &nf) {
			return fmt.Errorf("worklog %d not found; list them with jira tempo list", id)
		}
		return err
	}
	if err := checkApproval(cl, before, force, apply); err != nil {
		return err
	}
	after := before
	if set["comment"] {
		after.Comment = comment
	}
	if set["account"] {
		after.Account = account
		ti, err := cl.TempoIssue(strconv.FormatInt(before.IssueID, 10)) // by id: the key may be unknown
		if err != nil {
			return err
		}
		accts, err := cl.Accounts(ti)
		if err != nil {
			return fmt.Errorf("accounts of %s: %w", before.Issue.Key, err)
		}
		found, status := false, ""
		for _, a := range accts {
			if a.Key == account {
				status = a.Status
				found = a.Status == "" || a.Status == "OPEN"
			}
		}
		if closed := status != "" && status != "OPEN"; closed || cl.IsClosedAccount(account) {
			fmt.Fprintln(stderr, "warning: "+closedWarning(account, status))
		}
		if !found && !cl.IsClosedAccount(account) {
			fmt.Fprintf(stderr, "warning: account %s is not in the account list of %s\n", account, before.Issue.Key)
		}
	}
	billableFollows := false
	if set["hours"] {
		after.Seconds = newSec
		// Billable that equalled the old hours follows the new hours; any other
		// billable value was set on purpose and stays as read.
		if before.BillableSeconds == before.Seconds {
			after.BillableSeconds = newSec
			billableFollows = newSec != before.Seconds
		}
	}
	if reflect.DeepEqual(before.WriteBody(), after.WriteBody()) {
		return nothingToDo(c, fmt.Sprintf("worklog %d already has these values", id))
	}
	if billableFollows {
		fmt.Fprintln(stderr, "note: billable follows the new hours")
	}
	if newSec > before.Seconds {
		if err := checkRaise(cl, before, after); err != nil {
			return err
		}
	}

	if !apply {
		if err := printEdit(c, id, before, after, nil); err != nil {
			return err
		}
		dryRunHint()
		return nil
	}
	if err := cl.UpdateWorklog(id, after.WriteBody()); err != nil {
		return err
	}
	return printEdit(c, id, before, after, func(v map[string]any) error {
		v["updated"] = id
		return done(c, v, fmt.Sprintf("updated worklog %d", id))
	})
}

// printEdit prints the before and after blocks. With finish set (--apply) the
// JSON form is handed to it, and the text form is followed by its summary.
func printEdit(c *common, id int, before, after client.Worklog, finish func(map[string]any) error) error {
	v := map[string]any{"before": worklogView(before), "after": worklogView(after)}
	if c.json {
		if finish != nil {
			return finish(v)
		}
		s, err := encodeJSON(v)
		if err != nil {
			return err
		}
		fmt.Println(s)
		return nil
	}
	keys := []string{"id", "date", "start", "issue", "hours", "billable", "account", "comment"}
	printWorklog("before", before, keys...)
	printWorklog("after", after, keys...)
	if finish != nil {
		return finish(v)
	}
	return nil
}

// checkRaise runs the duplicate check and the warnings (such as going over
// the day's required hours) for an edit that raises the hours: the edited
// entry is the only planned entry, and the worklog itself is not counted
// among the existing ones.
func checkRaise(cl *client.Client, before, after client.Worklog) error {
	date := before.StartDate
	sched, err := cl.Schedule(before.Author, addDays(date, -7), addDays(date, 7))
	if err != nil {
		return err
	}
	required, dayType, noSched := requiredOn(sched, date)
	all, err := cl.SearchWorklogs(client.WorklogQuery{From: date, To: date, AuthorIDs: []string{before.Author}})
	if err != nil {
		return err
	}
	if err := fillIssues(cl, all); err != nil {
		return err
	}
	var others []client.Worklog
	for _, o := range all {
		if o.ID != before.ID {
			others = append(others, o)
		}
	}
	e := planEntry{issueID: after.IssueID, Date: date, Issue: after.Issue.Key, Hours: hours{Seconds: after.Seconds}, Comment: after.Comment, Account: after.Account}
	res, err := planDay(dayInput{Date: date, Required: required, DayType: dayType, NoSchedule: noSched, Existing: others}, []planEntry{e})
	if err != nil {
		return err
	}
	if len(res.Skipped) > 0 {
		return fmt.Errorf("the edited worklog would duplicate worklog %d (same issue, comment and hours)", res.Skipped[0].ID)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	return nil
}

func tempoDelete(args []string) error {
	fs, c := newFlags("tempo delete")
	var force, apply bool
	fs.BoolVar(&force, "force", false, "allow someone else's worklog and approved/submitted periods")
	fs.BoolVar(&apply, "apply", false, "delete the worklogs (default: dry run)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	ids, err := worklogIDs("delete", pos)
	if err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	// A failure on one worklog is reported and the rest still run. JSON is the
	// object for one ID, an array for several.
	var views []any
	failed, planned := 0, 0
	for _, id := range ids {
		v, err := deleteOne(cl, c, id, force, apply)
		var nf *client.WorklogNotFoundError
		switch {
		case errors.As(err, &nf): // gone already: a retry is safe
			reason := fmt.Sprintf("worklog %d not found (already deleted?)", id)
			fmt.Fprintln(stderr, "nothing to do: "+reason)
			nv := nothingToDoView(reason)
			nv["id"] = id
			views = append(views, nv)
			continue
		case err != nil:
			if len(ids) == 1 {
				return err
			}
			batchError(strconv.Itoa(id), err)
			failed++
			continue
		}
		planned++
		views = append(views, v)
	}
	if c.json {
		var out any = views
		if len(views) == 1 {
			out = views[0]
		}
		if len(views) > 0 {
			s, err := encodeJSON(out)
			if err != nil {
				return err
			}
			fmt.Println(s)
		}
	}
	if !apply && planned > 0 {
		dryRunHint()
	}
	if failed > 0 {
		return batchFailed{failed}
	}
	return nil
}

// deleteOne checks one worklog and deletes it (or, without apply, says it
// would). It returns the JSON view and prints the text line.
func deleteOne(cl *client.Client, c *common, id int, force, apply bool) (map[string]any, error) {
	_, w, err := fetchOwn(cl, id, force)
	if err != nil {
		return nil, err
	}
	if err := checkApproval(cl, w, force, apply); err != nil {
		return nil, err
	}
	v := worklogView(w)
	delete(v, "start")
	delete(v, "billable")
	line := fmt.Sprintf("worklog %d: %s %s %sh %s", id, w.StartDate, w.Issue.Key, hoursText(w.Seconds), commentCell(w.Comment))
	if !apply {
		v["dryRun"] = true
		if !c.json {
			fmt.Println("would delete " + line)
		}
		return v, nil
	}
	if err := cl.DeleteWorklog(id); err != nil {
		return nil, err
	}
	v["deleted"] = id
	if !c.json {
		fmt.Println("deleted " + line)
	}
	return v, nil
}
