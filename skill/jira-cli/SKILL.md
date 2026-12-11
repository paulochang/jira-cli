---
name: jira-cli
description: Use the `jira` CLI (on PATH: /usr/local/bin/jira from the macOS installer, or ~/go/bin/jira from go install) to query and manage issues on your company's Jira Cloud (example.atlassian.net) and its Tempo Cloud timesheets. Use when the user asks about their Jira issues, a ticket key like ACM-1234, JQL searches, comments, changelog, attachments (list or download), transitions, projects, boards, sprints or fields, any other Jira REST endpoint, or about Tempo: worklogs, timesheets, booking or logging time, required or remaining hours, the approval period, or accounts for an issue.
---

# jira CLI (Jira Cloud REST v2 + Tempo Cloud)

This file covers the common operations and the rules. The files under `references/` hold the deeper detail; read one only when its row in "Deeper references" fits the task.

## Configuration

The credentials are already saved (by Jira Setup or `jira login`), so run `jira ...` directly, with nothing to load first. `jira me` is the cheapest check that they work. Where the login is stored, environment overrides and what `jira check` prints: `references/cloud-specifics.md`.

A `JIRA_URL` for a different site than the saved login ignores every saved credential (email, tokens, route), so set `JIRA_EMAIL` and `JIRA_TOKEN` too. A failure with `no Jira URL configured`, `no credentials configured` or a 401 (`unauthorized (check token/credentials)`) means the saved login is missing, expired or revoked. Without a Tempo token only the `tempo` commands fail (`no Tempo token configured`). Don't try to work around it, and don't run `jira login` yourself: it prompts for the token, and saving credentials is the user's call. Tell the user to open Jira Setup (in Applications) and enter the Atlassian email, a Jira API token and a Tempo API token, or to run `jira login --url https://example.atlassian.net --email <email>` (and `jira login --tempo-token-stdin`) in Terminal. Never ask for a token in the conversation. Afterwards `jira check` (read-only) shows what works.

Scoped API tokens only work through Atlassian's gateway (`https://api.atlassian.com/ex/jira/<cloudId>`); the CLI finds that route itself and `check` shows it (`route: site` or `gateway`). A 401 `Unauthorized; scope does not match` means the **token** lacks a scope for that API (for example the Jira Software read scopes for boards and sprints, or a write scope); the user must recreate the token. It is not a permissions problem of the user.

## Common reads (safe to run freely)

| Command | Purpose |
|---|---|
| `jira me` / `jira serverinfo` | Connectivity and auth check (`me`: accountId, displayName, email, time zone) |
| `jira version` | CLI version and commit (no request) |
| `jira help` / `jira <command> -h` (or `jira help <command>`) | All commands / one command's flags; `jira tempo -h` lists the tempo subcommands (no request) |
| `jira check [--project KEY]` | Read-only check of the credentials, the route and which command groups the user's permissions allow; exits 1 after the full report when a configured item fails (details in `references/cloud-specifics.md`) |
| `jira issue list --jql "<JQL>" [--limit N] [--fields a,b,c]` | Search (default limit 50, `0` = all). Default columns KEY, STATUS, ASSIGNEE, SUMMARY; `--fields` replaces them with KEY plus the named fields (e.g. `summary,status,fixVersions,updated`), and with `--json` limits the JSON too. There is no total (when more match, stderr says `more: showing N, more exist`), and the search pages with a token until `--limit`. User fields (`assignee`, `reporter`, ...) print as the displayName |
| `jira issue view KEY [--fields a,b,c]` | Default fields (including parent, subtasks and links when present), then one line `comments: N, attachments: M (jira issue comment KEY, jira issue attachments KEY)` when either is above zero (`--json` gets `commentCount` and `attachmentCount` instead of the bodies), and the description (wiki markup, styling stripped). `--fields` fetches and prints only the named Jira fields (e.g. `summary,status,fixVersions,customfield_10010`), cheapest for targeted lookups; with `--json` it also limits the JSON. Compound fields print compactly: `comment` as `Name date: body` per comment, `issuelinks` as `<relation> KEY [status] summary`, `subtasks` as `KEY [status] summary`, `parent` as `KEY summary`, `attachment` as `id file (size)`. Several entries print one per line, indented under the field name; in `issue list --fields` cells they are joined with ` | ` |
| `jira issue comment KEY [--limit N]` | **Without `--body`** it only lists the comments: the newest 20 (`--limit N` for more, `0` = all), printed oldest to newest as `Name date: body` (wiki markup, styling stripped, mentions as `@name`), with the `more: showing 20 of 57` line on stderr when cut off. `--json` is an array of comments. With `--body` it posts (see Write commands) |
| `jira issue transition KEY` | **Without `--to`** it only lists available transitions (ID, NAME, TO) |

Useful JQL: "my open work" is `assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC`. That includes HR/ADM items such as equipment and certifications; add `AND project = ACM` for engineering work. "Open" is ambiguous in Jira, so state which interpretation you used.

## Two layers and the token budget

- **Two layers.** Use a wrapped command when one exists (`issue`, `attachment`, `tempo`, ...). Otherwise use the generic layer: `jira api search WORDS`, then `jira api describe METHOD PATH`, then `jira api get PATH`. Never pipe `--raw` through `jq` on a wrapped command to get what `api get` returns directly, and never read or print the token.
- **Token budget.** Lists are capped by default; a `more:` line on stderr means there is more. Narrow first (`--fields`, `--field`, `--since`, `?fields=`), and raise `--limit` or `--max-bytes` only when narrowing is not enough.

## Write commands: ask first

These change the shared Jira instance. Run them only when the user explicitly asked for that specific action, and confirm key and value first if there's any doubt. The five issue writes are **dry runs unless `--apply` is given**, like the Tempo writes (`references/tempo.md`): without it the command does its reads and checks (reads the issue, resolves the user, finds the transition, checks the file), prints `would ...` lines, sends nothing, and says `dry run: add --apply to write` on stderr (`--json` adds `"dryRun":true`). Run it without `--apply`, show the dry run to the user, and add `--apply` only after a yes. `--apply` needs `--body` on `issue comment` and `--to` on `issue transition`; the listing forms stay reads.

- `jira issue create --project P --type T --summary S [--description D] [--assignee USER] [--label L]... [--field ID=VALUE]... [--apply]` (`--field` sets extra/custom fields; VALUE is parsed as JSON when valid, otherwise it is a plain string: see `references/history-and-fields.md`; an explicit empty `--assignee`, `--description` or `--label` is an error: leave the flag out)
- `jira issue comment KEY --body B [--apply]` (an explicit empty `--body` is an error; a value starting with `-` must be written `--body=-x`)
- `jira issue transition KEY --to NAME_OR_ID [--apply]` (an ID always wins; if several transitions share the name, the CLI refuses and lists `name (id -> target)`, so rerun with the ID)
- `jira issue assign KEY --user USER [--apply]` or `jira issue assign KEY --unassign [--apply]` (not both; `--user ""` is an error, use `--unassign`; `--user=-1`, like `issue create --assignee=-1`, means the project's automatic assignee)
- `jira issue attach KEY FILE [--apply]` (the file is streamed, so large files are fine; pipes such as `/dev/stdin` or `<(cmd)` work too and upload under that path's base name, and their dry run doesn't read them; use `--` before a file name starting with `-`)
- `jira api post PATH [--input FILE|-] [--dry-run]`, `jira api put PATH [--input FILE|-] [--dry-run]` and `jira api delete PATH [--dry-run]` (send any `/rest/` path with that method; the body is JSON from `--input`, at most 10 MiB, checked before anything is sent; `delete` takes none. Always run with `--dry-run` first, which prints the method, the path with its query and the body and sends nothing, show it to the user, and run it without `--dry-run` only after a yes. There is no confirmation flag, no multipart upload and no `-X`. An empty answer prints `{"method":"DELETE","path":"/rest/api/2/...","ok":true}`; otherwise the response is pruned JSON, or verbatim with `--raw`. Find the endpoint with `api search` and `api describe` first)
- `jira login [--url SITE] [--email E] [--token-stdin | --tempo-token-stdin] [--insecure] [--ca-file F]` (a token is read from stdin or prompted for, never taken from the command line; verifies the Jira login with one read, never the Tempo token (use `jira check`), and saves to `~/.config/jira-cli/config.json` with 0600 permissions; on macOS the tokens go into the login keychain, service `jira-cli`, with the Jira token under the site origin and the Tempo token under `tempo:` plus it (if the keychain fails, or off macOS, the token stays in that 0600 file and `login` warns). `--tempo-token-stdin` alone keeps the saved Jira login and sends no request. A `--url` must be https; one on a different site drops all saved credentials. Each `-stdin` flag reads all of stdin, so give one per run. Environment variables are never saved)

`jira attachment download` changes nothing in Jira but writes local files. Ask before `--force` (it overwrites) or `-o`/`--dir` outside the working directory.

A request to "look at", "list" or "run the read commands" is never authorisation for a write.

## Tempo

Reads are safe to run freely.

| Command | Purpose |
|---|---|
| `jira tempo list [--from D] [--to D] [--user U] [--issue KEY]...` | Tempo worklogs (default: this week, you): ID, DATE, ISSUE, HOURS, ACCOUNT, COMMENT (the account is the ACCOUNT work attribute; newlines as ` ⏎ `, cut to 80 chars; `--json` gives them in full) |
| `jira tempo day [--from D] [--to D] [--user U]` | Per day: TYPE (or holiday name), REQUIRED, LOGGED, REMAINING hours. Answers "which days still need booking" |

`jira tempo period` (approval period and status) and `jira tempo accounts KEY` (accounts allowed on an issue) are in `references/tempo.md`.

### Tempo writes: dry run, show, then `--apply`

`jira tempo log`, `jira tempo edit ID` and `jira tempo delete ID` are **dry runs unless `--apply` is given**; a dry run sends only reads. The CLI derives values the user never typed (the account, the 09:00 start, the `fill` hours), so:

1. Run the dry run: `jira tempo log --issue KEY --date D --hours H|fill [--comment C] [--account A]`, or `jira tempo log --plan FILE|-` for a batch.
2. Show the user the result, including the skips and warnings.
3. Add `--apply` only after the user says yes to that dry run.

Once part of a plan has been applied, change an entry with `tempo edit ID`, not by editing the plan and re-applying (the changed entry would no longer match and would be booked twice). The plan format, `fill`, errors, warnings, skips, `--force`, `edit` and `delete` are in `references/tempo.md`.

## Deeper references

| File | Covers | Read it when |
|---|---|---|
| `references/tempo.md` | `tempo period`, `tempo accounts`, the full Tempo write rules (plans, `fill`, errors, warnings, skips, `--apply`, `edit`, `delete`) | booking or changing time, or choosing an account |
| `references/attachments.md` | `issue attachments`, `attachment download` and its filters, planning and redirect behaviour | listing or downloading attachments |
| `references/history-and-fields.md` | `issue changelog`, `issue fields`, `field list`, `--field ID=VALUE` | asking who changed what, or creating an issue on an unfamiliar project |
| `references/api.md` | `api search`, `describe` and `get`, paging, the size limit, reads versus writes | no wrapped command covers the endpoint |
| `references/agile-and-projects.md` | `project list`, `board list`, `sprint list` | projects, boards or sprints |
| `references/output-and-users.md` | table, `--json` and `--raw` output, the `more:` line, user flags | exact field values, or a user flag fails |
| `references/cloud-specifics.md` | configuration details, `jira check`, Jira Cloud specifics, error messages, known gaps | a credential, auth or unexpected API error, or a doubt about what is verified |
