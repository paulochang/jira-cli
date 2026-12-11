# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`jira` is a Go CLI (stdlib only, no third-party dependencies) for **Jira Cloud** (REST v2) at example.atlassian.net and **Tempo Cloud** (`https://api.tempo.io/4`). It replaced the Jira Server / Tempo Server version on 2026-12-09; Server is retired and no longer supported. A human uses it, and so does Claude Code through the `jira-cli` skill, which is why default output is deliberately token-lean.

- The plan is `docs/plan-cloud.md`. The live probe facts are `docs/cloud-probe-2026-12-09.md`; its sanitised responses are the fixtures in `testdata/cloud/`.
- Design decisions and their reasons are in the codebase-memory ADR (`manage_adr`, project `<index-project>`). Read it with `mode: "get"`; the default `outline` returns only headings. The ADR is not in git, so change it only with `set_sections` (`update` replaces the whole document). `set_sections` matches only `##` headings: naming the `#` title (to edit the Status line) appends a duplicate `##` section, so check the result with `outline` afterwards.

## The skill

- The source is `skill/jira-cli/SKILL.md`. Edit that copy and commit it with the code change it describes.
- It is installed as the `jira-cli` Claude Code plugin, never as `~/.claude/skills/jira-cli` (a copy there would load the skill twice; Jira Setup warns about it).
- Claude Code runs its own copy: the `installPath` of `jira-cli@jira-cli-marketplace` in `~/.claude/plugins/installed_plugins.json` (`~/.claude/plugins/cache/jira-cli-marketplace/jira-cli/<version>/skills/jira-cli/SKILL.md`). `cmp` it against the repo before editing in case it drifted. An edited skill reaches it only through a `.pkg` with a higher version, then `plugin update` and a new session.
- The `.pkg` also ships the skill to colleagues, so keep it generic: no personal paths, no `.env`/1Password routes (those belong to each machine's own setup). Credentials come from Jira Setup / `jira login`.

## Commands

```bash
go build ./...                      # compile everything
go vet ./... && gofmt -l .          # lint (gofmt -l must print nothing)
go test ./...                       # all tests, fully offline
go test ./cmd/jira -run TestIssueTransition -v   # a single test / group
go install ./cmd/jira               # install the global binary to ~/go/bin/jira
claude plugin update jira-cli@jira-cli-marketplace --scope user   # after installing a newer .pkg: load its skill (needs a higher VERSION)
TEAM_ID=BY93586442 NOTARY_PROFILE=jira-notary scripts/package-macos.sh VERSION  # dist/jira-VERSION.pkg (installs /usr/local/bin/jira, /Applications/Jira Setup.app and the Claude Code plugin in /usr/local/share/jira-cli/claude-plugin) inside dist/jira-VERSION.dmg, plus dist/jira-cli-VERSION.plugin and dist/jira-cli-skill-VERSION.zip for a manual upload to the Claude app; signs/notarizes when identities and the profile exist; needs Xcode's swiftc
```

- On this machine `~/go/bin` comes before `/usr/local/bin` on `PATH`, so bare `jira` is the `go install` binary, not the `.pkg`'s. After changing code run `go install ./cmd/jira` first, or use `go run ./cmd/jira …`.
- Against the real site the CLI needs `JIRA_URL` (the site), `JIRA_EMAIL` and `JIRA_TOKEN` (an Atlassian API token), plus `TEMPO_TOKEN` for `tempo`, from the environment however the machine provides secrets, or the login saved by `jira login` (keychain), which is what the shipped skill relies on. Optional: `JIRA_API_URL` (the gateway `https://api.atlassian.com/ex/jira/<cloudId>`, skips the per-run route lookup), `TEMPO_URL`, `JIRA_CONFIG`, `JIRA_CA_FILE`, `JIRA_INSECURE`. The CLI never reads a dotenv file itself.
- Flags, limits and output modes are documented in the skill. Note that `--json`/`--raw` output is a single line that `head` won't trim; prefer `--fields` to `--raw`.

## Live site rules

- Never print the token or dump the environment.
- Only run read commands against the live site. Writes follow the skill's "Write commands: ask first" rule: run `issue create`, `comment`, `transition --to`, `assign`, `attach`, `tempo log --apply`, `tempo edit --apply`, `tempo delete --apply` or `login` only when the user explicitly asked for that specific action, and confirm the key and values first if there is any doubt.
- `tempo log`, `tempo edit` and `tempo delete` without `--apply` are dry runs that send only reads. For a Tempo write, run the dry run first, show it to the user, and add `--apply` only after a yes. Once part of a plan has been applied, change an entry with `tempo edit ID`, not by editing the plan and re-applying: the changed entry no longer matches its duplicate and would be booked twice.
- **No Cloud write (Jira or Tempo) has been run live yet.** The Tempo write shapes come from apidocs.tempo.io; the first live write happens only when the user asks for it.
- `check` is read-only (`myself`, `mypermissions`, one agile board read, Tempo `work-attributes`), so it can run freely. Don't run it to get past `no Jira URL configured` or `no credentials configured`: those mean the environment isn't set. It reports the user's permissions, not the token's scopes, so a scoped token can show `comment: yes` and still fail with `scope does not match` (the agile row is probed directly for that reason).
- `login` sends one read (`GET myself`, to prove the credentials and find the route) when a Jira credential is given, and none for a Tempo-only login.

## Architecture

- **`cmd/jira`** holds all command wiring and **all stdout formatting**, one file per command group: `main.go` (dispatch, flags, exit codes, shared helpers such as `needArgs`, `multi`, `done`), `output.go` (tables, `kv`, `prune`, `printJSON`, `flat`, `compactWiki`), `login.go`, `user.go` (`resolveUser`), `check.go`, `version.go`, `issue.go`, `list.go`, and for Tempo `tempo.go` (dispatch, read commands), `tempoplan.go` (pure plan logic: guards, day cap, `fill`, duplicates, plan decoding), `tempolog.go` and `tempoedit.go`.
  - Every command is built on `newFlags` (adds `--json`, `--raw`, `--insecure`, `--ca-file`) and `parse`, a custom loop that lets flags and positionals interleave, since stdlib `flag` stops at the first positional. After `--` every remaining arg is positional.
  - `main()` is `os.Exit(exitCode(run(...), stderr))`: 2 for `usageError` and flag errors (`flagError`), 0 for help and `-h`, 1 for everything else. FlagSets write to `io.Discard`; error and help output goes to the package var `stderr`. A group command (`issue`, `tempo`, `project`, `board`, `sprint`) with `-h` or no subcommand returns `groupHelp` (`checkGroup`), which prints that group's lines of `usage` (exit 0 for `-h`, 2 when the subcommand is missing).
  - `check --json` is the contract of `macos/JiraSetup.swift`, which decodes it: change both together. It is encoded unpruned so `"allowed":false` survives.
  - `jira version` prints `main.version`, set by `scripts/package-macos.sh` via `-ldflags -X`, else the VCS-stamped module version, else `dev` (`go run`).
- **`internal/client`** is the only code that talks HTTP, to two targets with their own credentials so neither secret can reach the other host: Jira (`Do`, `Upload`: Basic `email:token`, base = the site or the gateway) and Tempo (`DoTempo`: Bearer token, base `https://api.tempo.io/4` or `TEMPO_URL`). All go through `send`, which turns non-2xx responses into `*client.Error`, parsing Jira's, Cloud's and Tempo's error bodies; every 401 carries a credentials hint, and `scope does not match` gets `token lacks the scope for this API`.
  - **Route resolution** (`settleRoute`, Jira only): with no `api_url`, a 401 from the site makes the client fetch `<site>/_edge/tenant_info` unauthenticated, build `https://api.atlassian.com/ex/jira/<cloudId>` (`client.GatewayBase`, a var for tests) and retry once. Only success or a 4xx other than 401, 408 and 429 settles the route as it is; a 3xx, 5xx, 408, 429 or network error leaves it unsettled, so the next call retries. After a 401 the route is settled whatever happens (one attempt per run). `login` saves the result (`api_url`, only when the gateway was needed), `check` reports it, and a configured `api_url` means no lookup and no fallback to the site.
  - Redirects are never followed (Go would replay a POST/PUT as a bodyless GET); a 3xx becomes an error naming the `Location`.
  - A 2xx body that isn't JSON is an error, even for writes whose response is discarded.
  - `Upload` streams the file with an exact `Content-Length` (never chunked, never buffered whole); `issue attach` spools pipes, FIFOs and devices to a temp file first to get that length. JSON requests have a 60s total timeout, uploads none (both share a 60s `ResponseHeaderTimeout`).
  - `api.go` has one method per Jira endpoint; the shared `paged` helper handles the `isLast` and `total` envelopes. Tempo endpoints are in `tempo.go`. `tempoPages` pages with `offset`/`limit` against the configured Tempo base and **never follows `metadata.next` or `self`**: Tempo returns them on `api.eu.tempo.io`, so following them would send the Tempo token to a host nobody configured.
- **`internal/config`**: `Load()` = config file plus env overlay; every command except `login` uses it. `LoadFile()` = file only, used by `login` so environment values are never persisted.
  - A non-empty env var replaces its field; an empty one never clears a file value; `JIRA_INSECURE` can only turn insecure mode on. Env values are whitespace-trimmed (CRLF dotenv files). When `JIRA_URL` is not `SameServer` as the file's `url`, the file's `api_url`, email, tokens and keychain markers are dropped, so only env-supplied values survive.
  - `CheckURL` requires https for `JIRA_URL`, `JIRA_API_URL` and `TEMPO_URL`; http is allowed only on loopback, which keeps the test fakes working.
  - `Save` is atomic (a 0600 temp file in the same 0700 directory, then rename) and writes through a symlinked config file to its target.
  - `keychain.go`: the package var `Keychain` (`Security` on darwin, nil elsewhere) stores tokens as generic passwords, service `jira-cli`, account `Origin(url)` for Jira and `TempoAccount(url)` (`tempo:` + origin) for Tempo. `Load` reads one only when the file has its marker and no token came from env or file. `Security.Set` passes the token on stdin to `security -i` (never argv), never shows that tool's output (it may echo the command), and reads the token back, since `-i` can exit 0 without storing anything.
  - `login`: `--url` must be https (loopback http excepted); a `--url` on another server drops every saved credential; old keychain items are deleted only after `config.Save` succeeds.
- **`macos/`**: `JiraSetup.swift` is the whole Setup app (SwiftUI, macOS 15+). It runs `jira check --json` on launch, saves a Jira login only after `check --url … --email … --token-stdin` passes and a Tempo token only after `check --tempo-token-stdin` reports Tempo ok, and installs or updates the `jira-cli@jira-cli-marketplace` plugin in user scope (`claude plugin marketplace add /usr/local/share/jira-cli/claude-plugin`, then `plugin install`/`update … --json`). Not verified: the Tempo API Integration link; whether the desktop app's Code tab shares `~/.claude` with the terminal CLI. The desktop app's chat and Cowork aren't covered (Cowork appears to run in a VM without `/usr/local/bin/jira` or the keychain; not verified).
  - `scripts/package-macos.sh` builds the app (`swiftc` per arch plus `lipo`) and generates the plugin's directory marketplace with both manifests stamped with `$VERSION`, since `plugin update` compares versions. Claude Code copies the plugin into its cache at install and update (seen on 2.1.322), so a reinstalled `.pkg` takes effect only with a higher version, after `plugin update` and a new session.

## Conventions that aren't obvious

- **Jira Cloud only, REST v2** (`/rest/api/2`, `/rest/agile/1.0`). Don't import Server or ADF-flavoured examples.
  - Users are `accountId` plus `displayName` (no `name` or `key`; `emailAddress` may be hidden by privacy settings).
  - Descriptions and comments are wiki-markup strings, not ADF. Mentions are `[~accountid:ID]`; the text and `--json` views show them as `@displayName` through one `GET /user/bulk` per command, outside `{code}`/`{noformat}`; `--raw` keeps the markup.
  - Search is `POST /rest/api/2/search/jql`, paged on `nextPageToken`, with no `total` (the old `/search` answers 410). `project list` uses `/project/search?expand=lead`. Createmeta is `/issue/createmeta/{project}/issuetypes[/{id}]`.
  - Jira auth is always Basic `email:token`; a scoped token only works through the gateway.
- **Output is token-lean by default**: tab-separated tables (no padding), `key: value` lines, dates trimmed to `YYYY-MM-DD`.
  - `--json` goes through `prune`: it drops the `noisyKeys`, nulls and empties, and trims user, status, issuetype, priority and issue objects by shape (`pruneIn`, `isUser`). User objects keep `accountId`. **Never add `id`, `key` or `description` to `noisyKeys`**: field ids, transition ids, issue keys and descriptions must survive.
  - `compactWiki` leaves the content of `{code}`/`{noformat}` blocks byte-for-byte. JSON is encoded without HTML escaping (`encodeJSON`).
  - `--raw` implies `--json` and skips `prune`, but it re-encodes what the client method returned, which is Jira's full body only for `me`, `serverinfo`, `issue create` and `issue view` without `--fields`.
  - `--fields` restricts both the request and the output (via `flat`). New commands should follow the same pattern: request only the fields shown, and route JSON through `c.printJSON`.
  - `comment`, `transition --to`, `assign` and `attach` discard Jira's response and report through `done()`, a synthesized summary that is not pruned, so `"assignee":null` survives.
- **User flags go through `resolveUser`** (`cmd/jira/user.go`): `me`, an accountId, an email or a name. For writes (`userScope.Write`: `issue create --assignee`, `issue assign --user`) only an exact match counts; reads (`tempo --user`) also accept a single fuzzy candidate. Zero or several matches are an error listing the candidates.
- **Tempo is Tempo Cloud v4**, with the Bearer Tempo token, never the Jira credentials.
  - The worker is the Jira accountId (from `myself` or the resolver). "Today" and the default week come from `myself.timeZone`, also with `--user`.
  - Worklog search must always send `authorIds` (`SearchWorklogs` rejects an empty list): it is unverified whether an unscoped search returns everyone's worklogs.
  - A worklog knows its issue by numeric id only: keys and summaries come from one batched `search/jql` per command (`IssueInfos`), and duplicates are matched by issue id, so they work when Jira hides the issue.
  - The `ACCOUNT`-typed work attribute (today `_Contract_`) is found at run time, never hard-coded. An issue's accounts are the project's `OPEN` accounts plus the issue's own Account field (a Forge field found by `schema.custom` ending `/static/account`). `/account-links` returns only `account.self` URLs: the numeric id is parsed from them, never requested. Non-OPEN accounts are never offered or defaulted.
  - Approval statuses are `OPEN`, `IN_REVIEW` and `APPROVED`; only `OPEN` is writable without `--force`. Whether Tempo then accepts a write into an approved period is unverified.
  - Jira's own worklog API isn't used for writes: it can't set the required account attribute.
- **Tempo writes are dry runs unless `--apply`**, because the CLI derives values the user didn't type (account: `--account`, else last used on the issue in the past 365 days, else the issue's own; start 09:00; `fill`). The guards are in `planDay`: at most one `fill` per day (an error on a non-working day or a full day; going over the required hours or booking a non-working day is a warning, never an error, because the CLI must not refuse what Tempo accepts), and duplicates skipped and reported **before** `fill` is resolved, so re-applying a partly applied plan is safe. `tempo edit` PUTs the full write body (`WriteBody`), so it doesn't depend on replace-vs-patch semantics; `edit`/`delete` refuse someone else's worklog without `--force`.
- `issue create --field ID=VALUE` values are parsed as JSON when valid (`parseExtra`). To force a string, quote the JSON string for the shell: `--field customfield_5='"42"'`.

## Testing patterns

- Tests never touch a real Jira or Tempo: they use `httptest` servers and run fully offline. Keep it that way.
- `cmd/jira/write_test.go`: `runCLI` runs `run(args)` against a fake server with stdout captured. It pins `JIRA_URL` and `JIRA_API_URL` (a settled route, so no `tenant_info` lookups), `JIRA_EMAIL`, `JIRA_TOKEN`, `TEMPO_TOKEN`/`TEMPO_URL` (from `seedTempoToken`/`seedTempoURL`: a second fake, so tests can prove the credentials never cross) and `JIRA_CONFIG` (a temp file), and blanks the remaining `JIRA_*` vars. `{{URL}}` in the arguments and in `seedConfig` becomes the fake server's URL. Outside `login` only `seedConfig`'s `insecure`/`ca_file` keys take effect, since the pinned env wins. **Reset `seedConfig`, `seedTempoURL` and `seedTempoToken` with `t.Cleanup`**, or they leak into every later test.
- `internal/client/client_test.go`: `newServer` records method, path, query, headers and body of each request; assert exact request shapes there when adding endpoints. Route resolution is in `route_test.go`. Fixtures are the sanitised probe responses in `testdata/cloud/`.
- Where the other CLI tests live: read commands in `read_test.go` (`TestMeOutput`, `TestServerInfoOutput` and `TestIssueListDefaultTable` pin those outputs); parse, `exitCode`, group help and stderr in `usage_test.go` (it swaps the `stderr` var); limits and paging plus some transition and attach edge cases in `listlimit_test.go` (the main transition and attach tests are in `write_test.go`); `resolveUser` in `user_test.go`; `version` in `version_test.go`; pruning, `flat` and `compactWiki` in `output_test.go`; pure helpers in `main_test.go`; login in `login_test.go` (prompts fed through `withStdin`); `check` in `check_test.go`. Drift (usage text, each command's `-h`, the dispatch switches and env reads parsed with `go/ast`, SKILL.md and README.md must agree) in `drift_test.go`: a new command, flag or env var needs its usage line, `-h`, a SKILL.md `` `jira <path>` `` span and the `Environment:` line, or one of those tests fails. Terminal-only paths (the no-echo prompt, restoring echo on a signal) have no tests.
- Tempo: `internal/client/tempo_test.go` (request shapes, error bodies), `cmd/jira/tempoplan_test.go` (pure guard logic, no server), `tempo_test.go`, `tempolog_test.go` and `tempoedit_test.go`. The last two use fakes that fail the test on any write, so a dry run is proven read-only. The clock is the package var `now`; tests pin it.
- **Keychain:** `TestMain` in `cmd/jira/keychain_test.go` and `internal/config/main_test.go` sets `config.Keychain = nil`, so no test can reach the real login keychain. Keychain tests opt in with `useFakeKeychain(t)` (in-memory); `internal/config/keychain_test.go` tests `Security` against a fake `security` script in `t.TempDir()`. Never run a test path that uses the real `Security` store.
