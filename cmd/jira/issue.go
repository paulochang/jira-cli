package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/paulochang/jira-cli/internal/client"
)

// splitFields parses a comma-separated field list.
func splitFields(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func cmdIssue(args []string) error {
	if err := checkGroup("issue", args); err != nil {
		return err
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return issueList(rest)
	case "view":
		return issueView(rest)
	case "create":
		return issueCreate(rest)
	case "fields":
		return issueFields(rest)
	case "comment":
		return issueComment(rest)
	case "transition":
		return issueTransition(rest)
	case "assign":
		return issueAssign(rest)
	case "attach":
		return issueAttach(rest)
	case "attachments":
		return issueAttachments(rest)
	case "changelog":
		return issueChangelog(rest)
	}
	return unknownSub("issue", sub)
}

func issueList(args []string) error {
	fs, c := newFlags("issue list")
	jql := fs.String("jql", "", "JQL query")
	limit := fs.Int("limit", 50, "max issues (default 50, 0 = all)")
	fieldsFlag := fs.String("fields", "", "comma-separated Jira fields to show as columns after KEY (default status,assignee,summary)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("issue list: unexpected argument " + pos[0])
	}
	if *jql == "" {
		return usageError("issue list: --jql is required")
	}
	if *limit < 0 {
		return usageError("--limit must be >= 0")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	fields := splitFields(*fieldsFlag)
	custom := len(fields) > 0
	if !custom {
		fields = []string{"summary", "status", "assignee"}
	}
	res, err := cl.Search(*jql, fields, *limit)
	if err != nil {
		return err
	}
	if !c.raw { // --raw keeps the markup untouched
		all := make([]any, len(res.Issues))
		for i, is := range res.Issues {
			all[i] = is.Fields
		}
		expandMentions(cl, all) // one lookup for the whole list
	}
	if c.json {
		defer printMore(moreHint(len(res.Issues), 0, res.More))
		return c.printJSON(res)
	}
	if custom {
		rows := make([][]string, len(res.Issues))
		for i, is := range res.Issues {
			rows[i] = []string{is.Key}
			for _, name := range fields {
				rows[i] = append(rows[i], orDash(date(listCell(name, is.Fields[name]))))
			}
		}
		table(append([]string{"KEY"}, fields...), rows)
		if res.More {
			printMore(moreHint(len(res.Issues), 0, res.More))
		}
		return nil
	}
	rows := make([][]string, len(res.Issues))
	for i, is := range res.Issues {
		f := map[string]any{"f": is.Fields}
		rows[i] = []string{is.Key, str(f, "f", "status", "name"),
			orDash(str(f, "f", "assignee", "displayName")), str(f, "f", "summary")}
	}
	table([]string{"KEY", "STATUS", "ASSIGNEE", "SUMMARY"}, rows)
	if res.More {
		printMore(moreHint(len(res.Issues), 0, res.More))
	}
	return nil
}

// listCell renders a field as one table cell: whitespace collapsed to single
// spaces, and the entries of a compound list (comments, links, ...) joined
// with " | " so their boundaries survive.
func listCell(name string, v any) string {
	if es := entries(v); es != nil {
		for i, e := range es {
			es[i] = strings.Join(strings.Fields(e), " ")
		}
		return strings.Join(es, " | ")
	}
	return strings.Join(strings.Fields(flatField(name, v)), " ")
}

func issueView(args []string) error {
	fs, c := newFlags("issue view")
	fieldsFlag := fs.String("fields", "", "comma-separated Jira field names to fetch and show (e.g. summary,status,customfield_10010)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue view KEY"); err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	fields := splitFields(*fieldsFlag)
	custom := len(fields) > 0
	if !custom && !c.raw {
		fields = []string{"summary", "issuetype", "status", "priority", "assignee", "reporter", "updated", "labels", "parent", "subtasks", "issuelinks", "description", "comment", "attachment"}
	}
	m, err := cl.GetIssueFields(pos[0], fields)
	if err != nil {
		return err
	}
	// Default view: keep only the counts of comments and attachments, so the
	// bodies are neither printed nor sent through the mention lookup.
	commentCount, attachmentCount := 0, 0
	if !custom && !c.raw {
		commentCount, attachmentCount = takeCounts(m)
	}
	if !c.raw {
		expandMentions(cl, m)
	}
	if c.json {
		if commentCount > 0 {
			m["commentCount"] = commentCount
		}
		if attachmentCount > 0 {
			m["attachmentCount"] = attachmentCount
		}
		return c.printJSON(m)
	}
	f := func(path ...string) string { return str(m, append([]string{"fields"}, path...)...) }
	row := func(k, v string) {
		if v != "" {
			fmt.Printf("%s: %s\n", k, v)
		}
	}
	row("Key", str(m, "key"))
	if custom {
		for _, name := range fields {
			val := get(m, "fields", name)
			if es := entries(val); es != nil { // like Subtasks/Links: one indented block
				fmt.Printf("%s:\n", name)
				for _, e := range es {
					for i, l := range strings.Split(e, "\n") {
						switch {
						case i == 0:
							fmt.Printf("  %s\n", l)
						case l == "": // no trailing whitespace on blank lines
							fmt.Println()
						default:
							fmt.Printf("    %s\n", l)
						}
					}
				}
				continue
			}
			v := date(flatField(name, val))
			if name == "description" {
				v = compactWiki(v)
			}
			row(name, v)
		}
		return nil
	}
	row("Summary", f("summary"))
	row("Type", f("issuetype", "name"))
	row("Status", f("status", "name"))
	row("Priority", f("priority", "name"))
	row("Assignee", f("assignee", "displayName"))
	row("Reporter", f("reporter", "displayName"))
	row("Updated", date(f("updated")))
	if ls, ok := get(m, "fields", "labels").([]any); ok && len(ls) > 0 {
		names := make([]string, len(ls))
		for i, l := range ls {
			names[i] = fmt.Sprint(l)
		}
		row("Labels", strings.Join(names, ","))
	}
	row("Parent", flatField("parent", get(m, "fields", "parent")))
	for _, name := range []string{"subtasks", "issuelinks"} {
		if s := flat(get(m, "fields", name)); s != "" {
			fmt.Printf("%s:\n  %s\n", map[string]string{"subtasks": "Subtasks", "issuelinks": "Links"}[name],
				strings.ReplaceAll(s, "\n", "\n  "))
		}
	}
	if commentCount > 0 || attachmentCount > 0 {
		fmt.Printf("comments: %d, attachments: %d (jira issue comment %s, jira issue attachments %s)\n",
			commentCount, attachmentCount, pos[0], pos[0])
	}
	if d, _ := get(m, "fields", "description").(string); d != "" {
		fmt.Printf("\n%s\n", compactWiki(d))
	}
	return nil
}

// takeCounts removes the comment and attachment fields from an issue and
// returns their sizes. The comment count is the envelope's total (Jira may
// embed fewer comments than exist), falling back to the array length.
func takeCounts(m map[string]any) (comments, attachments int) {
	fs, _ := m["fields"].(map[string]any)
	if fs == nil {
		return 0, 0
	}
	if cm, ok := fs["comment"].(map[string]any); ok {
		if t, ok := cm["total"].(float64); ok {
			comments = int(t)
		} else if l, ok := cm["comments"].([]any); ok {
			comments = len(l)
		}
	}
	if l, ok := fs["attachment"].([]any); ok {
		attachments = len(l)
	}
	delete(fs, "comment")
	delete(fs, "attachment")
	return
}

// parseExtra turns ID=VALUE pairs into a field map. VALUE is decoded as JSON
// when it parses as JSON (object, array, number, bool, null or a quoted string,
// which is how to force a numeric-looking value to stay a string); otherwise it is a plain string.
func parseExtra(pairs []string) (map[string]any, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(pairs))
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("--field %q must be ID=VALUE", kv)
		}
		dec := json.NewDecoder(strings.NewReader(v))
		dec.UseNumber() // keep large integers exact
		var j any
		if dec.Decode(&j) == nil && dec.Decode(new(any)) == io.EOF {
			out[strings.TrimSpace(k)] = j
			continue
		}
		out[strings.TrimSpace(k)] = v
	}
	return out, nil
}

func issueCreate(args []string) error {
	fs, c := newFlags("issue create")
	var p client.CreateParams
	var labels multi
	fs.StringVar(&p.Project, "project", "", "project key")
	fs.StringVar(&p.Type, "type", "", "issue type name")
	fs.StringVar(&p.Summary, "summary", "", "summary")
	fs.StringVar(&p.Description, "description", "", "description (wiki markup)")
	fs.StringVar(&p.Assignee, "assignee", "", "assignee: me, accountId, email or name; -1 = the project's automatic assignee")
	fs.Var(&labels, "label", "label (repeatable)")
	var extra multi
	fs.Var(&extra, "field", "extra field as ID=VALUE, repeatable; VALUE may be JSON, e.g. customfield_10010='{\"value\":\"X\"}'")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("issue create: unexpected argument " + pos[0])
	}
	if p.Project == "" || p.Type == "" || p.Summary == "" {
		return usageError("issue create: --project, --type and --summary are required")
	}
	p.Labels = labels
	if p.Extra, err = parseExtra(extra); err != nil {
		return usageError("issue create: " + err.Error())
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if p.Assignee != "" && p.Assignee != autoAssignee { // -1 goes through as is: the project's automatic assignee
		u, err := resolveUser(cl, p.Assignee, userScope{Project: p.Project, Write: true})
		if err != nil {
			return err
		}
		p.Assignee = u.AccountID
	}
	m, err := cl.CreateIssue(p)
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(m)
	}
	fmt.Println(str(m, "key"))
	return nil
}

// allowedNames lists every allowed value's name, | separated. There is no
// cap: a truncated list forces a much larger --json rerun to find a value.
func allowedNames(v any) string {
	vals, _ := v.([]any)
	var names []string
	for _, x := range vals {
		if s := flat(x); s != "" {
			names = append(names, s)
		}
	}
	return strings.Join(names, "|")
}

// issueFields shows what `issue create` needs for a project (Jira Cloud createmeta).
func issueFields(args []string) error {
	fs, c := newFlags("issue fields")
	project := fs.String("project", "", "project key")
	typ := fs.String("type", "", "issue type name or ID (omit to list issue types)")
	required := fs.Bool("required", false, "only required fields")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("issue fields: unexpected argument " + pos[0])
	}
	if *project == "" {
		return usageError("issue fields: --project is required")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	types, err := cl.CreateMetaTypes(*project)
	if err != nil {
		return err
	}
	if *typ == "" {
		if c.json {
			return c.printJSON(types)
		}
		rows := make([][]string, len(types))
		for i, t := range types {
			rows[i] = []string{str(t, "id"), str(t, "name")}
		}
		table([]string{"ID", "NAME"}, rows)
		return nil
	}
	id := ""
	for _, t := range types {
		if str(t, "id") == *typ || strings.EqualFold(str(t, "name"), *typ) {
			id = str(t, "id")
			break
		}
	}
	if id == "" {
		return fmt.Errorf("no issue type %q in %s (run without --type to list them)", *typ, *project)
	}
	fields, err := cl.CreateMetaFields(*project, id)
	if err != nil {
		return err
	}
	if *required {
		fields = slices.DeleteFunc(fields, func(f map[string]any) bool {
			req, _ := f["required"].(bool)
			return !req
		})
	}
	if c.json {
		return c.printJSON(fields)
	}
	var rows [][]string
	for _, f := range fields {
		req, _ := f["required"].(bool)
		mark := "-"
		if req {
			mark = "yes"
		}
		kind := str(f, "schema", "type")
		if it := str(f, "schema", "items"); it != "" {
			kind += "<" + it + ">"
		}
		rows = append(rows, []string{str(f, "fieldId"), str(f, "name"), mark, kind, orDash(allowedNames(f["allowedValues"]))})
	}
	table([]string{"FIELD", "NAME", "REQ", "TYPE", "ALLOWED"}, rows)
	return nil
}

func issueComment(args []string) error {
	fs, c := newFlags("issue comment")
	body := fs.String("body", "", "post this comment (wiki markup); without --body the command only lists comments")
	limit := fs.Int("limit", 20, "newest comments to list (default 20, 0 = all)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	posting, limitSet := false, false
	fs.Visit(func(f *flag.Flag) {
		posting = posting || f.Name == "body"
		limitSet = limitSet || f.Name == "limit"
	})
	if err := needArgs(pos, 1, "issue comment KEY [--body B] [--limit N]"); err != nil {
		return err
	}
	if posting {
		if *body == "" {
			return usageError("issue comment: --body must not be empty")
		}
		if limitSet {
			return usageError("issue comment: --limit only applies when listing (no --body)")
		}
		cl, err := c.client()
		if err != nil {
			return err
		}
		if err := cl.AddComment(pos[0], *body); err != nil {
			return err
		}
		return done(c, map[string]any{"key": pos[0], "commented": true}, "commented on "+pos[0])
	}
	if *limit < 0 {
		return usageError("issue comment: --limit must be >= 0")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	// Newest first, so --limit keeps the newest; printed oldest to newest.
	q := url.Values{"orderBy": {"-created"}}
	res, err := cl.PagesRaw("/rest/api/2/issue/"+url.PathEscape(pos[0])+"/comment", q, *limit)
	if err != nil {
		return err
	}
	var list []any
	if res.Paged {
		list, _ = res.Body.(map[string]any)[res.Key].([]any)
	}
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	if list == nil {
		list = []any{}
	}
	if !c.raw {
		expandMentions(cl, list)
	}
	if c.json {
		if err := c.printJSON(list); err != nil {
			return err
		}
	} else {
		for _, e := range entries(list) {
			for i, l := range strings.Split(e, "\n") {
				switch {
				case i == 0:
					fmt.Println(l)
				case l == "":
					fmt.Println()
				default:
					fmt.Printf("  %s\n", l)
				}
			}
		}
	}
	printMore(moreHint(len(list), res.Total, res.More))
	return nil
}

func issueTransition(args []string) error {
	fs, c := newFlags("issue transition")
	to := fs.String("to", "", "transition name or ID; without --to the transitions are listed")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue transition KEY [--to NAME_OR_ID]"); err != nil {
		return err
	}
	toSet := false
	fs.Visit(func(f *flag.Flag) { toSet = toSet || f.Name == "to" })
	if toSet && *to == "" {
		return usageError("issue transition: --to must not be empty")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if toSet {
		if err := cl.Transition(pos[0], *to); err != nil {
			return err
		}
		return done(c, map[string]any{"key": pos[0], "transition": *to}, pos[0]+" transitioned via "+*to)
	}
	ts, err := cl.Transitions(pos[0])
	if err != nil {
		return err
	}
	if c.json {
		return c.printJSON(ts)
	}
	rows := make([][]string, len(ts))
	for i, t := range ts {
		rows[i] = []string{t.ID, t.Name, t.To.Name}
	}
	table([]string{"ID", "NAME", "TO"}, rows)
	return nil
}

func issueAssign(args []string) error {
	fs, c := newFlags("issue assign")
	user := fs.String("user", "", "assignee: me, accountId, email or name (empty to unassign; -1 = automatic)")
	unassign := fs.Bool("unassign", false, "remove the assignee")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 1, "issue assign KEY --user NAME | --unassign"); err != nil {
		return err
	}
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "user" })
	if !set && !*unassign {
		return usageError("issue assign: --user or --unassign is required")
	}
	if set && *unassign {
		return usageError("issue assign: --user and --unassign are mutually exclusive")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	var u userRef
	switch {
	case *user == "":
	case *user == autoAssignee:
		u = userRef{AccountID: autoAssignee}
	default:
		if u, err = resolveUser(cl, *user, userScope{IssueKey: pos[0], Write: true}); err != nil {
			return err
		}
	}
	if err := cl.Assign(pos[0], u.AccountID); err != nil {
		return err
	}
	var assignee any
	msg := pos[0] + " unassigned"
	switch u.AccountID {
	case "":
	case autoAssignee:
		assignee = map[string]any{"accountId": u.AccountID}
		msg = pos[0] + " assigned to the automatic assignee"
	default:
		assignee = map[string]any{"accountId": u.AccountID, "displayName": nilIfEmpty(u.DisplayName)}
		msg = pos[0] + " assigned to " + u.DisplayName + " (" + u.AccountID + ")"
		if u.DisplayName == "" {
			msg = pos[0] + " assigned to " + u.AccountID
		}
	}
	return done(c, map[string]any{"key": pos[0], "assignee": assignee}, msg)
}

// autoAssignee is Jira's accountId for "the project's default assignee".
const autoAssignee = "-1"

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func issueAttach(args []string) error {
	fs, c := newFlags("issue attach")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if err := needArgs(pos, 2, "issue attach KEY FILE"); err != nil {
		return err
	}
	// Stat before Open: opening a named FIFO would block until a writer shows up.
	info, err := os.Stat(pos[1])
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory, not a file", pos[1])
	}
	f, err := os.Open(pos[1])
	if err != nil {
		return err
	}
	defer f.Close()
	size := info.Size()
	if !info.Mode().IsRegular() {
		// Pipes, FIFOs and devices (/dev/stdin, <(cmd)) have no known length:
		// spool to a temp file so the upload gets an exact Content-Length.
		tmp, err := os.CreateTemp("", "jira-attach-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if size, err = io.Copy(tmp, f); err != nil {
			return err
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		f = tmp
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if err := cl.Attach(pos[0], pos[1], f, size); err != nil {
		return err
	}
	return done(c, map[string]any{"key": pos[0], "attached": pos[1]}, "attached "+pos[1]+" to "+pos[0])
}
