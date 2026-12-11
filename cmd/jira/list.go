package main

import (
	"flag"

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
	fs.IntVar(limit, "limit", 50, "maximum number of rows (default 50, 0 = all)")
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
