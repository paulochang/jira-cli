# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`jira` is a Go CLI (stdlib only, no third-party dependencies) for **Jira Server 9.17.4** at jira.example.com. It is used by a human and by Claude Code through the `jira-cli` skill (`~/.claude/skills/jira-cli/SKILL.md`), which is why default output is deliberately token-lean. Design decisions and their reasons are recorded in the codebase-memory ADR for this project (`manage_adr`, project `<index-project>`). Read it with `mode: "get"`, since the default `outline` returns only headings. Change it only with `set_sections`: `update` replaces the whole document, and the ADR is not in git.

## Commands

```bash
go build ./...                      # compile everything
go vet ./... && gofmt -l .          # lint (gofmt -l must print nothing)
go test ./...                       # all tests, fully offline
go test ./cmd/jira -run TestIssueTransition -v   # a single test / group
go install ./cmd/jira               # install the global binary to ~/go/bin/jira
```

Tests never touch a real Jira: they use `httptest` servers, and CLI-level tests override `JIRA_URL`, `JIRA_TOKEN` and `JIRA_CONFIG`. Keep it that way.

Running the CLI against the real server needs credentials in the environment. The CLI does **not** read `.env` itself; load it silently in the same shell call: `set -a; . ./.env; set +a; jira me`. Bare `jira` is the installed `~/go/bin/jira`, so after changing code run `go install ./cmd/jira` first, or use `go run ./cmd/jira me` instead. `project list`, `board list` and `sprint list` have no `--limit` and fetch everything, so filter their tables with `grep`/`head`; `--json`/`--raw` output is a single line that `head` won't trim. Prefer `--fields` to `--raw`.

Never print `.env`. Only run read commands against the live server. Writes follow the skill's "Write commands: ask first" rule: run `issue create`, `comment`, `transition --to`, `assign`, `attach` or `login` only when the user explicitly asked for that specific action, and confirm the key and values first if there is any doubt. `login` sends no request, but it saves the URL and credentials in plaintext to `~/.config/jira-cli/config.json` (or `$JIRA_CONFIG`). Don't run it on your own to get past `no Jira URL configured` or `no credentials configured`: those errors mean the `.env` variables weren't loaded.

## Architecture

- `cmd/jira/main.go` holds all command wiring and **all stdout formatting**. `run()` dispatches to `cmdIssue`/`cmdProject`/..., each built on `newFlags` (adds `--json`, `--raw`, `--insecure`, `--ca-file`) and `parse` (a custom loop that lets flags and positionals interleave, since stdlib `flag` stops at the first positional). `main()` picks the exit code: 2 for `usageError` and for flag-parse errors (`parse` wraps them in `flagError`; flag has already printed the command's flags, so no global usage), 0 for `jira help`/`-h` and for `-h` on a full command (`jira issue list -h`, via `flag.ErrHelp`), and 1 for everything else. After a group, `-h` is an unknown subcommand: `jira issue -h` exits 2.
- `internal/client` is the only code that talks HTTP. `Do` (JSON) and `Upload` (multipart) both go through `send`, which sets auth (Bearer PAT, basic auth fallback) and converts non-2xx responses into `*client.Error` by parsing Jira's `{errorMessages, errors}` body. Redirects are never followed (Go would replay a POST/PUT as a bodyless GET); a 3xx becomes an error naming the `Location`. `api.go` has one method per endpoint; `isLast` endpoints use the shared `paged` helper (agile endpoints with page size 50), and `Search` loops on `total`.
- `internal/config`: `Load()` = config file plus env overlay. `c.client()` calls it, so every command except `login` uses it. Each non-empty env var replaces its field. An empty one never clears a file value, and `JIRA_INSECURE` (`1`/`true`) can only turn insecure mode on. A token from either source beats user/password, because `authorize` sends Bearer whenever a token is set. `LoadFile()` = file only, used by `login` so environment values are never persisted. `Save` writes 0600.

## Conventions that aren't obvious

- **Jira Server, not Cloud.** REST v2 only (`/rest/api/2`, `/rest/agile/1.0`); users are `name` (username), never `accountId`; descriptions and comments are plain wiki-markup strings (no ADF); search is `POST /rest/api/2/search`; createmeta uses the Jira 9 `/issue/createmeta/{project}/issuetypes[/{id}]` endpoints. Don't import Cloud-flavoured examples.
- **Output is token-lean by default**: tab-separated tables (no padding), `key: value` lines, dates trimmed to `YYYY-MM-DD`. `--json` goes through `prune`, which drops the `noisyKeys` (`self`, `avatarUrls`, `iconUrl`, `expand`, `statusCategory`), nulls and empties; emptied array elements stay as `null`. `--raw` implies `--json` and skips `prune`, but it re-encodes whatever the client method returned. That is Jira's full body only for `me`, `serverinfo`, `issue create`, `project list` and `issue view` without `--fields`. For the rest:
  - `issue list` keeps its field selection in the typed `SearchResult`.
  - The transition list is the typed `Transition` slice.
  - Paginated lists (`issue fields`, `board list`, `sprint list`) drop the envelope.
  - `done()` commands print their summary.

  `--fields a,b,c` on `issue list`/`issue view` restricts both the request and the output via `flat`. `flat` collapses an object to its display name, so users show as `displayName`, not the username `--user`/`--assignee` need (the default columns and `--json` carry `name`). New commands should follow the same pattern: request only the fields shown, and route JSON through `c.printJSON`.
- `comment`, `transition --to`, `assign` and `attach` discard Jira's response. Comment and attach do return JSON with the new IDs, but the client drops it. They report through `done()`, which prints a synthesized summary object for both `--json` and `--raw`. That object is compact and unpruned so `"assignee":null` survives.
- `issue transition KEY` without `--to` is read-only (lists transitions); with `--to` it matches by name (case-insensitive) or ID.
- `issue create --field ID=VALUE` values are parsed as JSON when valid (`parseExtra`). To force a string, quote the JSON string for the shell: `--field customfield_5='"42"'`. Unquoted `customfield_5="42"` reaches the CLI as `customfield_5=42` and becomes a number.

## Testing patterns

- `internal/client/client_test.go`: `newServer` helper records method, path, query, headers and body of each request; assert exact request shapes there when adding endpoints.
- `cmd/jira/write_test.go`: `runCLI` runs `run(args)` against a fake server with stdout captured. It pins `JIRA_URL`/`JIRA_TOKEN` to the fake server, points `JIRA_CONFIG` at a temp file and blanks the remaining `JIRA_*` vars. The package var `seedConfig` pre-populates that file, but outside `login` (which reads only the file) just its `insecure`/`ca_file` keys take effect: the pinned env URL and token win, and a token beats user/password. Reset it with `t.Cleanup(func() { seedConfig = "" })`, or it leaks into every later test.
- `cmd/jira/read_test.go`: CLI-level tests for read commands, using the same `runCLI`. `me`, `serverinfo`, `issue view`, `board list` and the default `issue list` table still have none, so a green `go test` doesn't cover their output.
- `cmd/jira/main_test.go`: pure helper tests (`prune`, `flat`, `compactWiki`, `parseExtra`, ...).
