---
name: jira-cli
description: "Use the `jira` CLI for Jira Cloud and Tempo Cloud: issues (ticket keys like ACM-1234, JQL), comments, transitions, list or download attachments, changelog, boards, sprints, fields; Tempo worklogs, timesheets, booking or logging time, remaining hours, approval period, accounts."
---

# jira CLI (Jira Cloud REST v2 + Tempo Cloud)

This file covers the common operations and the rules. The files under `references/` hold the deeper detail; read one only when its row in "Deeper references" fits the task.

## Configuration

The credentials are already saved (by Jira Setup or `jira login`), so run `jira ...` directly. `jira me` is the cheapest check that they work. Storage, environment overrides, scoped tokens and what `jira check` prints: `references/cloud-specifics.md`.

When a command fails with `no Jira URL configured`, `no credentials configured`, `no Tempo token configured` or a 401, the saved login is missing, expired or revoked. Don't work around it and don't run `jira login` yourself: it prompts for a token, and saving credentials is the user's call. Tell the user to open Jira Setup (in Applications) and enter the Jira site URL, the Atlassian email, a Jira API token and a Tempo API token, or to run `jira login --url https://<your-site>.atlassian.net --email <email>` (and `jira login --tempo-token-stdin`) in Terminal. Never ask for a token in the conversation. Afterwards `jira check` (read-only) shows what works.

## Common reads (safe to run freely)

| Command | Purpose |
|---|---|
| `jira me` / `jira serverinfo` | Connectivity and auth check (`me`: accountId, displayName, email, time zone) |
| `jira version` | CLI version and commit (no request) |
| `jira help` / `jira <command> -h` (or `jira help <command>`) | All commands / one command's flags; `jira tempo -h` lists the tempo subcommands (no request) |
| `jira check [--project KEY]` | Read-only check of the credentials, the route and which command groups the user's permissions allow; exits 1 after the full report when a configured item fails (`references/cloud-specifics.md`) |
| `jira issue list --jql "<JQL>" [--limit N] [--fields a,b,c]` | Search (default limit 50, `0` = all). Columns KEY, STATUS, ASSIGNEE, SUMMARY; `--fields` replaces them with KEY plus the named fields (e.g. `summary,status,fixVersions,updated`), and with `--json` limits the JSON too. No total: when more match, stderr says `more: showing N, more exist`. User fields print as the displayName |
| `jira issue view KEY... [--fields a,b,c]` | One or more keys. Default fields (with parent, subtasks and links when present) and the description (wiki markup, styling stripped); a `note: comments: N, attachments: M (...)` line on stderr when either is above zero (`--json` gets `commentCount` and `attachmentCount` instead of the bodies). `--fields` fetches and prints only the named fields (e.g. `summary,status,customfield_10010`), cheapest for targeted lookups; compound fields print compactly (`comment` as `Name date: body`, `issuelinks` as `<relation> KEY [status] summary`, `attachment` as `id file (size)`). Several keys: blocks separated by a blank line, `--json` an array; a failing key prints `error: KEY: message` on stderr, the rest still run, and the exit code is 1 |
| `jira issue comment KEY [--limit N]` | **Without `--body`** it only lists the comments: the newest 20 (`0` = all), printed oldest to newest as `Name date: body` (mentions as `@name`), with the `more: showing 20 of 57` line on stderr when cut off. With `--body` it posts (see Write commands) |
| `jira issue transition KEY` | **Without `--to`** it only lists available transitions (ID, NAME, TO) |

An empty list prints nothing on stdout and `no results` on stderr (exit 0; `--json` prints `[]`).

Useful JQL: "my open work" is `assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC`. That includes HR/ADM items such as equipment and certifications; add `AND project = ACM` for engineering work. "Not done" is `statusCategory != Done`. "Open" is ambiguous in Jira, so state which interpretation you used.

## Rules for output and the token budget

- **Output.** Use the default text output. Use `--json` only when you need exact values, and prefer `--fields` to `--raw`. Status goes to stderr: `more:` (a capped list), `note:`, `warning:`, `error:`, `no results`, `nothing to do: ...`, `dry run: ...`.
- **Two layers.** Use a wrapped command when one exists (`issue`, `attachment`, `tempo`, ...). Otherwise use the generic layer: `jira api search WORDS`, then `jira api describe METHOD PATH`, then `jira api get PATH`. Never pipe `--raw` through `jq` on a wrapped command to get what `api get` returns directly, and never read or print the token.
- **Token budget.** Lists are capped by default; a `more:` line means there is more. Narrow first (`--fields`, `--field`, `--since`, `?fields=`), and raise `--limit` or `--max-bytes` only when narrowing is not enough.

## Write commands: ask first

These change the shared Jira or Tempo data. Run them only when the user explicitly asked for that specific action, and if the key or values are unclear, confirm them before even the dry run. All of them except `login` and the `api` writes are **dry runs unless `--apply` is given**: without it the command does its reads and checks, prints `would ...` lines (`--json` adds `"dryRun":true`), sends nothing, and says `dry run: add --apply to write` on stderr. Even for a clear request, run it without `--apply`, show the dry run, and add `--apply` only after the user's yes. `--apply` needs `--body` on `issue comment` and `--to` on `issue transition`; the listing forms stay reads. A write that would change nothing (already in that status, already logged, worklog already gone) prints `nothing to do: ...` on stderr, sends nothing and exits 0, so a retry is safe.

- `jira issue create --project P --type T --summary S [--description D] [--assignee USER] [--label L]... [--field ID=VALUE]... [--apply]` (`--field`: `references/history-and-fields.md`; an explicit empty `--assignee`, `--description` or `--label` is an error: leave the flag out)
- `jira issue comment KEY --body B [--apply]` (an explicit empty `--body` is an error; a value starting with `-` must be written `--body=-x`)
- `jira issue transition KEY --to NAME_OR_ID [--apply]` (an ID always wins; if several transitions share the name, the CLI refuses and lists `name (id -> target)`, so rerun with the ID)
- `jira issue assign KEY --user USER [--apply]` or `jira issue assign KEY --unassign [--apply]` (not both; USER must match exactly: accountId, email or exact display name, and several candidates are an error listing them, as for `create --assignee`; `--user ""` is an error, use `--unassign`; `--user=-1` means the project's automatic assignee)
- `jira issue attach KEY FILE [--apply]` (the file is streamed; pipes such as `/dev/stdin` or `<(cmd)` work, upload under that path's base name, and their dry run doesn't read them; use `--` before a file name starting with `-`)
- `jira tempo log`, `jira tempo edit ID` and `jira tempo delete ID...`, each `[--apply]`: Tempo worklogs; the CLI derives values the user never typed (account, 09:00 start, `fill` hours), so always show the dry run, including its skips and warnings. Once part of a plan has been applied, change an entry with `tempo edit ID`, not by editing the plan and re-applying. Flags, plans and rules: `references/tempo.md`
- `jira api post PATH [--input FILE|-] [--dry-run]`, `jira api put ...` and `jira api delete PATH [--dry-run]` (any `/rest/` path; JSON body from `--input`, at most 10 MiB. These send when run, so always run with `--dry-run` first, which prints `would METHOD PATH (N bytes)` and the body and sends nothing, show it, and drop `--dry-run` only after a yes. No multipart upload and no `-X`. Find the endpoint with `api search` and `api describe` first)
- `jira login [--url SITE] [--email E] [--token-stdin | --tempo-token-stdin]` (reads a token from stdin or a prompt, never the command line; a `--url` on a different site drops all saved credentials. Details: `references/cloud-specifics.md`)

`jira attachment download` changes nothing in Jira but writes local files. Ask before `--force` (it overwrites) or `-o`/`--dir` outside the working directory.

A request to "look at", "list" or "run the read commands" is never authorisation for a write.

## Tempo

Reads are safe to run freely.

| Command | Purpose |
|---|---|
| `jira tempo list [--from D] [--to D] [--user U] [--issue KEY]...` | Tempo worklogs (default: this week, you): ID, DATE, ISSUE, HOURS, ACCOUNT, COMMENT (newlines as ` ⏎ `, cut to 80 chars with a `note:` on stderr; `--json` gives them in full) |
| `jira tempo day [--from D] [--to D] [--user U]` | This week (Monday to Sunday) unless a range is given. Per day: TYPE (or holiday name), REQUIRED, LOGGED, REMAINING hours. Answers "which days still need booking" |

`jira tempo period` and `jira tempo accounts KEY` are in `references/tempo.md`.

## Deeper references

| File | Covers | Read it when |
|---|---|---|
| `references/tempo.md` | `tempo period`, `tempo accounts`, the Tempo write rules (plans, `fill`, errors, warnings, skips, `edit`, `delete`) | booking or changing time, or choosing an account |
| `references/attachments.md` | `issue attachments`, `attachment download` and its filters, planning and redirect behaviour | listing or downloading attachments |
| `references/history-and-fields.md` | `issue changelog`, `issue fields`, `field list`, `--field ID=VALUE` | asking who changed what, or creating an issue on an unfamiliar project |
| `references/api.md` | `api search`, `describe` and `get`, paging, the size limit | no wrapped command covers the endpoint |
| `references/agile-and-projects.md` | `project list`, `board list`, `sprint list` | projects, boards or sprints |
| `references/output-and-users.md` | table, `--json` and `--raw` output, the `more:` line, user flags | exact field values, or a user flag fails |
| `references/cloud-specifics.md` | configuration, scoped tokens, `jira check`, `login`, Jira Cloud specifics, error messages, known gaps | a credential, auth or unexpected API error, or a doubt about what is verified |
