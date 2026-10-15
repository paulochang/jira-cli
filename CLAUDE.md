# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`jira` is a Go CLI (stdlib only, no third-party dependencies) for **Jira Server 9.17.4** at jira.example.com. It is used by a human and by Claude Code through the `jira-cli` skill (`~/.claude/skills/jira-cli/SKILL.md`), which is why default output is deliberately token-lean. Design decisions and their reasons are recorded in the codebase-memory ADR for this project (`manage_adr`, project `<index-project>`).

## Commands

```bash
go build ./...                      # compile everything
go vet ./... && gofmt -l .          # lint (gofmt -l must print nothing)
go test ./...                       # all tests, fully offline
go test ./cmd/jira -run TestIssueTransition -v   # a single test / group
go install ./cmd/jira               # install the global binary to ~/go/bin/jira
```

Tests never touch a real Jira: they use `httptest` servers, and CLI-level tests override `JIRA_URL`, `JIRA_TOKEN` and `JIRA_CONFIG`. Keep it that way.

Running the CLI against the real server needs credentials in the environment. The CLI does **not** read `.env` itself; load it silently in the same shell call: `set -a; . ./.env; set +a; jira me`. Never print `.env`, and only run read commands against the live server unless the user explicitly asks for a write.

## Architecture

- `cmd/jira/main.go` holds all command wiring and **all output formatting**. `run()` dispatches to `cmdIssue`/`cmdProject`/..., each built on `newFlags` (adds `--json`, `--raw`, `--insecure`, `--ca-file`) and `parse` (a custom loop that lets flags and positionals interleave, since stdlib `flag` stops at the first positional). Usage mistakes return `usageError` (exit 2); everything else exits 1.
- `internal/client` is the only code that talks HTTP. `Do` (JSON) and `Upload` (multipart) both go through `send`, which sets auth (Bearer PAT, basic auth fallback) and converts non-2xx responses into `*client.Error` by parsing Jira's `{errorMessages, errors}` body. `api.go` has one method per endpoint; paginated endpoints use the shared `paged` helper or loop on `total`/`isLast`.
- `internal/config`: `Load()` = config file plus env overlay (env wins), used by every command. `LoadFile()` = file only, used by `login` so environment values are never persisted. `Save` writes 0600.

## Conventions that aren't obvious

- **Jira Server, not Cloud.** REST v2 only (`/rest/api/2`, `/rest/agile/1.0`); users are `name` (username), never `accountId`; descriptions and comments are plain wiki-markup strings (no ADF); search is `POST /rest/api/2/search`; createmeta uses the Jira 9 `/issue/createmeta/{project}/issuetypes[/{id}]` endpoints. Don't import Cloud-flavoured examples.
- **Output is token-lean by default**: tab-separated tables (no padding), `key: value` lines, dates trimmed to `YYYY-MM-DD`. `--json` goes through `prune` (drops `self`, avatar/icon URLs, nulls, empties); `--raw` is the full response; `--fields a,b,c` on `issue list`/`issue view` restricts both the request and the output via `flat`. New commands should follow the same pattern: request only the fields shown, and route JSON through `c.printJSON`.
- Commands that return no body (`comment`, `transition`, `assign`, `attach`) report through `done()`, which prints compact unpruned JSON for `--json`.
- `issue transition KEY` without `--to` is read-only (lists transitions); with `--to` it matches by name (case-insensitive) or ID.
- `issue create --field ID=VALUE` values are parsed as JSON when valid (`parseExtra`), so `customfield_5="42"` is how to force a string.

## Testing patterns

- `internal/client/client_test.go`: `newServer` helper records method, path, query, headers and body of each request; assert exact request shapes there when adding endpoints.
- `cmd/jira/write_test.go`: `runCLI` runs `run(args)` against a fake server with stdout captured; set the package var `seedConfig` to pre-populate the temp config file.
- `cmd/jira/main_test.go`: pure helper tests (`prune`, `flat`, `compactWiki`, `parseExtra`, ...).
