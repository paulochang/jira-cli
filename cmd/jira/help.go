package main

import (
	"flag"
	"fmt"
	"strings"
)

// usageLines returns the lines of the usage var that start with prefix, with
// the two-space indent and the trailing remark ("   (...)") cut off.
func usageLines(prefix string) []string {
	var out []string
	for _, l := range strings.Split(usage, "\n") {
		if !strings.HasPrefix(l, "  "+prefix) {
			continue
		}
		l = strings.TrimSpace(l)
		if i := strings.Index(l, "   "); i >= 0 {
			l = l[:i]
		}
		out = append(out, l)
	}
	return out
}

// topNames is every top-level command named by the usage, in order.
func topNames() []string {
	block := usage[strings.Index(usage, "Commands:\n")+len("Commands:\n"):]
	block = block[:strings.Index(block, "\n\n")]
	var out []string
	for _, l := range strings.Split(block, "\n") {
		if w := strings.Fields(l); len(w) > 0 && !contains(out, w[0]) {
			out = append(out, w[0])
		}
	}
	return out
}

// subNames is the subcommands of group named by the usage, in order.
func subNames(group string) []string {
	var out []string
	for _, l := range usageLines(group + " ") {
		if w := strings.Fields(l); len(w) > 1 && !contains(out, w[1]) {
			out = append(out, w[1])
		}
	}
	return out
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// unknownSub is the usage error for a subcommand group does not have; it lists
// the valid ones and points at the group's help.
func unknownSub(group, got string) error {
	return usageHint{usageError(fmt.Sprintf("unknown %s subcommand %s; valid: %s", group, got, strings.Join(subNames(group), ", "))), group}
}

// placeholders names the value of a flag in -h; the key is "flag" or
// "command flag" (the latter wins). Flags missing here show the flag's own name.
var placeholders = map[string]string{
	"jql": "JQL", "limit": "N", "max-bytes": "N", "fields": "a,b,c", "method": "M", "input": "FILE|-",
	"project": "KEY", "type": "T", "summary": "S", "description": "D", "assignee": "USER", "label": "L",
	"issue create field": "ID=VALUE", "field": "F", "name": "GLOB", "dir": "DIR", "output": "FILE|DIR|-", "o": "FILE|DIR|-",
	"issue": "KEY", "user": "USER", "from": "D", "to": "D", "date": "D", "since": "D", "hours": "H",
	"comment": "C", "account": "A", "start": "HH:MM", "billable": "H", "plan": "FILE|-", "body": "B",
	"board name": "S", "search": "S", "board": "ID", "state": "STATE", "email": "E", "url": "SITE",
	"ca-file": "FILE", "issue transition to": "NAME_OR_ID",
	"api search method": "M",
}

// leafUsage is the -h text of a leaf command: its usage line(s) from the
// usage var, the flags (one line each, the command's own first), then the
// command's notes about its output.
func leafUsage(fs *flag.FlagSet) {
	w := fs.Output()
	name := fs.Name()
	lines := usageLines(name + " ")
	if len(lines) == 0 {
		lines = []string{name + " [flags]"}
	}
	for i, l := range lines {
		lead := "usage: jira "
		if i > 0 {
			lead = "   or: jira "
		}
		fmt.Fprintln(w, lead+l)
	}
	var own, common []*flag.Flag
	fs.VisitAll(func(f *flag.Flag) {
		if contains(commonFlagNames, f.Name) {
			common = append(common, f)
		} else {
			own = append(own, f)
		}
	})
	for _, f := range append(own, common...) {
		dash, ph := "--", placeholders[name+" "+f.Name]
		if len(f.Name) == 1 {
			dash = "-"
		}
		if ph == "" {
			ph = placeholders[f.Name]
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			ph = ""
		} else if ph == "" {
			ph = f.Name
		}
		text := f.Usage
		if f.DefValue != "" && f.DefValue != "0" && f.DefValue != "false" && !strings.Contains(text, "default") {
			text += " (default " + f.DefValue + ")"
		}
		head := dash + f.Name
		if ph != "" {
			head += " " + ph
		}
		fmt.Fprintf(w, "  %s  %s\n", head, text)
	}
	for _, n := range helpNotes[name] {
		fmt.Fprintln(w, n)
	}
}

// commonFlagNames are the flags newFlags adds to every command.
var commonFlagNames = []string{"json", "raw", "insecure", "ca-file"}

// helpNotes are the lines a leaf's -h adds after its flags about its output:
// the table header (Columns:), the keys of a fixed --json shape, the stderr
// hint of a capped list. Names come from the code that prints them, and
// help_test.go checks the table headers against what the commands print.
var helpNotes = map[string][]string{
	"me":         {"JSON: Jira's own user object, pruned"},
	"serverinfo": {"JSON: Jira's own server info, pruned"},
	"version":    {"JSON fields: version, commit, go"},

	"issue list": {
		"Columns: KEY STATUS ASSIGNEE SUMMARY (with --fields: KEY, then those fields)",
		"JSON: {issues: [...]}, pruned",
		"Capped: prints \"more: ...\" on stderr",
	},
	"issue view":   {"JSON: the issue, pruned, plus commentCount and attachmentCount in the default view; several keys: one array"},
	"check":        {"Exit 1 after the full report when a configured item fails (board/sprint error or scope, Tempo rejected); a denied permission is only a \"no\""},
	"issue create": {"JSON: Jira's create response (id, key, self), pruned; without --apply: dryRun, project, type, summary and the resolved values"},
	"issue fields": {
		"Columns: ID NAME (without --type); FIELD NAME REQ TYPE ALLOWED (with --type)",
		"JSON: Jira's createmeta, pruned",
	},
	"issue comment": {
		"Listing prints one block per comment, oldest first; JSON: Jira's comments, pruned",
		"Capped: prints \"more: ...\" on stderr",
		"With --body, JSON fields: key, commented (without --apply: key, comment, chars, dryRun)",
	},
	"issue transition": {
		"Columns: ID NAME TO (without --to); JSON of a list: Jira's transitions, pruned",
		"With --to, JSON fields: key, transition (without --apply: key, transition, id, to, dryRun)",
	},
	"issue assign": {"JSON fields: key, assignee (plus dryRun without --apply)"},
	"issue attach": {"JSON fields: key, attached (without --apply: key, file, bytes, dryRun)"},
	"issue attachments": {
		"Columns: ID FILENAME MIME SIZE CREATED AUTHOR",
		"JSON: Jira's attachment objects without content and thumbnail, pruned",
		"Capped: prints \"more: ...\" on stderr",
	},
	"attachment download": {
		"JSON: array of {id, filename, size, mimeType, path, renamed}; --dry-run adds dryRun, overwrite",
	},
	"issue changelog": {
		"Lines: DATE WHO: FIELD FROM → TO, oldest first",
		"JSON fields: created, author, authorId, items [field, from, to, fromId, toId]",
		"Capped: prints \"more: ...\" on stderr",
	},

	"project list": {
		"Columns: KEY NAME; with --lead: KEY NAME LEAD",
		"JSON: Jira's projects, pruned",
		"Capped: prints \"more: ...\" on stderr",
	},
	"board list": {
		"Columns: ID TYPE NAME",
		"JSON: Jira's boards, pruned",
		"Capped: prints \"more: ...\" on stderr",
	},
	"sprint list": {
		"Columns: ID STATE NAME START END",
		"JSON: Jira's sprints, pruned",
		"Capped: prints \"more: ...\" on stderr",
	},
	"field list": {
		"Columns: ID NAME TYPE",
		"JSON fields: id, name, custom, schema [type, custom] (--raw: Jira's)",
		"Capped: prints \"more: ...\" on stderr",
	},

	"tempo list": {
		"Columns: ID DATE ISSUE HOURS ACCOUNT COMMENT",
		"JSON fields: id, started, issue, summary, hours, billableHours, account, comment",
	},
	"tempo day": {
		"Columns: DATE TYPE REQUIRED LOGGED REMAINING",
		"JSON fields: date, type, required, logged, remaining",
	},
	"tempo period": {"JSON fields: period, status, worked, required (--raw: Tempo's body)"},
	"tempo accounts": {
		"Columns: KEY NAME DEFAULT LAST; with --all: KEY NAME STATUS DEFAULT LAST",
		"JSON fields: key, name, status, selected, last, global",
	},
	"tempo log": {
		"JSON fields: dry run: entries, days, skipped, warnings, errors; --apply: created, failed",
	},
	"tempo edit":   {"JSON fields: before, after (id, date, start, issue, hours, billable, account, comment); --apply adds updated"},
	"tempo delete": {"JSON fields: id, date, issue, hours, account, comment, dryRun; --apply adds deleted instead; several IDs: one array; a missing worklog is {nothingToDo, reason}"},

	"api search": {
		"Lines: METHOD PATH SUMMARY. JSON fields: method, path, summary, operationId, tags, deprecated",
		"Capped: prints \"more: ...\" on stderr",
	},
	"api describe": {"JSON fields: method, path, summary, operationId, tags, deprecated, params, body, wrappedBy, spec"},
	"api get":      {"Capped: prints \"more: ...\" on stderr"},
	"api post":     {"Prints the response, or {\"method\",\"path\",\"ok\":true} when it is empty; --dry-run --json: {dryRun, method, path, body}"},
	"api put":      {"Prints the response, or {\"method\",\"path\",\"ok\":true} when it is empty; --dry-run --json: {dryRun, method, path, body}"},
	"api delete":   {"Prints the response, or {\"method\",\"path\",\"ok\":true} when it is empty; --dry-run --json: {dryRun, method, path}"},
}
