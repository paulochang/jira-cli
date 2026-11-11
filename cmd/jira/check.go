package main

import (
	"fmt"
	"strings"

	"github.com/paulochang/jira-cli/internal/config"
)

// A capability is a group of commands and the Jira permission it needs.
// Jira Server tokens have no scopes of their own: a PAT can do whatever its
// user can, so these are the user's permissions.
type capability struct {
	Name     string `json:"name"`
	Commands string `json:"commands"`
	perm     string // Jira permission key; "" = Tempo reachability alone
	tempo    bool   // also needs Tempo to answer
	Allowed  bool   `json:"allowed"`
}

func capabilities() []capability {
	return []capability{
		{Name: "read issues, projects, boards, sprints", Commands: "issue list/view/fields, project/board/sprint list", perm: "BROWSE_PROJECTS"},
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

// cmdCheck verifies the credentials and reports what they allow, using only
// reads. --url and --token-stdin check a token before `login` saves it.
func cmdCheck(args []string) error {
	fs, c := newFlags("check")
	fs.Lookup("json").Usage = "print compact JSON (not pruned, so \"allowed\":false is kept)"
	project := fs.String("project", "", "check permissions in this project (key)")
	url := fs.String("url", "", "Jira base URL (default: the configured one)")
	tokenStdin := fs.Bool("token-stdin", false, "check the token read from stdin instead of the saved credentials")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageError("check: unexpected argument " + pos[0])
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if u := strings.TrimRight(strings.TrimSpace(*url), "/"); u != "" {
		if !config.SameServer(cfg.URL, u) { // saved credentials belong to the saved server
			cfg.Token, cfg.Username, cfg.Password = "", "", ""
		}
		cfg.URL = u
	}
	if *tokenStdin {
		if cfg.Token, err = readTokenStdin(); err != nil {
			return err
		}
		cfg.Username, cfg.Password = "", ""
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
	_, tempoErr := cl.WorkAttributeID()
	for i, cp := range caps {
		caps[i].Allowed = (cp.perm == "" || have[cp.perm]) && (!cp.tempo || tempoErr == nil)
	}
	if c.json {
		out := map[string]any{"user": str(me, "name"), "displayName": str(me, "displayName"),
			"server": cfg.URL, "project": *project, "capabilities": caps}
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
	fmt.Printf("user: %s (%s)\nserver: %s\n", str(me, "name"), str(me, "displayName"), cfg.URL)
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
	if tempoErr != nil {
		fmt.Println("tempo: " + tempoErr.Error())
	}
	fmt.Println("note: Tempo also checks the period and account when you log time")
	return nil
}
