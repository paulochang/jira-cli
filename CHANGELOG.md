# Changelog

## 0.5.0 (unreleased)

- Breaking: `issue create`, `issue comment --body`, `issue transition --to`, `issue assign` and `issue attach` are now dry runs and need `--apply` to write, like the Tempo writes. A dry run does the reads and checks, prints `would ...` (or `"dryRun":true` with `--json`) and says `dry run: add --apply to write` on stderr.
- Breaking: a flag value that starts with `-` needs the `=` form, e.g. `--assignee=-1` or `--body=-x`; `--body --json` and `--assignee -1` are usage errors (exit 2, nothing sent). A lone `-` (stdin or stdout) is still a value.
- Breaking: `login --token` and `--tempo-token` are gone, so a token never shows in the process list. Use `--token-stdin` or `--tempo-token-stdin`, or the prompt.
- `jira check` prints its full report, then exits 1 when something configured fails (the board/sprint row with a scope or server error, a Tempo token that is set but rejected; a plain 403 "no board access" is only a "no"). Its two `note:` lines now go to stderr. Jira Setup still reads the report on exit 1.
- `issue assign --user ""` is an error that points at `--unassign`; `issue create` rejects an explicit empty `--assignee`, `--description` or `--label` instead of ignoring it.
- Skill: the write rules describe the dry-run flow and `check`'s exit code.
- `jira <command> -h` now starts with the command's usage line (positionals included), lists one line per flag with `--long` names and no doubled `(default N)`, and says what the command prints: the table `Columns:`, the `JSON fields:` and the `more:` hint of capped lists.
- A stray positional is reported as `unexpected argument X` (not `--jql is required`), and an unknown subcommand lists the valid ones.
- Usage errors point at the command's own help (`run 'jira issue list -h' for usage`); the root usage shows the defaults of `--limit` and `--max-bytes`.
- Requested help (`-h`, `--help`, `jira help`) is printed on stdout with exit 0; help after a usage error stays on stderr with exit 2. `jira help <command>` shows the same help as `jira <command> -h`.
- Skill: describes the new error hints and `-h` output.

## 0.4.1 (2026-12-11)

- Skill: `login` keeps a token in the config file when the keychain fails or the machine isn't a Mac. `attachment download` writes local files (never over an existing one without `--force`) and changes nothing in Jira.
- Skill: the Tempo dry-run warnings list is complete (half-hour rounding, empty comment, today or future dates, backfill, an account not on the issue, billable above hours).
- Skill: `api get --raw --paginate` re-encodes the merged pages, and `issue changelog --json` has values whole.

## 0.4.0 (2026-12-11)

- `jira api get`, `post`, `put` and `delete` send any Jira REST request, `jira api search` finds an endpoint and `jira api describe` shows its parameters. `post`, `put` and `delete` take a JSON body from `--input FILE` or `-`, and `--dry-run` shows the request without sending it.
- `jira issue attachments KEY` lists an issue's files and `jira attachment download` saves them, by ID or with `--issue KEY`.
- `jira attachment download` stops at a redirect and names the target. Add `--follow-redirects` to follow it.
- `jira issue changelog KEY` shows an issue's history, with `--field`, `--since` and `--limit`.
- `jira field list` lists field definitions, with `--search`, `--custom` and `--limit`.
- `jira issue comment KEY` without `--body` lists the newest 20 comments. An empty `--body ""` or `--to ""` is now an error.
- `jira issue view` shows how many comments and attachments an issue has.
- `project list`, `board list` and `sprint list` now show the first 50 rows. A line on stderr tells you when more exist.
- 401 and 403 errors say where the rejected credential came from (environment, keychain, config file, flag or stdin), and `jira check` shows the same. Neither shows the token.
- Tempo no longer refuses what Tempo itself would accept. Hours over the day's requirement, a non-working day, a closed account and a date without a schedule are warnings in the dry run. `tempo accounts --all` also lists accounts that are not open.
- `tempo --user` also finds inactive users when no active one matches.
- The Claude Code skill is split into a short main file and reference files, and covers the new commands.
- Upgrading from 0.3.1: scripts that need every project, board or sprint must add `--limit 0`. Press Update in the Claude Code section of Jira Setup, then start a new Claude Code session.

## 0.3.1 (2026-12-10)

- `jira issue -h`, `jira tempo -h`, `jira project -h`, `jira board -h` and `jira sprint -h` now list the subcommands of that group.
- The help text and the Claude Code skill were checked against the code and corrected. Among the corrections: a Tempo batch with `--apply` that fails partway keeps the entries already written, and running the same plan again finishes it; `tempo edit` needs at least one of `--hours`, `--comment` or `--account`; `--assignee -1` and `assign --user -1` pick the project's automatic assignee.
- Upgrading from 0.3.0: press Update in the Claude Code section of Jira Setup, then start a new Claude Code session.

## 0.3.0 (2026-12-09)

- Works with Jira Cloud (example.atlassian.net) and Tempo Cloud. The old Jira Server is no longer supported.
- You sign in with your Atlassian email and an Atlassian API token. Tempo uses its own Tempo API token, and Jira Setup has a field for each.
- Scoped API tokens work too: the tool finds Atlassian's API gateway by itself.
- People are shown by their display name. `--assignee`, `assign --user` and `tempo --user` accept `me`, an email, a name or an account ID. Commands that change something need an exact match.
- Mentions in descriptions and comments show as @Display Name.
- `jira check` also reports whether you can read boards and sprints, and whether your Tempo token works.
- Upgrading from 0.2.x: enter your email and an Atlassian API token in Jira Setup again, since the Jira Server token doesn't work on Cloud. Then press Update in the Claude Code section.
- Known limitation: commands that change Jira or Tempo haven't been tried on the Cloud site yet. Run the Tempo dry run first (it is what you get without `--apply`) and report anything that looks wrong.

## 0.2.1 (2026-11-12)

- `jira help` now points to `jira <command> -h` for each command's flags, and the help text matches the Claude Code skill.
- `tempo accounts` accepts `--user`, and its "last used" account looks back over the past 365 days.
- The instructions now say that a new plugin version takes effect only after Update in Jira Setup and a new Claude Code session.

## 0.2.0 (2026-11-02)

- The installer ships the `jira-cli` skill as a Claude Code plugin, and Jira Setup can install or update it.

## 0.1.0 (2026-11-02)

- First macOS installer, for Jira Server and Tempo Server: the `jira` command and the Jira Setup app.
- Jira Setup saves your login in the macOS keychain and runs `jira check` to show what you can access.
- Commands for issues (list, view, fields, create, comment, transition, assign, attach), projects, boards, sprints and Tempo (list, day, period, accounts, log, edit, delete).
