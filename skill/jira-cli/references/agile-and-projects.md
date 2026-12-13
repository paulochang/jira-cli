# Projects, boards and sprints

Purpose: list projects, boards and sprints (scrum boards only for sprints).

The rules in SKILL.md apply, in particular "Write commands: ask first".

| Command | Purpose |
|---|---|
| `jira project list [--lead] [--limit N]` | Default `--limit 50` (`0` = all; ~210 projects exist), with the `more:` line on stderr when cut off. `--json` is a bare array |
| `jira board list [--name S] [--project KEY] [--limit N]` | Boards, default `--limit 50` (`0` = all); `--name` (substring) and `--project` filter on the server, so prefer them to `grep` |
| `jira sprint list --board ID [--state active\|future\|closed] [--limit N]` | Sprints (scrum boards only), default `--limit 50` (`0` = all); without `--state` it lists every closed sprint too. Issues in a sprint: `jira issue list --jql "sprint = ID"` (ID from this list) or `"sprint in openSprints()"`. Board and sprint commands need the Jira Software read scopes on a scoped token |
