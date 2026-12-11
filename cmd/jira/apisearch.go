package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/paulochang/jira-cli/internal/apispec"
)

// defaultSearchLimit is the row limit of `jira api search`.
const defaultSearchLimit = 20

// wrappers names the jira command that wraps an endpoint, so describe can
// point at the safer command. Keys are "METHOD /template/path" as in the
// index; a test checks that each path exists there and each command exists.
var wrappers = map[string]string{
	"GET /rest/api/2/myself":                                       "me",
	"GET /rest/api/2/serverInfo":                                   "serverinfo",
	"GET /rest/api/2/issue/{issueIdOrKey}":                         "issue view",
	"POST /rest/api/2/search/jql":                                  "issue list",
	"POST /rest/api/2/issue":                                       "issue create",
	"GET /rest/api/2/issue/{issueIdOrKey}/comment":                 "issue comment",
	"POST /rest/api/2/issue/{issueIdOrKey}/comment":                "issue comment",
	"GET /rest/api/2/issue/{issueIdOrKey}/changelog":               "issue changelog",
	"GET /rest/api/2/issue/{issueIdOrKey}/transitions":             "issue transition",
	"POST /rest/api/2/issue/{issueIdOrKey}/transitions":            "issue transition",
	"PUT /rest/api/2/issue/{issueIdOrKey}/assignee":                "issue assign",
	"POST /rest/api/2/issue/{issueIdOrKey}/attachments":            "issue attach",
	"GET /rest/api/2/issue/createmeta/{projectIdOrKey}/issuetypes": "issue fields",
	"GET /rest/api/2/attachment/{id}":                              "attachment download",
	"GET /rest/api/2/attachment/content/{id}":                      "attachment download",
	"GET /rest/api/2/project/search":                               "project list",
	"GET /rest/api/2/field/search":                                 "field list",
	"GET /rest/api/2/field":                                        "field list",
	"GET /rest/agile/1.0/board":                                    "board list",
	"GET /rest/agile/1.0/board/{boardId}/sprint":                   "sprint list",
}

func cmdAPISearch(args []string) error {
	fs, c := newFlags("api search")
	fs.Lookup("raw").Usage = "same as --json"
	var method string
	var limit int
	fs.StringVar(&method, "method", "", "only operations of this HTTP method")
	fs.IntVar(&limit, "limit", defaultSearchLimit, "show at most N endpoints (default 20, 0 = all)")
	terms, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(terms) == 0 {
		return usageError("api search: expected TERMS")
	}
	if limit < 0 {
		return usageError("api search: --limit must be >= 0")
	}
	ix, err := apispec.Load()
	if err != nil {
		return err
	}
	hits := ix.Search(terms, method)
	if len(hits) == 0 {
		return errors.New("no endpoint matches; try fewer or other words")
	}
	total := len(hits)
	if limit > 0 && total > limit {
		hits = hits[:limit]
		printMore(moreHint(limit, total, true))
	}
	if c.json {
		rows := make([]map[string]any, len(hits))
		for i, o := range hits {
			rows[i] = map[string]any{"method": o.Method, "path": o.Path, "summary": o.Summary,
				"operationId": o.OperationID, "tags": o.Tags, "deprecated": o.Deprecated}
		}
		return c.printJSON(rows)
	}
	for _, o := range hits {
		s := o.Summary
		if o.Deprecated {
			s += " (deprecated)"
		}
		fmt.Printf("%s\t%s\t%s\n", o.Method, o.Path, s)
	}
	return nil
}

func cmdAPIDescribe(args []string) error {
	fs, c := newFlags("api describe")
	fs.Lookup("raw").Usage = "same as --json"
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return usageError("api describe: expected METHOD PATH")
	}
	path, _, err := apiPath(pos[1])
	if err != nil {
		return err
	}
	ix, err := apispec.Load()
	if err != nil {
		return err
	}
	op, have := ix.Lookup(pos[0], path)
	if op == nil {
		if len(have) > 0 {
			return fmt.Errorf("%s has no %s operation, only %s", path, strings.ToUpper(pos[0]), strings.Join(have, ", "))
		}
		return fmt.Errorf("no endpoint %s %s in the index (find it with jira api search)", strings.ToUpper(pos[0]), path)
	}
	spec := ix.Specs[op.Spec]
	wrap := wrappers[op.Method+" "+op.Path]
	if c.json {
		return c.printJSON(map[string]any{"method": op.Method, "path": op.Path, "summary": op.Summary,
			"operationId": op.OperationID, "tags": op.Tags, "deprecated": op.Deprecated,
			"params": op.Params, "body": op.Body, "wrappedBy": wrap,
			"spec": map[string]string{"name": spec.Name, "version": spec.Version, "date": spec.Date}})
	}
	fmt.Printf("%s %s\n", op.Method, op.Path)
	if op.Summary != "" {
		fmt.Printf("summary: %s\n", op.Summary)
	}
	if op.OperationID != "" {
		fmt.Printf("operationId: %s\n", op.OperationID)
	}
	if len(op.Tags) > 0 {
		fmt.Printf("tags: %s\n", strings.Join(op.Tags, ", "))
	}
	if op.Deprecated {
		fmt.Println("deprecated: yes")
	}
	fmt.Printf("spec: %s %s (downloaded %s)\n", spec.Name, spec.Version, spec.Date)
	if wrap != "" {
		fmt.Printf("wrapped by: jira %s (prefer it to the raw endpoint)\n", wrap)
	}
	if len(op.Params) > 0 {
		fmt.Println("parameters (in, name, required, type):")
		for _, p := range op.Params {
			fmt.Printf("%s\t%s\t%s\t%s\n", p.In, p.Name, yesNo(p.Required), orDash(p.Type))
		}
	}
	if b := op.Body; b != nil {
		fmt.Printf("body: %s, %s, %s\n", orDash(b.ContentType), orDash(b.Schema), map[bool]string{true: "required", false: "optional"}[b.Required])
		if len(b.Props) > 0 {
			fmt.Println("body properties (name, required, type):")
			for _, p := range b.Props {
				fmt.Printf("%s\t%s\t%s\n", p.Name, yesNo(p.Required), orDash(p.Type))
			}
		}
	}
	return nil
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
