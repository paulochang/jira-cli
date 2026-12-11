package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/paulochang/jira-cli/internal/client"
)

// list runs a "<noun> list" command that returns a slice of objects. extra
// registers flags and may return a check run after parsing; header is called
// after parsing so it can depend on flags.
func list(name string, args []string, extra func(*flag.FlagSet) func() error, fetch func(*client.Client) ([]map[string]any, client.PageInfo, error),
	header func() []string, cols func(map[string]any) []string) error {
	fs, c := newFlags(name)
	var check func() error
	if extra != nil {
		check = extra(fs)
	}
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError(name + ": unexpected argument " + pos[0])
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	items, info, err := fetch(cl)
	if err != nil {
		return err
	}
	// The hint goes to stderr, so --json stdout stays one JSON value.
	defer printMore(moreHint(len(items), info.Total, info.More))
	if c.json {
		return c.printJSON(items)
	}
	rows := make([][]string, len(items))
	for i, it := range items {
		rows[i] = cols(it)
	}
	table(header(), rows)
	return nil
}

// limitFlag registers --limit (default 50, 0 = all) and returns its post-parse check.
func limitFlag(fs *flag.FlagSet, limit *int) func() error {
	return limitFlagDefault(fs, limit, 50)
}

func limitFlagDefault(fs *flag.FlagSet, limit *int, def int) func() error {
	fs.IntVar(limit, "limit", def, fmt.Sprintf("maximum number of rows (default %d, 0 = all)", def))
	return func() error {
		if *limit < 0 {
			return usageError("--limit must be >= 0")
		}
		return nil
	}
}

func subcommand(group string, args []string) ([]string, error) {
	if err := checkGroup(group, args); err != nil {
		return nil, err
	}
	if args[0] != "list" {
		return nil, usageError(group + ": expected subcommand 'list'")
	}
	return args[1:], nil
}

func cmdProject(args []string) error {
	rest, err := subcommand("project", args)
	if err != nil {
		return err
	}
	var lead bool
	var limit int
	return list("project list", rest, func(fs *flag.FlagSet) func() error {
		fs.BoolVar(&lead, "lead", false, "include the project lead column")
		return limitFlag(fs, &limit)
	}, func(cl *client.Client) ([]map[string]any, client.PageInfo, error) {
		return cl.Projects(lead, limit)
	}, func() []string {
		if lead {
			return []string{"KEY", "NAME", "LEAD"}
		}
		return []string{"KEY", "NAME"}
	}, func(m map[string]any) []string {
		row := []string{str(m, "key"), str(m, "name")}
		if lead {
			row = append(row, orDash(str(m, "lead", "displayName")))
		}
		return row
	})
}

func cmdBoard(args []string) error {
	rest, err := subcommand("board", args)
	if err != nil {
		return err
	}
	var name, project string
	var limit int
	return list("board list", rest, func(fs *flag.FlagSet) func() error {
		fs.StringVar(&name, "name", "", "only boards whose name contains this text")
		fs.StringVar(&project, "project", "", "only boards of this project key or ID")
		return limitFlag(fs, &limit)
	}, func(cl *client.Client) ([]map[string]any, client.PageInfo, error) {
		return cl.Boards(name, project, limit)
	},
		func() []string { return []string{"ID", "TYPE", "NAME"} },
		func(m map[string]any) []string { return []string{str(m, "id"), str(m, "type"), str(m, "name")} })
}

func cmdSprint(args []string) error {
	rest, err := subcommand("sprint", args)
	if err != nil {
		return err
	}
	var board int
	var state string
	var limit int
	return list("sprint list", rest, func(fs *flag.FlagSet) func() error {
		fs.IntVar(&board, "board", 0, "board ID")
		fs.StringVar(&state, "state", "", "active, future or closed (default: all)")
		checkLimit := limitFlag(fs, &limit)
		return func() error {
			if board == 0 {
				return usageError("sprint list: --board is required")
			}
			return checkLimit()
		}
	}, func(cl *client.Client) ([]map[string]any, client.PageInfo, error) {
		return cl.Sprints(board, state, limit)
	}, func() []string { return []string{"ID", "STATE", "NAME", "START", "END"} },
		func(m map[string]any) []string {
			return []string{str(m, "id"), str(m, "state"), str(m, "name"),
				orDash(date(str(m, "startDate"))), orDash(date(str(m, "endDate")))}
		})
}

func cmdField(args []string) error {
	rest, err := subcommand("field", args)
	if err != nil {
		return err
	}
	var search string
	var custom bool
	var limit int
	fs, c := newFlags("field list")
	fs.StringVar(&search, "search", "", "only fields whose ID or name contains this text (case-insensitive)")
	fs.BoolVar(&custom, "custom", false, "only custom fields")
	checkLimit := limitFlagDefault(fs, &limit, 20)
	pos, err := parse(fs, rest)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("field list: unexpected argument " + pos[0])
	}
	if err := checkLimit(); err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	items, info, err := cl.Fields(search, custom, limit)
	if err != nil {
		return err
	}
	defer printMore(moreHint(len(items), info.Total, info.More))
	if c.json {
		if c.raw {
			return c.printJSON(items)
		}
		out := make([]any, len(items))
		for i, it := range items {
			out[i] = fieldJSON(it)
		}
		return c.printJSON(out)
	}
	rows := make([][]string, len(items))
	for i, it := range items {
		rows[i] = []string{str(it, "id"), str(it, "name"), fieldType(it)}
	}
	table([]string{"ID", "NAME", "TYPE"}, rows)
	return nil
}

// isCustomField reports whether a /field/search value is a custom field: that
// endpoint has no custom flag, so it comes from schema.custom or the ID prefix.
func isCustomField(m map[string]any) bool {
	return str(m, "schema", "custom") != "" || strings.HasPrefix(str(m, "id"), "customfield_")
}

// fieldType is schema.type, plus the last segment of schema.custom in
// parentheses for custom fields, for example "string (textfield)".
func fieldType(m map[string]any) string {
	t := str(m, "schema", "type")
	if cu := str(m, "schema", "custom"); cu != "" {
		cu = cu[strings.LastIndexAny(cu, ":/")+1:]
		if t == "" {
			return cu
		}
		return t + " (" + cu + ")"
	}
	return orDash(t)
}

func fieldJSON(m map[string]any) map[string]any {
	o := map[string]any{"id": m["id"], "name": m["name"], "custom": isCustomField(m)}
	sc := map[string]any{}
	if v := str(m, "schema", "type"); v != "" {
		sc["type"] = v
	}
	if v := str(m, "schema", "custom"); v != "" {
		sc["custom"] = v
	}
	if len(sc) > 0 {
		o["schema"] = sc
	}
	return o
}
