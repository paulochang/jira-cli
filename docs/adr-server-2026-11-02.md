<!-- Historical: the codebase-memory ADR as it stood before the Jira Cloud migration (read on 2026-12-09). It covered the retired Jira Server 9.17.4 / Tempo Server version. The live ADR (manage_adr) now describes Cloud and was condensed to fit its 8000-character cap; this file keeps the Server-era detail. -->

# ADR: jira-cli architecture and decisions

Status: accepted (2026-10-15), revised 2026-10-16 after the whole-codebase review. Module `github.com/paulochang/jira-cli`, Go, stdlib only (no third-party dependencies).

## Purpose
A small CLI (`jira`) for your company's Jira **Server 9.17.4** (jira.example.com), used by a human and by Claude Code (`jira-cli` skill), so output size matters.

## Layout
The per-file list is in CLAUDE.md (Architecture). `cmd/jira`: command wiring and all stdout formatting, one file per command group. `internal/client`: the only HTTP code (`send` for auth and errors, one method per endpoint, `paged`). `internal/config`: file + env + keychain. `macos/`: Setup app and pkg postinstall; `scripts/package-macos.sh`: the installer. `skill/jira-cli/SKILL.md`: the skill's source. Tests are offline (`httptest`, fake keychain).

## Decisions and why
1. **REST v2 only** (`/rest/api/2`, `/rest/agile/1.0`). Server 9.x has no v3/ADF or Cloud endpoints; descriptions and comments are wiki-markup strings.
2. **Auth: PAT as `Bearer`, basic auth fallback.** Users are `name`, never `accountId`. A token from file or env beats user/password, so `login` keeps only one kind: `--token` clears saved user/password, `--user`/`--password` clear a saved token, and a `--url` on another scheme/host drops all saved credentials plus saved `insecure`/`ca_file` unless passed again (a PAT must never reach another server, least of all unverified). A different `--user` drops the saved password; `--password` without any username is a usage error; `--insecure=false`/`--ca-file ""` clear saved values (`fs.Visit`). Passwords are never trimmed.
3. **Search is POST `/rest/api/2/search`**, paged on `total` (100, honouring `--limit`), requesting only needed fields. No `startAt`/`maxResults` in the combined result.
4. **Stdlib `flag`, no cobra**, with a custom `parse` so flags and positionals interleave (`--` makes every remaining arg positional). Exit 2 for `usageError` and every flag error (`flagError`), 0 for help, 1 otherwise (`exitCode`). Errors are `error: <msg>` plus one hint line, never the whole usage or flag list.
5. **One `send` path** for auth and Jira's `{errorMessages, errors}` → `*client.Error`; non-JSON error bodies are summarised (auth-denied header, HTML `<title>`, snippet, `http.StatusText`); every 401 carries the credentials hint (an SSO page title says nothing about credentials); a non-JSON 2xx is an error, even when the response is discarded (whitespace-only counts as empty). **Redirects are not followed**: Go replays a 301/302/303 POST/PUT as a bodyless GET and reports success. A 3xx is an error naming the `Location`. Transport cloned from `http.DefaultTransport`.
6. **Config from env or `~/.config/jira-cli/config.json` (0600); `.env` is not loaded** (callers source it). Non-empty trimmed env overrides the file (`JIRA_PASSWORD` loses only a trailing CR/CRLF); empty never clears; `JIRA_INSECURE` can only enable. `login` uses `LoadFile` so env is never persisted; `Save` is atomic (temp + rename) and writes through a symlinked config; `--ca-file` stored absolute; secret prompts disable echo via `stty` on a terminal (no `x/term`), restored on SIGINT/TERM/QUIT.
7. **Transitions match by ID, then name (case-insensitive)**; a shared name is an error listing `name (id -> target)`; without `--to` it is read-only.
8. **Attachments send `X-Atlassian-Token: no-check`** and stream with an exact `Content-Length` (not chunked: proxies may reject it, and writes can't be tested live) on a client without total timeout; JSON requests keep 60s. Pipes/FIFOs/devices are spooled to a temp file for the length (stat first: a FIFO blocks in `Open`).
9. **Token-lean output**: unpadded TSV, `key: value`, `YYYY-MM-DD` dates (only for whole timestamps); wiki styling stripped (panel/code/noformat keep titles and code language; only real image markup; `{code}`/`{noformat}` content untouched); `--json` is pruned (`noisyKeys`, nulls, empties) plus **shape-aware** noise for user (any non-top-level `isUser`)/status/issuetype/priority/issue objects, never global, because field ids, transition ids, issue keys and descriptions must survive. `--json` timestamps keep minute and offset (user decision 2026-10-16), no HTML escaping, empty top-level lists `[]` (and `issue list` keeps `"issues":[]`). `--raw` skips pruning but re-encodes the client's result (Jira's full body only for `me`, `serverinfo`, `issue create`, `project list`, `issue view` without `--fields`); `done()` prints a summary. Measured 5-issue `--json`: 2804 → 1159 bytes after the shape rules.
10. **`--fields`** on `issue list`/`view` limits request and output; `flat` renders users as the **username** (user decision 2026-10-16: values feed `--assignee`/JQL), other objects as display name, compound fields one entry per line (indented in `view`, ` | `-joined in `list`). Default `issue view` adds parent, subtasks and links.
11. **Jira writes have no confirm or dry-run**; they are tested only against fakes, and the skill and CLAUDE.md require asking first (including `login`, which saves the PAT). Tempo writes are the exception (14).
12. **Createmeta via Jira 9 endpoints** as `issue fields` (`--required` filters table and JSON; ALLOWED is uncapped: ACM Bug is ~5.9 KB, largest cell components ~2 KB). `--field ID=VALUE` is JSON only if it is exactly one value (`UseNumber`); force a string with `'"42"'`. No pre-validation.
13. **List commands fetch all by default** (`issue list`: 50); `--limit N` stops paging early, negative is a usage error; `board list --name/--project` filter server-side.
14. **Tempo Timesheets Server v4 via the same `Client`** (same PAT and error path; user decisions 2026-10-24). Worker is the Jira user key, not the username; accounts come from the public accounts API, not the JSONP `billingKeyList`. Every write is a dry run unless `--apply`, because the CLI derives account, start and hours; a hard day cap, and duplicates skipped before `fill`. Jira's own worklog API can't set the required `_Contract_` account. Detail in CLAUDE.md.

## Consequences and known gaps
- No dependencies: trivial builds, but no generated help or completion.
- Jira writes have never run against the live server (Tempo create, edit and delete each ran once, 2026-10-24); streamed upload, attach spooling and the `stty` prompt are tested only offline/piped.
- `--field` values are not validated; Jira's field errors are printed as returned.
- Tempo: whether global accounts need a separate call is unverified.
- Not implemented by choice: board/sprint writes, attachment download.

## Gaps closed on 2026-10-15
Createmeta, `issue view --json` defaults, `project list --lead`, tests, `login` not persisting env, first review's fixes.

## Gaps closed on 2026-10-16
Both 2026-10-16 reviews (`docs/code-review-2026-10-16*.md`) fixed; reads verified live on 9.17.4.

## Distribution, keychain and check (2026-11-02)
User decisions 2026-11-02.
- **Installer:** a notarized `.pkg` (in a `.dmg`) installs `/usr/local/bin/jira` and `/Applications/Jira Setup.app`; a dmg alone can't put a CLI on PATH. Identities by SHA-1 (renewals share names); dmg signed only when notarized; app non-relocatable.
- **Token in the macOS keychain** via `/usr/bin/security` (stdlib only), on stdin, read back because `security -i` can exit 0 without storing. The file keeps `token_in_keychain`; lookup by the effective URL's origin, so another `JIRA_URL` never gets it. Keychain failure falls back to the file.
- **`jira check`** reads only: PATs have no scopes, so it maps `mypermissions` (optionally per project) to command groups, plus a Tempo read.
- **Setup app = thin SwiftUI UI over the CLI** (`check --token-stdin`, then `login --token-stdin` on success).
- **Skill as a Claude Code plugin** (not `~/.claude/skills`: both would load). Claude Code caches a copy, so a new skill needs a higher version plus `plugin update`.
- Tests set `config.Keychain = nil` in `TestMain`.
