# Configuration details, `jira check`, Jira Cloud specifics and known gaps

Purpose: where the login is stored, what `jira check` reports, Jira Cloud behaviours and error messages, and what is not verified.

The rules in SKILL.md apply, in particular "Write commands: ask first".

## Configuration details

The credentials are already saved. Jira Setup (installed with the CLI in `/Applications`) or `jira login` stores the site URL and the Atlassian email in `~/.config/jira-cli/config.json` and, on macOS, the Jira API token and the Tempo API token in the login keychain (service `jira-cli`; the config file holds them instead when the keychain fails or off macOS). So run `jira ...` directly, with nothing to load first. `jira me` is the cheapest check that they work.

`jira login` verifies the Jira login with one read (never the Tempo token: use `jira check`) and saves to `~/.config/jira-cli/config.json` with 0600 permissions. On macOS the tokens go into the login keychain, service `jira-cli`, the Jira token under the site origin and the Tempo token under `tempo:` plus it; if the keychain fails, or off macOS, the token stays in that file and `login` warns. `--tempo-token-stdin` alone keeps the saved Jira login and sends no request. A `--url` must be https; one on a different site drops all saved credentials. `login` also takes `--insecure` and `--ca-file`. Each `-stdin` flag reads all of stdin, so give one per run. Environment variables are never saved.

Scoped API tokens only work through Atlassian's gateway (`https://api.atlassian.com/ex/jira/<cloudId>`); the CLI finds that route itself and `check` shows it (`route: site` or `gateway`). A 401 `scope does not match` means the **token** lacks a scope for that API (for example the Jira Software read scopes for boards and sprints, or a write scope), not that the user lacks permission; the user must recreate the token.

Environment variables override the saved values when set and non-empty: `JIRA_URL`, `JIRA_EMAIL`, `JIRA_TOKEN`, `JIRA_API_URL` (the gateway URL, optional), `TEMPO_TOKEN`, `TEMPO_URL`, `JIRA_INSECURE` (can only turn insecure mode on), `JIRA_CA_FILE` and `JIRA_CONFIG`. A `JIRA_URL` for a different site than the saved login ignores every saved credential (email, tokens, route), so set `JIRA_EMAIL` and `JIRA_TOKEN` too. The CLI never reads dotenv files itself.

## `jira check`

| Command | Purpose |
|---|---|
| `jira check [--project KEY]` | Verifies the credentials and prints `site`, `route` (site or gateway), `user`, then `yes`/`no` lines for which command groups the user's Jira permissions (and the Tempo read) allow, plus "jira login" and "tempo token" lines saying where the email and tokens came from (`env`, `keychain`, `file`, `flag`, `stdin`; never a value) and what an environment token hides, plus `board/sprint: yes` or `no (token scope)` and `tempo: ok`, `not configured` or the error. It prints the whole report, then exits 1 when something configured fails (the board/sprint row with a scope or server error, but not a plain 403 "no access"; or a Tempo token that is set but rejected; a Tempo token that was never set is not a failure); its two `note:` lines go to stderr. The permissions are the **user's**, not the token's scopes: a scoped token can show `comment: yes` and still fail the write with `scope does not match`. Without `--project` Jira answers with no project context. `--url U --email E --token-stdin` or `--tempo-token-stdin` checks a token before saving it. Its `--json` is not pruned, so `"allowed":false` is kept, and adds a `credentials` key with the same sources |

## Jira Cloud specifics

- Users are identified by accountId and shown as displayName; the account is the Tempo worker too.
- Descriptions and comments are plain wiki markup strings (REST v2), not ADF. Mentions are written `[~accountid:ID]` in the markup (`--raw`); other output shows them as `@Display Name`, and an id that can't be resolved stays as `[~accountid:ID]`.
- Auth is Basic `email:token` for Jira and a Bearer Tempo token for Tempo; the two never cross hosts.
- Tempo's account on a worklog is the ACCOUNT-type work attribute, found at run time.
- API errors print as `error: jira: HTTP <code>: <messages>` (`tempo:` for Tempo calls; exit 1); a 401 adds `unauthorized (check token/credentials)`, and a 401 or 403 ends with where the credential came from, e.g. `(token from JIRA_TOKEN in the environment, which overrides the keychain login saved by jira login)`. When the source names `JIRA_TOKEN` (or `TEMPO_TOKEN`) from the environment, rerun the command without the injected variables so the saved login is used, and do not touch the token. A 200 that isn't JSON (proxy, wrong URL) reports `HTTP 200 but response is not JSON`.
- Usage and flag errors print two lines, `error: <msg>` plus `run 'jira <cmd> -h' for usage` or `for flags` (`jira help` when no command is known; exit 2). An unknown subcommand lists the valid ones. `-h` of a command prints its usage line, one line per flag and what it prints (`Columns:`, `JSON fields:`, the `more:` hint of a capped list), on stdout (exit 0; `jira help issue list` is the same as `jira issue list -h`). Commands without arguments (`me`, `serverinfo`, `login`, `version`, `check`) reject extra positionals.

## Known gaps

- Jira and Tempo write commands (create, comment, transition --to, assign, attach, `api post/put/delete`, `tempo log/edit/delete --apply`) are tested against fake servers only; they have not been run against the live Cloud site.
- Board and sprint commands need a token with the Jira Software read scopes; with a scoped token that lacks them they fail with `scope does not match`.
- Tempo: whether an empty worklog description is accepted, and whether `--force` is enough to write into an approved period, are unverified. Accounts that are not OPEN are listed with their status (`tempo accounts --all`) but never defaulted; an explicit closed `--account` is sent with a warning.
- `issue create` does not validate `--field` values against createmeta; Jira's field errors are printed as returned.
- The streamed upload is tested offline only, and the no-echo `login` prompt has no test.
