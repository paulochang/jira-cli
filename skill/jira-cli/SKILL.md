---
name: jira-cli
description: Use the `jira` CLI (on PATH: /usr/local/bin/jira from the macOS installer, or ~/go/bin/jira from go install) to query and manage issues on your company's Jira Cloud (example.atlassian.net) and its Tempo Cloud timesheets. Use when the user asks about their Jira issues, a ticket key like ACM-1234, JQL searches, transitions, projects, boards or sprints, or about Tempo: worklogs, timesheets, booking or logging time, required or remaining hours, the approval period, or accounts for an issue.
---

# jira CLI (Jira Cloud REST v2 + Tempo Cloud)

## Configuration

The credentials are already saved. Jira Setup (installed with the CLI in `/Applications`) or `jira login` stores the site URL and the Atlassian email in `~/.config/jira-cli/config.json` and, on macOS, the Jira API token and the Tempo API token in the login keychain (service `jira-cli`). So run `jira ...` directly, with nothing to load first. `jira me` is the cheapest check that they work.

Environment variables override the saved values when set and non-empty: `JIRA_URL`, `JIRA_EMAIL`, `JIRA_TOKEN`, `JIRA_API_URL` (the gateway URL, optional), `TEMPO_TOKEN`, `TEMPO_URL`, `JIRA_INSECURE` (can only turn insecure mode on), `JIRA_CA_FILE` and `JIRA_CONFIG`. The CLI never reads dotenv files itself.

A `JIRA_URL` for a different site than the saved login ignores every saved credential (email, tokens, route), so set `JIRA_EMAIL` and `JIRA_TOKEN` too. A failure with `no Jira URL configured`, `no credentials configured` or a 401 (`unauthorized (check token/credentials)`) means the saved login is missing, expired or revoked. Without a Tempo token only the `tempo` commands fail (`no Tempo token configured`). Don't try to work around it, and don't run `jira login` yourself: it prompts for the token, and saving credentials is the user's call. Tell the user to open Jira Setup (in Applications) and enter the Atlassian email, a Jira API token and a Tempo API token, or to run `jira login --url https://example.atlassian.net --email <email>` (and `jira login --tempo-token-stdin`) in Terminal. Never ask for a token in the conversation. Afterwards `jira check` (read-only) shows what works.

Scoped API tokens only work through Atlassian's gateway (`https://api.atlassian.com/ex/jira/<cloudId>`); the CLI finds that route itself and `check` shows it (`route: site` or `gateway`). A 401 `Unauthorized; scope does not match` means the **token** lacks a scope for that API (for example the Jira Software read scopes for boards and sprints, or a write scope); the user must recreate the token. It is not a permissions problem of the user.

## Read commands (safe to run freely)

| Command | Purpose |
|---|---|
| `jira me` / `jira serverinfo` | Connectivity and auth check (`me`: accountId, displayName, email, time zone) |
| `jira version` | CLI version and commit (no request) |
| `jira help` / `jira <command> -h` | All commands / one command's flags; `jira tempo -h` lists the tempo subcommands (no request) |
| `jira check [--project KEY]` | Verifies the credentials and prints `site`, `route` (site or gateway), `user`, then `yes`/`no` lines for which command groups the user's Jira permissions (and the Tempo read) allow, plus "jira login" and "tempo token" lines saying where the email and tokens came from (`env`, `keychain`, `file`, `flag`, `stdin`; never a value) and what an environment token hides, plus `board/sprint: yes` or `no (token scope)` and `tempo: ok`, `not configured` or the error. The permissions are the **user's**, not the token's scopes: a scoped token can show `comment: yes` and still fail the write with `scope does not match`. Without `--project` Jira answers with no project context. `--url U --email E --token-stdin` or `--tempo-token-stdin` checks a token before saving it. Its `--json` is not pruned, so `"allowed":false` is kept, and adds a `credentials` key with the same sources |
| `jira issue list --jql "<JQL>" [--limit N] [--fields a,b,c]` | Search (default limit 50, `0` = all). Default columns KEY, STATUS, ASSIGNEE, SUMMARY; `--fields` replaces them with KEY plus the named fields (e.g. `summary,status,fixVersions,updated`), and with `--json` limits the JSON too. There is no total (when more match, stderr says `showing the first N issues; more match`), and the search pages with a token until `--limit`. User fields (`assignee`, `reporter`, ...) print as the displayName |
| `jira issue view KEY [--fields a,b,c]` | Default fields (including parent, subtasks and links when present) and description (wiki markup, styling stripped). `--fields` fetches and prints only the named Jira fields (e.g. `summary,status,fixVersions,customfield_10010`), cheapest for targeted lookups; with `--json` it also limits the JSON. Compound fields print compactly: `comment` as `Name date: body` per comment, `issuelinks` as `<relation> KEY [status] summary`, `subtasks` as `KEY [status] summary`, `parent` as `KEY summary`, `attachment` as `file (size)`. Several entries print one per line, indented under the field name; in `issue list --fields` cells they are joined with ` | ` |
| `jira issue transition KEY` | **Without `--to`** it only lists available transitions (ID, NAME, TO) |
| `jira issue fields --project P [--type T] [--required]` | Createmeta: without `--type` lists creatable issue types; with it lists the fields (ID, name, required, type, every allowed value). Run before `issue create` on an unfamiliar project |
| `jira project list [--lead] [--limit N]` | ~210 projects, paged; use `--limit` or `grep`. `--json` is a bare array |
| `jira board list [--name S] [--project KEY] [--limit N]` | Boards; `--name` (substring) and `--project` filter on the server, so prefer them to `grep` |
| `jira sprint list --board ID [--state active\|future\|closed] [--limit N]` | Sprints (scrum boards only); without `--state` it lists every closed sprint too. Board and sprint commands need the Jira Software read scopes on a scoped token |
| `jira tempo list [--from D] [--to D] [--user U] [--issue KEY]...` | Tempo worklogs (default: this week, you): ID, DATE, ISSUE, HOURS, ACCOUNT, COMMENT (the account is the ACCOUNT work attribute; newlines as ` ⏎ `, cut to 80 chars; `--json` gives them in full) |
| `jira tempo day [--from D] [--to D] [--user U]` | Per day: TYPE (or holiday name), REQUIRED, LOGGED, REMAINING hours. Answers "which days still need booking" |
| `jira tempo period [--user U] [--date D]` | Approval period containing D (default: today): `period` (`from..to`, usually a week), `status` (Tempo's: normally `OPEN`, `IN_REVIEW` or `APPROVED`; anything other than `OPEN` needs `--force` to write), `worked` and `required` hours; the period bounds come from Tempo |
| `jira tempo accounts KEY [--user U] [--all]` | OPEN accounts allowed on an issue (stderr says how many non-OPEN are hidden); `--all` adds the non-OPEN ones with a STATUS column, OPEN first. They are never defaulted. DEFAULT = the issue's Account field, LAST = last used on it by you (or by U) in the past 365 days |

Default output is token-lean: tab-separated tables with no padding, `key: value` lines, dates trimmed to `YYYY-MM-DD`, and `issue view` fetches only the useful fields and strips wiki styling (panel, code, noformat, color and image parameters; titles and code language are kept). Prefer it. `--json` gives compact JSON (for `issue view` limited to the default fields) with noise pruned: `self`, avatar/icon URLs, nulls and empty values, plus per-object noise (user `emailAddress`/`timeZone`/`active`/`accountType` (the `accountId` stays), status and priority ids, issuetype descriptions, the issue `id` next to `key`). Timestamps keep minute and offset (`2026-10-14T03:00+0200`), descriptions and comment bodies are wiki-compacted, and an empty list prints `[]`. It is still larger than the table, so use it only when you need exact field values. `--raw` gives JSON without pruning (largest). That is Jira's full body only for `me`, `serverinfo`, `issue create` and `issue view` without `--fields` (`project list --raw` is only the `values` array); other commands re-encode the CLI's own selection. All commands also accept `--insecure` and `--ca-file`.

Users are shown as their displayName, and every flag that takes a user (`issue create --assignee`, `issue assign --user`, `tempo --user`) accepts `me`, an accountId, an email or (part of) a display name. An ambiguous or unknown name is an error that lists the candidates (`displayName <email> accountId`), so pass the accountId then. For writes (`issue create --assignee`, `issue assign --user`) only an exact accountId, email or displayName is accepted; a lone partial match is an error, and inactive users are never taken. Reads fall back to inactive users when no active one matches. JQL does not take usernames: use `currentUser()` or an accountId (`assignee = "<accountId>"`).

Useful JQL: "my open work" is `assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC`. That includes HR/ADM items such as equipment and certifications; add `AND project = ACM` for engineering work. "Open" is ambiguous in Jira, so state which interpretation you used.

## Write commands: ask first

These change the shared Jira instance. Run them only when the user explicitly asked for that specific action, and confirm key and value first if there's any doubt:

- `jira issue create --project P --type T --summary S [--description D] [--assignee USER] [--label L]... [--field ID=VALUE]...` (`--field` sets extra/custom fields; VALUE is parsed as JSON when valid, e.g. `customfield_10010='{"value":"X"}'`, `customfield_5='"42"'` to force a string (unquoted `customfield_5="42"` reaches the CLI as `42` and becomes a number); otherwise a plain string)
- `jira issue comment KEY --body B`
- `jira issue transition KEY --to NAME_OR_ID` (an ID always wins; if several transitions share the name, the CLI refuses and lists `name (id -> target)`, so rerun with the ID)
- `jira issue assign KEY --user USER` or `jira issue assign KEY --unassign` (not both; `--user -1`, like `issue create --assignee -1`, means the project's automatic assignee)
- `jira issue attach KEY FILE` (the file is streamed, so large files are fine; pipes such as `/dev/stdin` or `<(cmd)` work too and upload under that path's base name; use `--` before a file name starting with `-`)
- `jira login [--url SITE] [--email E] [--token T | --token-stdin] [--tempo-token T | --tempo-token-stdin] [--insecure] [--ca-file F]` (verifies the Jira login with one read, never the Tempo token (use `jira check`), and saves to `~/.config/jira-cli/config.json` with 0600 permissions; on macOS the tokens go into the login keychain, service `jira-cli`, with the Jira token under the site origin and the Tempo token under `tempo:` plus it. `--tempo-token-stdin` alone keeps the saved Jira login and sends no request. A `--url` must be https; one on a different site drops all saved credentials. Each `-stdin` flag reads all of stdin, so give one per run. Environment variables are never saved)

A request to "look at", "list" or "run the read commands" is never authorisation for a write.

### Tempo writes: dry run, show, then `--apply`

`jira tempo log`, `jira tempo edit ID [--hours H] [--comment C] [--account A]` and `jira tempo delete ID` are **dry runs unless `--apply` is given** (edit prints `before:`/`after:`, delete prints the entry; both refuse someone else's worklog without `--force`). Without it, it sends only reads: the schedule, the worklog search, the accounts and the approval period (`jira tempo period`). The CLI derives values the user never typed: the account (last used on the issue, then the issue's Account field), the 09:00 start and the `fill` hours. So:

1. Run the dry run: `jira tempo log --issue KEY --date D --hours H|fill [--comment C] [--account A] [--start HH:MM] [--billable H] [--force]`, or `jira tempo log --plan FILE|- [--force]` for a batch (`--plan` can't be combined with the single-entry flags). A batch is a JSON array of `{"date","issue","hours"[,"comment","account","start","billable"]}`; `hours` is a number or `"fill"`, unknown keys are rejected. An empty comment gives a warning (Tempo stores `Working on issue KEY`). `--billable 0` is non-billable. `fill` is the rest of the day's required hours after what is logged and the other planned entries (one per day); on a non-working day it is an error, so give explicit hours. Add `--json` to save the dry run: the saved output can be fed back with `--plan -`.
2. Show the user the result: per day `DATE logged→total (+new) / required`, then the entries with the account and its source, plus any skips and warnings.
3. Add `--apply` only after the user says yes to that dry run.

What the dry run catches:
- **Hard errors** (exit 1, nothing written): two `fill` entries, `day already full`, `fill` on a non-working day (`no required hours`), a duplicate inside the plan, and `fill` on a date with no schedule in Tempo.
- **`--force` error:** an `--apply` into a period whose status isn't `OPEN` (a dry run only warns; the same holds for `edit` and `delete`). `--force` lifts it.
- **Warnings** (never errors): a day that goes over its required hours, explicit hours on a non-working day or a date with no schedule, an explicit `--account` that is not OPEN (`account X is STATUS, not OPEN; Tempo may reject it at --apply`), and no account found for an issue (the worklog is then sent without one, `-(none)` in the dry run). A closed or missing account can make `--apply` stop partway if Tempo rejects the write; fix the cause and re-run, since what was already written is skipped. The CLI doesn't refuse what Tempo accepts, so check these before saying yes.
- **Skips:** an entry that is already logged (same date, issue, comment and hours; for `fill`, same date, issue and comment) is skipped and reported. So re-applying a partly applied plan is safe.

`--apply` is not atomic: it writes entry by entry and stops at the first failure, printing the IDs created so far; re-running the same plan skips what was written. Once part of a plan has been applied, change a comment with `tempo edit ID --comment C`, not by editing the plan and re-applying (the changed entry would no longer match and would be booked twice). Tempo Cloud writes have not been run live yet, so expect surprises on the first one. Edit sends the whole worklog back, so fields you didn't change are kept. It needs at least one of `--hours` (a number, not `fill`), `--comment`, `--account`; raising `--hours` warns when the day goes over its required hours and is checked for duplicates; billable follows the new hours only if it equalled the old hours; a closed `--account` is a warning. `billable` on `log` is left to Tempo unless given, and Tempo then sets it to the hours. A worklog ID that doesn't exist reports `tempo: worklog N not found`.

## Jira Cloud specifics

- Users are identified by accountId and shown as displayName; the account is the Tempo worker too.
- Descriptions and comments are plain wiki markup strings (REST v2), not ADF. Mentions are written `[~accountid:ID]` in the markup (`--raw`); other output shows them as `@Display Name`, and an id that can't be resolved stays as `[~accountid:ID]`.
- Auth is Basic `email:token` for Jira and a Bearer Tempo token for Tempo; the two never cross hosts.
- Tempo's account on a worklog is the ACCOUNT-type work attribute, found at run time.
- API errors print as `error: jira: HTTP <code>: <messages>` (`tempo:` for Tempo calls; exit 1); a 401 adds `unauthorized (check token/credentials)`, and a 401 or 403 ends with where the credential came from, e.g. `(token from JIRA_TOKEN in the environment, which overrides the keychain login saved by jira login)`, and `scope does not match` is explained above. A 200 that isn't JSON (proxy, wrong URL) reports `HTTP 200 but response is not JSON`.
- Usage and flag errors print two lines, `error: <msg>` plus `run 'jira help' for usage` or `run 'jira <cmd> -h' for flags` (exit 2). Commands without arguments (`me`, `serverinfo`, `login`, `version`, `check`) reject extra positionals.

## Known gaps

- Jira and Tempo write commands (create, comment, transition --to, assign, attach, `tempo log/edit/delete --apply`) are tested against fake servers only; they have not been run against the live Cloud site.
- Board and sprint commands need a token with the Jira Software read scopes; with a scoped token that lacks them they fail with `scope does not match`.
- Tempo: whether an empty worklog description is accepted, and whether `--force` is enough to write into an approved period, are unverified. Accounts that are not OPEN are listed with their status (`tempo accounts --all`) but never defaulted; an explicit closed `--account` is sent with a warning.
- `issue create` does not validate `--field` values against createmeta; Jira's field errors are printed as returned.
- The streamed upload and the no-echo `login` prompt are tested offline only.
