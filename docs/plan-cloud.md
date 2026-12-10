# Plan: Jira Cloud + Tempo Cloud (Server support removed)

Status: implemented (phases 1-4) and merged to main, 2026-12-09; live verification (phase 5) is read-only so far, and no write has been run live.

User decisions (2026-12-09): **Cloud only** (Server 9.17.4 is retired), **Tempo Cloud included**, Jira **REST v2** on Cloud (descriptions and comments stay wiki-markup strings), live verification with **read commands only** against `example.atlassian.net` (1Password Environment `OP_ENV_JIRA`).

The facts below come from a read-only live probe on 2026-12-09. The probe's report is `docs/cloud-probe-2026-12-09.md`. The sanitised response fixtures (62 files) are in `testdata/cloud/`. Accountids, emails, names, summaries, accounts, customers and projects in them are replaced by placeholders. Tests load or inline the fixtures they need, the same way the Tempo Server fixtures were made.

## What the probe established

- **Auth.** The token we have is a *scoped* API token. On the site URL it gets 401. Through the gateway `https://api.atlassian.com/ex/jira/<cloudId>` it gets 200, with Basic `email:token` or with Bearer. The cloudId comes from the public, unauthenticated `GET <site>/_edge/tenant_info`.
- **Users** have `accountId`, `displayName`, `emailAddress` (may be hidden by privacy settings), `timeZone`, `active` and `accountType`, and no `name` or `key`. JQL accepts `assignee = "<accountId>"`. Mentions are written `[~accountid:…]`.
- **Search.** The old `POST /rest/api/2/search` returns 410. `POST /rest/api/2/search/jql` returns `{issues, nextPageToken, isLast}`, with no `total` and no `startAt`. `POST /search/approximate-count` returns `{count}`.
- **Projects.** `/project` is unpaged and has no `lead`. `/project/search?expand=lead` pages with `startAt/total/isLast`.
- **These are the same as on Server:** issue view (wiki strings, parent/subtasks/links/attachments), transitions, comments, and createmeta `/issuetypes[/{id}]` (which pages through `startAt`).
- **`mypermissions`** requires `permissions=`; without it the response is 400.
- **Agile** (`/rest/agile/1.0/board`, `/sprint`) returns 401 "scope does not match". The token lacks the Jira Software scopes.
- **Tempo Cloud** is `https://api.tempo.io/4` with `Bearer TEMPO_TOKEN`.
  - Lists page as `{metadata:{count,offset,limit,next}, results}`.
  - A worklog carries `tempoWorklogId`, `issue{id}` (no key), `author{accountId}`, `startDate`, `startTime`, `timeSpentSeconds`, `billableSeconds`, `description` and `attributes.values[{key,value}]`.
  - Endpoints:
    - `GET /worklogs/user/{accountId}?from&to` or `POST /worklogs/search {authorIds,from,to,issueIds}`.
    - `GET /worklogs/{id}`.
    - `GET /user-schedule/{accountId}?from&to`: `{date, requiredSeconds, type}`, where type is `WORKING_DAY`, `NON_WORKING_DAY`, `HOLIDAY` or `HOLIDAY_AND_NON_WORKING_DAY`.
    - `GET /periods?from&to`, then `GET /timesheet-approvals/user/{id}?from&to`. The bounds must equal the period exactly, so the period has to be looked up first. Status keys seen: `OPEN`, `APPROVED`.
  - `GET /work-attributes` has one attribute, `_Contract_` (type ACCOUNT, required), whose value is the **account key**.
  - Accounts:
    - `GET /accounts?status=OPEN` is paged.
    - `GET /account-links/project/{projectId}` returns only `account.self` URLs; the account id is taken from those URLs.
    - `GET /accounts/{id}` takes the numeric id.
  - The issue's **Account** field is the Forge field `customfield_10079`. Its `schema.custom` matches `ari:cloud:ecosystem::extension/…/static/account`, and its value is `{value, optionProperties{key,name,status,…}}`. `optionProperties.key` is the Tempo account key.
- Tempo's `self` and `metadata.next` links point at `api.eu.tempo.io`, not the host that was called.
- **Unverified (from Atlassian's documentation; we have only a scoped token):** classic (unscoped) tokens work on the site URL with Basic `email:token`.
- **Unverified (Tempo docs only, nothing written):** create `POST /4/worklogs {issueId, authorAccountId, startDate, startTime, timeSpentSeconds, billableSeconds?, description, attributes:[{key,value}]}`, update `PUT /4/worklogs/{id}` (full body), delete `DELETE /4/worklogs/{id}`. These get confirmed against apidocs.tempo.io during phase 3. As with Server, the first live write happens only when the user asks for it.

## Design

### Config, credentials, hosts (replaces ADR decisions 2 and 6)

Fields in `config.json`:

| Field | Meaning |
|---|---|
| `url` | The site, e.g. `https://x.atlassian.net`. Always shown to the user. |
| `api_url` | The URL requests go to: the site, or the gateway `https://api.atlassian.com/ex/jira/<cloudId>`. Resolved by `login`/`check`, not typed. |
| `email` | The Atlassian account email. |
| `token` | The Jira API token. |
| `tempo_token` | The Tempo API token. |
| `insecure`, `ca_file` | Kept, for corporate TLS proxies. |
| `token_in_keychain`, `tempo_token_in_keychain` | Markers for tokens held in the keychain. |

`username` and `password` are removed.

The env overlay reads `JIRA_URL`, `JIRA_API_URL` (optional override), `JIRA_EMAIL`, `JIRA_TOKEN`, `TEMPO_TOKEN`, `JIRA_CONFIG`, `JIRA_CA_FILE` and `JIRA_INSECURE`, with the same overlay rules as today. **The Environment uses `URL` and `JIRA_KEY`.** Either they are renamed to `JIRA_URL`/`JIRA_TOKEN` in 1Password, or the CLI also accepts them (see the open questions).

Resolving `api_url`: `login` and `check` try `myself` on the site first. On a 401 they fetch `/_edge/tenant_info` and retry through the gateway. The URL that works is what gets saved. When `api_url` is empty (env-only use, which is how this machine runs under `op run`), the client has to resolve it the same way on **every run**, which costs two extra requests: a 401 on the site, then `tenant_info`. Setting `JIRA_API_URL` (the gateway URL) in the Environment avoids that, so the plan recommends it.

Auth:
- **Jira:** always Basic `email:token`, which works on both routes. No Bearer.
- **Tempo:** Bearer `tempo_token` on `https://api.tempo.io/4` (overridable by `TEMPO_URL`, for tests and EU hosts).
- **The two credentials never cross hosts.** The client holds two base URLs, each with its own authorizer, and `send` takes the authorizer from the target.

Keychain: service `jira-cli`. The Jira token uses account `Origin(url)`; the Tempo token uses account `tempo:` + `Origin(url)`. `SameServer` logic stays: a `--url` on another site drops every saved credential, the Tempo token included.

`login` flags:

| Flag | Notes |
|---|---|
| `--url` | The site. |
| `--email` | |
| `--token` / `--token-stdin` | The Jira token. |
| `--tempo-token` / `--tempo-token-stdin` | The Tempo token. Each `-stdin` flag reads all of stdin, so they are mutually exclusive. The Setup app calls `login` once per token. |

Logging in one token keeps the other:
- **`login --tempo-token-stdin` alone,** with no `--url`/`--email`, keeps the saved site, email and Jira token.
- **A Jira-token login** on the same site keeps the saved Tempo token.

Both rules get tests. `check --tempo-token-stdin` validates a Tempo token (`/work-attributes`) before the Setup app saves it, mirroring the Jira `check`-then-`login`.

Prompts appear on a terminal, with echo off for tokens. The existing rules carry over: trimming, empty values as a usage error, and `--insecure`/`--ca-file` clearing.

Without a Tempo token, Jira commands work, and `tempo` commands fail with `no Tempo token configured (jira login --tempo-token-stdin)`.

### Client (`internal/client`)

- `Client` gets `Jira` and `Tempo` targets (base URL + authorizer). The `Do`/`Upload` callers move to `DoJira`/`DoTempo`, or `Do` takes the target as a parameter (decided in phase 1).
- **The error parsing changes:**
  - Cloud `{"code","message"}` bodies join Jira's `{errorMessages, errors}` and Tempo's `{errors:[{message}]}`.
  - The Server-only header and the `emptyErrorBody` special case go. The 401 hint stays.
  - A 401 `scope does not match` gets a hint naming the missing scope family (`token lacks the scope for this API (recreate it with Jira Software scopes)` for agile).
- Redirects, timeouts, upload streaming and the non-JSON 2xx check are kept unchanged.
- **Search** pages on `nextPageToken`, with `maxResults` up to 100 and `--limit` honoured. `SearchResult` loses `Total`; `issue list --json` keeps `"issues":[]`.
- **`Projects`** moves to `/project/search?expand=lead` through `paged`. `paged` gains `isLast` from the project envelope, and `values` is already the key.
- **`User(username)`** is replaced by:
  - `UserByAccountID`;
  - `SearchUsers(query)` on `/user/search`;
  - `AssignableUsers(issueKey, query)`.
- `CreateIssue` and `Assign` send `{"accountId":…}`. Unassign sends `{"accountId":null}`, and `-1` (automatic) stays.
- `MyPermissions` always sends `permissions=`, built from the `check` capability table.

### User identity (replaces the username parts of ADR decision 10)

- Output renders users as their **displayName** (`flat`, tables, `me`). `isUser` recognises `accountId` + `displayName`.
- Prune drops `active`, `emailAddress`, `timeZone`, `accountType` and `locale` from nested users and **keeps `accountId`**. `me --json` stays complete.
- **Every flag that takes a user** (`issue list --assignee` if present, `issue create --assignee`, `issue assign --user`, `tempo --user`) accepts:
  - `me`;
  - an accountId (it has a `:`, or matches the accountId pattern);
  - an email;
  - a name query, resolved through `/user/search`, or `/user/assignable/search` for assign/create.

  An ambiguous or empty match is an error that lists `displayName <email> accountId` for each candidate. So the displayName the CLI prints can be passed back to a flag, which keeps decision 10's property without printing ugly ids.
- JQL is passed through untouched. The skill documents `currentUser()` and accountIds.

### Commands

- `me` prints `accountId`, `displayName`, `emailAddress` and `timeZone`.
- `serverinfo`: kept. It prints `deploymentType`, `version` and the site `displayUrl`.
- `check`:
  - It shows the site, the resolved `api_url` route (`site`/`gateway`), the user, the permissions table (Jira) and a Tempo read (`/work-attributes`).
  - It adds one agile read (`/board?maxResults=1`) so a missing Jira Software scope shows up as `board/sprint: no (token scope)`.
  - `mypermissions` reports Jira **permissions**, not the **token's scopes**. A scoped token can therefore show `comment: yes` and still fail the write with `scope does not match`. `check` says so in a note, and the skill explains that this error means the token's scopes, not the user's permissions.
  - `check --json` gains `route`, `tempo` and `agile`. The Setup app decodes these, so they're its contract.
- `board list` / `sprint list`: code unchanged apart from the error hint. They're tested offline only until the token has the agile scopes.

### Tempo Cloud (replaces ADR decision 14; guards unchanged)

- The worker is the `accountId` (`myself`, or the `--user` resolver). "Today" and the default week come from `myself.timeZone`, as now.
- **Reads** use `POST /worklogs/search {authorIds:[id], from, to[, issueIds]}`, always with `authorIds`. The client pages with `offset`/`limit` against the configured Tempo base and **never follows `metadata.next` or `self`**, because those point at `api.eu.tempo.io`. Following them would send the Tempo token to a host nobody configured. Worklogs have issue ids only, so the CLI looks up keys and summaries in one batched `search/jql` call (`id in (…)`, `fields=summary`) per command.
- **Accounts for an issue**, in this order:
  1. The issue's Forge Account field, found by `schema.custom` suffix `/static/account`. Its value is `optionProperties.key`.
  2. The project's account links (`/account-links/project/{projectId}`, then `GET /accounts/{id}` per link), filtered to `OPEN`.
  3. Last used on the issue in the past 365 days.

  The default stays `--account`, then last used, then the issue's own.
- The attribute key is found at run time as the `ACCOUNT`-typed work attribute (today `_Contract_`), never hard-coded.
- **Writes** use `POST /worklogs` and `PUT /worklogs/{id}` with the full body built from the fetched worklog (as `WriteBody` does today), and `DELETE /worklogs/{id}`. The issue key is resolved to its numeric `issueId` through Jira. `startTime` defaults to `09:00:00`.
- **Approval:** `/periods?from=d&to=d` finds the period containing the date, then `/timesheet-approvals/user/{id}?from=…&to=…`. `--apply` without `--force` is allowed only when the status is `OPEN`; the guard error prints any other key it gets.
- **Schedule:** `HOLIDAY_AND_NON_WORKING_DAY` counts as non-working. `tempoplan.go` (day cap, one `fill`, duplicates before `fill`, dry run unless `--apply`, plan JSON round trip) stays as it is. Only its inputs are adapted: `client.ScheduleDay`, and `client.Worklog` with `StartDate`.
- `edit`/`delete` refuse to touch another author's worklog without `--force`, comparing `author.accountId`.

### Distribution

- **`macos/JiraSetup.swift`:**
  - Site constant `https://example.atlassian.net`.
  - Fields for email, Jira API token (link `https://id.atlassian.com/manage-profile/security/api-tokens`) and Tempo token (link to Tempo → Settings → API Integration on the site).
  - Its runs: `check --url … --email … --token-stdin`, then `login … --token-stdin`, then `login --tempo-token-stdin`.
  - It shows the route and agile status from `check --json`.
- **Packaging:** the description and README text in `scripts/package-macos.sh` change, and the version goes up to **0.3.0**, so `plugin update` picks up the new skill.
- **`skill/jira-cli/SKILL.md`:** Cloud wording, accountId/displayName users, the resolver, scopes, Tempo Cloud; no personal paths.

### Docs

The ADR gets these sections rewritten through `set_sections`, then checked with `outline`: Purpose, decisions 1, 2, 3, 6, 10 and 14, and a new "Cloud migration (2026-12-09)" section. CLAUDE.md (the whole Server description), `jira help`, `docs/plan-tempo.md` (marked as historical) and the memory note are updated too.

## Phases (each a sonnet subagent; `go vet`, `gofmt -l .` and `go test ./...` must pass at the end of each)

1. **Foundation:** config, keychain (two items), login, client targets and auth, `api_url` resolution, error parsing, `check`. Tests rewritten for these packages.
2. **Jira commands:** search paging, projects, users and the resolver, prune/`flat`/`isUser`, `me`/`serverinfo`, create/assign bodies. The read, write, output and list tests are rebuilt from the probe fixtures.
3. **Tempo Cloud:** client `tempo.go` and the command files. The tempo tests are rebuilt, and the fakes still fail the test on any write during a dry run. First, confirm the write shapes against apidocs.tempo.io.
4. **Distribution and docs:** Setup app (builds with `swiftc`), packaging script, SKILL.md, help, CLAUDE.md, ADR.
5. **Review and live verification:**
   - An independent review agent checks the diff.
   - Then read commands run live through `op run --environment "$OP_ENV_JIRA"`: `me`, `serverinfo`, `check`, `issue list/view/fields`, `issue transition KEY` (list only), `project list`, `tempo` reads, and `tempo log` as a **dry run**.
   - No live writes, and no `--apply`, unless the user asks for that specific action.
6. After approval: `go install ./cmd/jira`, then the 0.3.0 `.pkg` and `plugin update`. Merging to `main` waits for the user.

## Decisions on the open questions (2026-12-09)

1. **Env names:** the user renames `URL` → `JIRA_URL` and `JIRA_KEY` → `JIRA_TOKEN` in the 1Password Environment, and adds `JIRA_API_URL` (the gateway URL). The CLI reads only the standard names.
2. **Users:** rendered as displayName. Flags take `me`, an accountId, an email or a name, resolved through user search. `--json` keeps the `accountId`.
3. **Agile:** the user recreates the token with the Jira Software read scopes, so `board` and `sprint` get verified live.
4. **Colleagues' token type:** both kinds are supported. The Setup app's help text recommends a classic API token (default, not discussed).
5. **update-daily `collect_tempo.py`:** a separate follow-up after this plan.

Implementation starts once the user has reviewed this plan.
