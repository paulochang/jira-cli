package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

// A capability is a group of commands and the Jira permission it needs.
// mypermissions reports the user's permissions, not the token's scopes: a
// scoped API token can show "yes" here and still fail with "scope does not
// match" (see the agile row, which is probed directly).
type capability struct {
	Name     string `json:"name"`
	Commands string `json:"commands"`
	perm     string // Jira permission key; "" = Tempo reachability alone
	tempo    bool   // also needs Tempo to answer
	Allowed  bool   `json:"allowed"`
}

func capabilities() []capability {
	return []capability{
		{Name: "read issues, projects", Commands: "issue list/view/fields, project list", perm: "BROWSE_PROJECTS"},
		{Name: "create issues", Commands: "issue create", perm: "CREATE_ISSUES"},
		{Name: "comment", Commands: "issue comment", perm: "ADD_COMMENTS"},
		{Name: "transition", Commands: "issue transition --to", perm: "TRANSITION_ISSUES"},
		{Name: "assign", Commands: "issue assign", perm: "ASSIGN_ISSUES"},
		{Name: "attach files", Commands: "issue attach", perm: "CREATE_ATTACHMENTS"},
		{Name: "Tempo: read worklogs", Commands: "tempo list/day/period/accounts", tempo: true},
		{Name: "Tempo: log work", Commands: "tempo log", perm: "WORK_ON_ISSUES", tempo: true},
		{Name: "Tempo: edit own worklogs", Commands: "tempo edit", perm: "EDIT_OWN_WORKLOGS", tempo: true},
		{Name: "Tempo: delete own worklogs", Commands: "tempo delete", perm: "DELETE_OWN_WORKLOGS", tempo: true},
	}
}

// agileStatus is the result of one read of the Jira Software (agile) API.
type agileStatus struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"` // "token scope" when the token lacks the Jira Software scopes
	Error   string `json:"error,omitempty"`
}

func (a agileStatus) text() string {
	switch {
	case a.Allowed:
		return "yes"
	case a.Reason != "":
		return "no (" + a.Reason + ")"
	}
	return "no (" + a.Error + ")"
}

type tempoStatus struct {
	Configured bool   `json:"configured"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
}

func (t tempoStatus) text() string {
	switch {
	case t.OK:
		return "ok"
	case !t.Configured:
		return "not configured"
	}
	return t.Error
}

// cmdCheck verifies the credentials and reports what they allow, using only
// reads. --url, --email and --token-stdin (or --tempo-token-stdin) check
// credentials before `login` saves them.
func cmdCheck(args []string) error {
	fs, c := newFlags("check")
	fs.Lookup("json").Usage = "print compact JSON (not pruned, so \"allowed\":false is kept)"
	project := fs.String("project", "", "check permissions in this project (key)")
	url := fs.String("url", "", "Jira site URL (default: the configured one)")
	email := fs.String("email", "", "Atlassian account email (default: the configured one)")
	tokenStdin := fs.Bool("token-stdin", false, "check the Jira token read from stdin instead of the saved one")
	tempoStdin := fs.Bool("tempo-token-stdin", false, "check the Tempo token read from stdin instead of the saved one")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("check: unexpected argument " + pos[0])
	}
	if *tokenStdin && *tempoStdin {
		return usageError("check: --token-stdin and --tempo-token-stdin both read stdin; use one per run")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if u := strings.TrimRight(strings.TrimSpace(*url), "/"); u != "" {
		if !config.SameServer(cfg.URL, u) { // saved credentials belong to the saved site
			cfg.Token, cfg.Email, cfg.TempoToken, cfg.APIURL = "", "", "", ""
		}
		cfg.URL = u
	}
	if e := strings.TrimSpace(*email); e != "" {
		cfg.Email = e
	}
	if *tokenStdin {
		if cfg.Token, err = readTokenStdin("--token-stdin"); err != nil {
			return err
		}
	}
	if *tempoStdin {
		if cfg.TempoToken, err = readTokenStdin("--tempo-token-stdin"); err != nil {
			return err
		}
	}
	if *url != "" || *email != "" || *tokenStdin {
		cfg.APIURL = "" // a route found for other credentials may not fit these
	}
	cl, err := c.clientFor(cfg)
	if err != nil {
		return err
	}
	me, err := cl.Myself()
	if err != nil {
		return err
	}
	caps := capabilities()
	var perms []string
	for _, cp := range caps {
		if cp.perm != "" {
			perms = append(perms, cp.perm)
		}
	}
	have, err := cl.MyPermissions(*project, perms)
	if err != nil {
		return err
	}
	agile := agileStatus{Allowed: true}
	if _, err := cl.Boards("", "", 1); err != nil {
		agile = agileStatus{Error: err.Error()}
		var ce *client.Error
		if errors.As(err, &ce) && ce.Status == 401 && strings.Contains(ce.Error(), "scope") {
			agile = agileStatus{Reason: "token scope"}
		}
	}
	tempo := tempoStatus{Configured: cl.HasTempoToken(), OK: true}
	var tempoErr error
	if tempoErr = cl.DoTempo("GET", "/work-attributes", nil, nil, nil); tempoErr != nil {
		tempo.OK, tempo.Error = false, tempoErr.Error()
	}
	for i, cp := range caps {
		caps[i].Allowed = (cp.perm == "" || have[cp.perm]) && (!cp.tempo || tempoErr == nil)
	}
	route := "site"
	if cl.Gateway() {
		route = "gateway"
	}
	who := str(me, "displayName")
	if c.json {
		out := map[string]any{"user": who, "displayName": who, "accountId": str(me, "accountId"),
			"server": cfg.URL, "route": map[string]any{"type": route, "url": cl.JiraBase()},
			"project": *project, "capabilities": caps, "agile": agile, "tempo": tempo}
		if tempoErr != nil {
			out["tempoError"] = tempoErr.Error()
		}
		s, err := encodeJSON(out) // not pruned: "allowed":false must survive
		if err != nil {
			return err
		}
		fmt.Println(s)
		return nil
	}
	fmt.Printf("site: %s\nroute: %s %s\nuser: %s (%s)\n", cfg.URL, route, cl.JiraBase(), who, str(me, "accountId"))
	if *project != "" {
		fmt.Println("project: " + *project)
	} else {
		fmt.Println("project: none given (--project KEY checks one project)")
	}
	for _, cp := range caps {
		ok := "no"
		if cp.Allowed {
			ok = "yes"
		}
		fmt.Printf("%s\t%s\t%s\n", ok, cp.Name, cp.Commands)
	}
	fmt.Println("board/sprint: " + agile.text())
	fmt.Println("tempo: " + tempo.text())
	fmt.Println("note: permissions are the user's, not the token's scopes; a scoped token can still fail with \"scope does not match\"")
	fmt.Println("note: Tempo also checks the period and account when you log time")
	return nil
}
