---
name: jira-cli
description: Use the `jira` CLI (Go, installed at ~/go/bin/jira) to query and manage issues on your company's Jira Server 9.17.4 (jira.example.com). Use when the user asks about their Jira issues, a ticket key like ACM-1234, JQL searches, transitions, projects, boards or sprints, or about Tempo: worklogs, timesheets, booking or logging time, required or remaining hours, the approval period, or accounts for an issue.
---

# jira CLI (Jira Server 9.17.4, REST v2)

Source: `/path/to/jira-cli`; this skill is `skill/jira-cli/SKILL.md` there, so edit that copy and install it with `cp`. Reinstall the CLI after code changes with `go install ./cmd/jira`. `go test ./...` there is safe to run: every test, including the CLI-level write-command tests, runs against a local fake server and never contacts Jira.

## Configuration

The CLI reads real environment variables (`JIRA_URL`, `JIRA_TOKEN`, optionally `JIRA_USER`/`JIRA_PASSWORD`, `JIRA_INSECURE`, `JIRA_CA_FILE`) or `~/.config/jira-cli/config.json`. A non-empty environment variable (whitespace-trimmed, so a CRLF `.env` is fine; `JIRA_PASSWORD` only loses a trailing `\r`) overrides the file, but an empty one doesn't clear a file value, `JIRA_INSECURE` can only turn insecure mode on, and a token from either source beats user/password. It does **not** load `.env` files itself. Each Bash call is a fresh shell, so load the credentials inline in the same call, with a fallback:

1. Try the project's `.env` first.
2. If it doesn't work (`jira me` fails, e.g. 401 from an expired PAT), use the `JIRA_URL` and `JIRA_TOKEN` fields of the 1Password secure note `Vault/item`, as `op://` references resolved by `op run`. If the note lacks those fields, `op run` fails with `does not have a field` and nothing runs.

Replace `jira me` at the end of the line with the real command. The check is one cheap read, and the real command runs exactly once:

```bash
cd /path/to/jira-cli && src=1p; (set -a; . ./.env; set +a; jira me >/dev/null 2>&1) && src=repo; [ "$src" = repo ] && { set -a; . ./.env; set +a; jira me; }; [ "$src" = 1p ] && JIRA_URL=op://Vault/item/JIRA_URL JIRA_TOKEN=op://Vault/item/JIRA_TOKEN op run -- jira me
```

Keep this exact `&&`/`;` shape: the env-guard hook rejects an `if/elif` form or an `echo` in a command that touches `.env`. For several commands in one call, use `... op run -- sh -c 'jira A; jira B'`. `op run` masks the secrets in the output. Never pass `--no-masking`, and never use `op read` or `op item get --reveal` on the note.

Never print, echo or `Read` the `.env` file: it holds the PAT. If a command still fails with `no Jira URL configured` or a 401, neither source works; tell the user rather than running `jira login`.

## Read commands (safe to run freely)

| Command | Purpose |
|---|---|
| `jira me` / `jira serverinfo` | Connectivity and auth check |
| `jira version` | CLI version and commit (no request) |
| `jira check [--project KEY]` | Verifies the credentials and lists, as `yes`/`no` lines, which command groups the user's Jira permissions allow (Jira Server PATs have no scopes; reads only). Without `--project` Jira answers with no project context. `--url U --token-stdin` checks a token before saving it |
| `jira issue list --jql "<JQL>" [--limit N] [--fields a,b,c]` | Search (default limit 50, `0` = all). Default columns KEY, STATUS, ASSIGNEE, SUMMARY; `--fields` replaces them with KEY plus the named fields (e.g. `summary,status,fixVersions,updated`), and with `--json` limits the JSON too. User fields (`assignee`, `reporter`, ...) print as the username, ready for `--assignee`/`assign --user`/JQL |
| `jira issue view KEY [--fields a,b,c]` | Default fields (including parent, subtasks and links when present) and description (wiki markup, styling stripped). `--fields` fetches and prints only the named Jira fields (e.g. `summary,status,fixVersions,customfield_10010`), cheapest for targeted lookups; with `--json` it also limits the JSON. Compound fields print compactly: `comment` as `Name (user) date: body` per comment, `issuelinks`/`subtasks` as `KEY [status] summary`, `parent` as `KEY summary`, `attachment` as `file (size)`. Several entries print one per line, indented under the field name; in `issue list --fields` cells they are joined with ` | ` |
| `jira issue transition KEY` | **Without `--to`** it only lists available transitions (ID, NAME, TO) |
| `jira issue fields --project P [--type T] [--required]` | Createmeta: without `--type` lists creatable issue types; with it lists the fields (ID, name, required, type, every allowed value). Run before `issue create` on an unfamiliar project |
| `jira project list [--lead] [--limit N]` | ~210 projects; use `--limit` or `grep` |
| `jira board list [--name S] [--project KEY] [--limit N]` | Boards; `--name` (substring) and `--project` filter on the server, so prefer them to `grep` |
| `jira sprint list --board ID [--state active\|future\|closed] [--limit N]` | Sprints (scrum boards only); without `--state` it lists every closed sprint too |
| `jira tempo list [--from D] [--to D] [--user U] [--issue KEY]...` | Tempo worklogs (default: this week, you): ID, DATE, ISSUE, HOURS, ACCOUNT, COMMENT (newlines as ` ⏎ `, cut to 80 chars; `--json` gives them in full) |
| `jira tempo day [--from D] [--to D] [--user U]` | Per day: TYPE (or holiday name), REQUIRED, LOGGED, REMAINING hours. Answers "which days still need booking" |
| `jira tempo period [--user U] [--date D]` | Approval period containing D (default: current): status (`open`, `ready_to_submit`, `approved`, ...), worked/submitted/required hours, reviewer |
| `jira tempo accounts KEY` | Accounts allowed on an issue; DEFAULT = the issue's own, LAST = last used by you on it |

Default output is token-lean: tab-separated tables with no padding, `key: value` lines, dates trimmed to `YYYY-MM-DD`, and `issue view` fetches only the useful fields and strips wiki styling (panel, code, noformat, color and image parameters; titles and code language are kept). Prefer it. `--json` gives compact JSON (for `issue view` limited to the default fields) with noise pruned: `self`, avatar/icon URLs, nulls and empty values, plus per-object noise (user `key`/`emailAddress`/`timeZone`/`active`, status and priority ids, issuetype descriptions, the issue `id` next to `key`). Timestamps keep minute and offset (`2026-10-14T03:00+0200`), descriptions and comment bodies are wiki-compacted, and an empty list prints `[]`. It is still larger than the table, so use it only when you need exact field values. `--raw` gives JSON without pruning (largest). That is Jira's full body only for `me`, `serverinfo`, `issue create`, `project list` and `issue view` without `--fields`; other commands re-encode the CLI's own selection. All commands also accept `--insecure` and `--ca-file`.

Useful JQL: "my open work" is `assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC`. That includes HR/ADM items such as equipment and certifications; add `AND project = ACM` for engineering work. "Open" is ambiguous in Jira, so state which interpretation you used.

## Write commands: ask first

These change the shared Jira instance. Run them only when the user explicitly asked for that specific action, and confirm key and value first if there's any doubt:

- `jira issue create --project P --type T --summary S [--description D] [--assignee NAME] [--label L]... [--field ID=VALUE]...` (`--field` sets extra/custom fields; VALUE is parsed as JSON when valid, e.g. `customfield_10010='{"value":"X"}'`, `customfield_5='"42"'` to force a string (unquoted `customfield_5="42"` reaches the CLI as `42` and becomes a number); otherwise a plain string)
- `jira issue comment KEY --body B`
- `jira issue transition KEY --to NAME_OR_ID` (an ID always wins; if several transitions share the name, the CLI refuses and lists `name (id -> target)`, so rerun with the ID)
- `jira issue assign KEY --user NAME` or `jira issue assign KEY --unassign` (not both)
- `jira issue attach KEY FILE` (the file is streamed, so large files are fine; pipes such as `/dev/stdin` or `<(cmd)` work too and upload under that path's base name; use `--` before a file name starting with `-`)
- `jira login [--url U] [--token T | --token-stdin] [--user N --password P] [--insecure] [--ca-file F]` (on macOS the token goes into the login keychain, service `jira-cli`, account = the server origin, and an old file token moves there on the next login; if the keychain fails it stays in the file with a warning. `--token-stdin` reads the token from stdin. Writes `~/.config/jira-cli/config.json` atomically with 0600 permissions from the existing file plus the flags; environment variables are never saved. A `--url` on a different server drops the saved credentials and the saved `insecure`/`ca_file` (unless passed again) and prompts for a token; `--token` replaces saved user/password and vice versa (giving both is an error); `--user` without `--password` prompts on a terminal and fails otherwise (a different `--user` never reuses the saved password); `--password` needs a username (flag or saved); `--insecure=false` and `--ca-file ""` clear saved values; `--ca-file` is stored as an absolute path; token and password prompts don't echo)

A request to "look at", "list" or "run the read commands" is never authorisation for a write.

### Tempo writes: dry run, show, then `--apply`

`jira tempo log`, `jira tempo edit ID [--hours H] [--comment C] [--account A]` and `jira tempo delete ID` are **dry runs unless `--apply` is given** (edit prints `before:`/`after:`, delete prints the entry; both refuse someone else's worklog without `--force`). Without it, it sends only reads: the schedule, the worklog search, the accounts and the approval period. The CLI derives values the user never typed: the account (last used on the issue, then the issue's default), the 09:00 start and the `fill` hours. So:

1. Run the dry run: `jira tempo log --issue KEY --date D --hours H|fill --comment C [--account A] [--start HH:MM] [--billable H] [--force]`, or `jira tempo log --plan FILE|- [--force]` for a batch. A batch is a JSON array of `{"date","issue","hours","comment"[,"account","start","billable"]}`. Add `--json` to save it: the saved output can be fed back with `--plan -`.
2. Show the user the result: per day `DATE logged→total (+new) / required`, then the entries with the account and its source, plus any skips and warnings.
3. Add `--apply` only after the user says yes to that dry run.

What the dry run catches:
- **Hard errors** (exit 1, nothing written): over the day's required hours, two `fill` entries, `day already full`, a duplicate inside the plan, and no account.
- **`--force` errors:** a non-working day, and an `--apply` into a period that isn't `open`/`ready_to_submit`. `--force` lifts both.
- **Skips:** an entry that is already logged (same date, issue, comment and hours) is skipped and reported. So re-applying a partly applied plan is safe.

Once part of a plan has been applied, change a comment with `tempo edit ID --comment C`, not by editing the plan and re-applying (the changed entry would no longer match and would be booked twice). Create, edit and delete were each verified once against the live server (2026-10-24). Edit sends the whole worklog back, so fields you didn't change are kept. `billable` is left to Tempo unless given, and Tempo then sets it to the hours. A worklog ID that doesn't exist reports `tempo: worklog N not found`.

## Jira Server specifics

- Users are identified by username (`alice.example`), not accountId.
- Descriptions and comments are plain wiki markup strings, not ADF.
- Auth is a Personal Access Token sent as a Bearer header.
- API errors print as `error: jira: HTTP <code>: <messages>` (exit 1); for HTML error pages the message is the page title or Jira's auth-denied reason, and a 401 adds `unauthorized (check token/credentials)`. A 200 that isn't JSON (proxy, captive portal, wrong `JIRA_URL`) reports `HTTP 200 but response is not JSON`.
- Usage and flag errors print two lines, `error: <msg>` plus `run 'jira help' for usage` or `run 'jira <cmd> -h' for flags` (exit 2). Commands without arguments (`me`, `serverinfo`, `login`, `version`, `check`) reject extra positionals.

## Known gaps

- Jira write commands (create, comment, transition --to, assign, attach, login) are tested end to end against a fake server only; they have not been run against the live 9.17.4 server (only read commands, including `issue fields`, have). Tempo `log`, `edit` and `delete` with `--apply` have each run live once.
- `tempo accounts`: whether global accounts need a separate call is unverified (no tested issue had one).
- `issue create` does not validate `--field` values against createmeta; Jira's field errors are printed as returned.
- The streamed upload and the no-echo `login` prompt are tested offline only.
