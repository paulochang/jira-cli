# Implementation plan: `jira api`, attachment download and the credential source, 2026-12-11

Status: done (released in 0.4.0).

This plan turns `docs/feature-request-attachments-api.md` into an ordered list of commits. It keeps the request's goal: an agent can read a whole ticket through `jira` without ever handling the token. It also sets up the CLI to grow until it exposes the whole Jira REST API, following how other CLIs with large APIs behind them do it ("Command shape: two layers", with sources under "References"). Where the plan changes the request, it says so and gives the reason.

Nothing here encodes a response shape that hasn't been seen live. Any step that depends on one names the probe that has to pin it first (P0.x, P1.x).

## Command shape: two layers

Most CLIs with a large API behind them have a hand-written layer for common tasks and a raw layer that reaches every endpoint: `aws s3` and `aws s3api`, Azure's commands and `az rest`, kubectl's verbs and `get --raw`, Stripe's resource commands and `stripe get|post|delete`, and gh's commands and `gh api`. Cloudflare's agent-oriented `cf` generates every operation from its OpenAPI schema and adds `cf cli search`, so an agent finds what it needs without the whole command list in context. Anthropic's guidance on agent tools warns against tools that "merely wrap existing software functionality or API endpoints", favours fewer workflow-level tools with lean responses, and recommends progressive disclosure in skills. `jira` follows the same model.

1. **The raw layer, `jira api`, covers every endpoint.** The HTTP method is the subcommand, as in Stripe's CLI:
   - `jira api get PATH` (C2) reads.
   - `jira api search TERMS...` and `jira api describe METHOD PATH` (C3) find endpoints and their parameters in Atlassian's published OpenAPI spec. The skill only has to teach these three commands, not hundreds of endpoints.
   - `jira api post|put|delete PATH` (C11) writes, under the "ask first" rule.

   Putting the method in the command, rather than in a `-X` flag, lets a Claude Code permission rule tell reads from writes by prefix (`Bash(jira api get:*)` can be allowed, while `jira api post` always asks). It also avoids `gh api`'s silent switch from GET to POST when fields are given.
2. **The hand-written layer is task-shaped**, and a command is added only when it brings something the raw layer can't:
   - resolving a user's words to the IDs the API needs (`resolveUser`, transitions by name);
   - token-lean text output, and a bounded default view for endpoints that can return a lot (point 5);
   - safety guards (Tempo dry runs, the day cap, duplicate checks);
   - combining several calls (`check`, `tempo day`), including **workflow commands for common actions**, which make every request the action needs in one run;
   - binary streaming and file safety (attachment download).

   Workflow commands come in pairs: **a list command and an action command that take the same filters**, where the action also takes several IDs. "See what's there, then act on all of it or some of it" is then two calls, whatever the number of items: for example `issue attachments KEY --name '*.csv'`, then `attachment download --issue KEY --name '*.csv'` or `attachment download 90001 90002`. The action resolves and checks everything before it changes anything, and has a `--dry-run`.

   An endpoint graduates from `jira api` to a command of its own when agents keep reaching for it through `jira api`, or when the raw call needs one of the above. The attachment download graduates in this plan. Attachment metadata (`GET /attachment/{id}`) doesn't: `jira api get` already returns it lean enough.
3. **Naming new hand-written commands.** When a new command maps to one resource, it follows that resource within the CLI's two command levels:
   - the group is the resource root (`issue`, `board`, `attachment`);
   - path parameters are positional arguments; query and body parameters are flags;
   - a sub-resource is a subcommand of its parent's group, with the parent's ID as the positional, and the write flag picks the method, as `issue transition KEY [--to]` does;
   - the verb follows the method (`list`, `view`, `create`, `edit`, `delete`);
   - no lookups the API doesn't have, such as finding an attachment by file name.

   Commands that compose several endpoints (`check`, `tempo day`, `tempo period`, `tempo accounts`) and CLI-local commands (`login`, `version`) don't map to one resource. **Existing commands keep their names.** Renaming them would cost a migration and gain an agent nothing, since it learns commands from the skill and `-h`. clig.dev's advice is the same: "Keep changes additive where you can."
4. **Output follows the CLI's existing convention, including in the raw layer**: pruned JSON by default (Cloudflare's "condensed for agents"), and `--raw` for the body exactly as Jira sent it.
5. **Token budget: nothing large by default.** Any command whose response can be large has a bounded default and says how to get more.
   - **An endpoint that can return a lot gets a dedicated command**, rather than being left to `jira api get`. Its default view is limited and compact: lean text, or pruned one-line JSON with `--json`. `--raw` stays available for the full body. This plan adds `issue changelog KEY` (C9) and `field list` (C10). Comments are already covered by C7, and issue search by `issue list`.
   - **Every list has a default limit.** New lists default to 20 rows; `issue list` keeps its 50. `--limit N` asks for more, and `--limit 0` for all, as today. C8 gives `project`, `board` and `sprint list` the same default (U9).
   - **A cut-off list says so.** When there is more than was shown, one line goes to stderr, so stdout stays parseable in both text and `--json`:
     ```
     more: showing 20 of 312; --limit N for more, --limit 0 for all
     ```
     When Jira gives no total (`search/jql` pages on `nextPageToken`), it reads `more: showing 50, more exist; --limit N for more, --limit 0 for all`. Claude Code shows stderr to the agent, so the hint costs one line and only appears when it matters. A shared helper, `moreHint(shown, total int, more bool)`, keeps the wording identical everywhere, and a drift test pins it.
   - **Long lists show the newest first** where order matters to a reader (comments, changelog). The rows are still printed oldest to newest, so they read like the issue page.
   - **The raw layer has the same guards** (C2): a default item limit on a page's array, a hint when Jira has more pages, and a byte budget that replaces an oversized response with a short outline and a hint.

### Attachments in this model

| REST v2 | CLI | Status |
|---|---|---|
| `POST /issue/{key}/attachments` | `jira issue attach KEY FILE` | exists |
| `GET /issue/{key}?fields=attachment` (Jira has no attachment list endpoint) | `jira issue attachments KEY [--name GLOB] [--type T]` (a table with IDs), and `jira issue view KEY --fields attachment` | new (C5); `view` gets the ID on each line and drops the URLs from `--json` |
| the issue's attachment field, then `GET /attachment/content/{id}?redirect=false` per file | `jira attachment download ID...` or `--issue KEY [--name GLOB] [--type T]` | new (C5): one, some or all |
| `GET /attachment/{id}`, `GET /attachment/{id}/expand/human`, `GET /attachment/meta` | `jira api get` | raw layer |
| `DELETE /attachment/{id}` | `jira api delete` | raw layer (C11), a write |

`download` is the one verb that isn't the resource's own word (`content`). It reads as an action, as in `gh release download`.

## Changes to the request

| Request | Plan | Why |
|---|---|---|
| `jira issue attachments KEY` | kept, with `--name` and `--type` filters, newest first, 20 by default | It is the first half of the "list, then download all or some" workflow. The download takes the same filters. |
| `jira issue attachment get KEY ID\|FILENAME`, one file per call | `jira attachment download ID...` or `--issue KEY` with `--name`/`--type` filters | One command downloads one, some or all. Attachment IDs are global, so IDs need no issue key. A file name glob replaces the exact-name lookup and covers the duplicate-name case. A top-level group also avoids a third command level, which `checkGroup` and the drift tests don't support. |
| `-o PATH\|DIR/\|-` | `-o, --output FILE\|DIR\|-` | An existing directory is a destination, as with `cp`, instead of the trailing-slash rule. |
| `saved … (84992 bytes)` | `saved … (83.0KB)` | `humanSize` is what `issue view` already shows. The exact byte count is in `--json`. |
| `jira api PATH`, GET only, no `--method` | `jira api get PATH` now; `jira api post\|put\|delete PATH` in C11 | Full coverage needs writes. The method as a subcommand keeps reads and writes apart for the permission rules and the "ask first" rule. |
| `api` prints the body unpruned, like `--raw` | pruned JSON by default; `--raw` prints the body verbatim | The same convention as every other command, and fewer tokens for the agent. |
| (not in the request) | `jira api search` and `jira api describe` from Atlassian's OpenAPI spec | The agent finds an endpoint without the skill listing them all. |
| `api` rejects "a query string that repeats the path" | the query string is allowed in PATH, as in `gh api` | The rule wasn't defined. Safety comes from the path checks, which are tightened below instead. |
| `api --paginate` merges `values`/`issues` | also `comments`, `worklogs` and GET `search/jql` (`nextPageToken`) | These are the paged envelopes the CLI already meets. |
| credential source on 401/403 | kept, and the email source is named too when it differs from the token's | Mixing `JIRA_EMAIL` from the environment with a keychain token is another way to get a 401. |

Everything else (the guards, the default-view hint, `check`'s `source`, the tests) is kept.

## Commit map

| # | Commit | Depends on |
|---|---|---|
| C1 | Credential source in auth errors and in `check` | none |
| C2 | `jira api get` (pruned by default, `--raw`, `--paginate`) | none |
| P0 | Read probes through `jira api get`, then fixtures | C2 |
| C3 | `jira api search` and `jira api describe` (an index embedded from Atlassian's OpenAPI spec) | C2, P0.4 |
| C4 | `client.Download` | P0 |
| C5 | `issue attachments KEY`, `attachment download` (IDs, or `--issue` with filters; `--dry-run`), the ID in `--fields attachment` | C4, P0.2 |
| C6 | Comment and attachment hint in the default `issue view` | P0.1 |
| C7 | `issue comment KEY` lists the comments (`--body` decides by presence; same fix for `transition --to`) | none |
| P1 | One live download (a read) and the gateway check | C5 |
| C8 | Default limits and the `more:` hint on the existing lists | C2 |
| C9 | `issue changelog KEY` (newest 20, `--field`, `--since`) | C2, P0.5 |
| C10 | `field list` (`--search`, `--custom`, 20 by default) | C2, P0.5 |
| C11 | `jira api post\|put\|delete` (writes, with `--dry-run`) | C2 |
| C12 | CLAUDE.md, the ADR, the two-layer prose in the skill, the README permission example, the version bump | C1–C11, P1 |

- **C1 comes first** because it is independent and fixes the problem that cost the most time in the ACM-10013 session.
- **C2 comes before the attachment work** so that the probes can run through `jira`, and nobody has to take the token out of the keychain.
- **C7 is independent** of the rest and can land at any point.
- **C11 comes after the reads** have been used for a while. No write goes through it live until the user asks for one (CLAUDE.md: no Cloud write has been run live yet).
- **Each commit carries its own docs**: its usage line, `-h` text, SKILL.md row and README mention. The drift tests (`TestSkillCoversCommands`, `TestUsageMatchesDispatch`, `TestDocsFlagsAreRegistered`) run on every commit, and CLAUDE.md asks for the skill to be committed with the code it describes. C12 only adds what spans several commits.

## C1: Credential source in auth errors and in `check`

### `internal/config`

- Add `type Source string` with the values `env`, `keychain`, `file`, `flag` (`check --url/--email`) and `stdin`. Add the fields `EmailSource`, `TokenSource` and `TempoTokenSource` to `Config`, and `TokenShadows` and `TempoTokenShadows` (the saved source that an env value hides, else empty). All of them are tagged `json:"-"`, like `TempoURL`, so `Save` never writes them.
- Set them in `Load()` where the origin is known today and then lost:
  - The env overlay (`JIRA_EMAIL`, `JIRA_TOKEN`, `TEMPO_TOKEN`): the source is `env`. If the file, for the same server, had a token or a keychain marker for that credential, set `…Shadows` to `keychain` or `file`. When the `SameServer` check drops the saved credentials, nothing is shadowed, since the saved login belongs to another site.
  - The keychain read: `keychain`.
  - Otherwise, a non-empty value from the file: `file`.
- `check --token-stdin` and `--tempo-token-stdin` set the source to `stdin` where they override the token, and `check --email` sets `flag`. `login` leaves the sources empty (it builds its client from flags and prompts); an empty source appends nothing to an error, so no message ends in a dangling `token from`.

### `internal/client`

- `New` copies the sources. Add `Source string` to `*client.Error`.
- `send` already sets `e.Service`. On a 401 or 403 it also sets `e.Source` from the target's credential: Jira's token (plus the email when their sources differ) or Tempo's token. Jira and Tempo never see each other's source.
- `Error()` appends the source in parentheses at the very end, after the hint and after any server messages (today's text is `tempo: HTTP 401: unauthorized (check token/credentials): Token is invalid`). For example:
  - `jira: HTTP 401: unauthorized (check token/credentials) (token from JIRA_TOKEN in the environment, which overrides the keychain login saved by jira login)`
  - `jira: HTTP 401: unauthorized (check token/credentials) (email from JIRA_EMAIL in the environment, token from the keychain)`
  - `tempo: HTTP 401: unauthorized (check token/credentials): Token is invalid (token from the keychain, saved by jira login)`
  - On a 403, the same text, without the credentials hint that `parseError` adds only for 401.
- Only the source is printed: no value, length or prefix.
- A 401 during route settling (the site 401 followed by the gateway retry) reports the final error only, as now.

### `cmd/jira/check.go`

- Text: one line per credential, placed after `route`:
  ```
  jira login: email file, token env (JIRA_TOKEN; hides the keychain login saved by jira login)
  tempo token: keychain
  ```
- `--json` (unpruned, as now) gets a new key:
  `"credentials":{"jira":{"email":"file","token":"env","shadows":"keychain"},"tempo":{"token":"keychain"}}`
  When Tempo isn't configured, `tempo` is left out.
- `macos/JiraSetup.swift`: `struct Check: Decodable` ignores unknown keys, so the new key doesn't break it. The app needs no change. If it ever shows the source, the Swift property must be optional. This is noted in the commit message, since CLAUDE.md says to change the two together.

### Tests

- `internal/config`: each source (env, keychain through `useFakeKeychain`, file), `shadows` set only on the same server, and the sources never persisted by `Save`.
- `internal/client`: 401 and 403 from Jira and from Tempo carry the right text, and a Jira source never shows in a Tempo error (or the reverse). An empty source adds nothing. The tests that pin the exact 401 text (`route_test.go`, `client_test.go`, `check_test.go`) stay valid with an empty source and get new cases with one.
- `cmd/jira/check_test.go`: the text lines and the `credentials` JSON key, including the env-over-keychain case.

## C2: `jira api get`

```
jira api get PATH [--paginate] [--limit N] [--raw]
```

- **The `api` group**: new file `cmd/jira/api.go` with `cmdAPI` (`checkGroup("api", args)`), and `case "api"` in `run`. C2 adds `get`, C3 `search` and `describe`, and C11 `post`, `put` and `delete`. `drift_test.go` reads only `cmdIssue` and `cmdTempo` as group switches today, so add `api` (and `attachment` in C5) to its `subs` map.
- **`jira api -h`** names `search` first, so an agent that opens the help finds discovery before guessing paths (Cloudflare does this on the first `--help`).
- **PATH checks** (a pure `apiPath(string) (path string, q url.Values, err error)` with table tests, shared with C11). All failures are usage errors (exit 2):
  - It must start with `/rest/`. A path without the leading `/` (`rest/api/2/…`) is accepted and normalised, as `gh api` does.
  - It must not be an absolute URL (any scheme or `//host`).
  - On the raw string: reject encoded dots and slashes (`%2e`, `%2E`, `%2f`, `%2F`, `%5c`), a backslash, `#`, and control characters.
  - On the decoded path: reject `.` or `..` segments and empty segments (`//`).
  - The path is sent exactly as the user escaped it (never the decoded form), so `%20` or `+` arrive byte-for-byte. The query string is allowed, is parsed into `url.Values` and is passed to `Do`, which re-encodes it.
- **Transport**: `cl.Do("GET", path, q, nil, &raw)` with `raw json.RawMessage`. `do` joins `c.base(t)+path`, so the gateway prefix `/ex/jira/<cloudId>` survives (never `url.ResolveReference`). Route settling, the 401 fallback, the credentials hint, the new source (C1) and the refusal to follow redirects all come with it.
- **Output**:
  - The default is pruned JSON through `c.printJSON`, the same `prune` every `--json` uses: it drops `self`, avatars, `expand` and the other `noisyKeys`, trims user, status and issue objects by shape, and keeps every `id` and `key`.
  - `--raw` prints the body verbatim plus a newline: not re-encoded, key order kept.
  - `--json` is accepted (a common flag) and changes nothing, since the output is already JSON. `-h` says so.
- **Errors**:
  - A non-JSON 2xx keeps the existing `send` error. When the path is under `/rest/api/2/attachment/content/`, add `(use jira attachment download ID)`. Binary bytes never go to stdout through `api`.
  - A 404 adds `(find the endpoint with jira api search)` once C3 exists, so the error steers the agent to the next step.
- **Limits and the byte budget** (point 5 in "Command shape"):
  - Without `--paginate`, `api get` sends the PATH as given, so Jira's own page size applies. When the response says there is more (`isLast: false`, a `nextPageToken`, or `startAt + len < total`), stderr gets `more: showing 50 of 312; --paginate --limit N for more, or startAt=/maxResults= in PATH`.
  - With `--paginate`, `--limit` defaults to 100 items (`--limit 0` for all) and the same hint names `--limit`.
  - `--max-bytes N` defaults to 64 KiB of output after pruning (about 16k tokens). Above it, stdout gets nothing and the command exits 1. Stderr gets an outline of the response and a hint:
    ```
    error: response is 412 KB after pruning, over --max-bytes 64KB
    outline: fields (object, 830 keys), names (object, 830 keys), renderedFields (object)
    narrow it: ?fields=a,b in PATH, --limit N, or --max-bytes 0 for all
    ```
    The outline lists top-level keys with their type and their item or key count, one level deep. It is cheap to read and shows what to narrow. `--raw` gets the same budget, since verbatim output is larger still.
- **`--paginate`**: a new raw pager, `client.PagesRaw(path, q, limit)`. The typed `paged` handles only `values`/`issueTypes`/`fields`, and C2 leaves it alone.
  - The item key is the first of `values`, `issues`, `comments`, `worklogs` that holds an array. Otherwise it is the single top-level key that holds an array. Otherwise the response isn't paged: it is printed as is, with a note on stderr.
  - A bare-array response (`/field`, `/issue/X/remotelink`) has no envelope: print it as is.
  - Next page: `nextPageToken` if present, else `startAt += len(items)`, stopping on `isLast: true`, on `startAt >= total` when there is no `isLast`, or on an empty page. A `startAt` given in PATH is the first page.
  - It never requests `self`, `nextPage` or any other URL from the body. This is the same rule as `tempoPages`.
  - The output is the first page's object with the item key replaced by all items, `isLast: true`, and `nextPageToken`, `startAt` and `maxResults` removed. It is pruned like a single page unless `--raw` is given.
  - `--limit N` stops after N items (default 100, `0` for all). There is a hard cap of 100 pages: past it, the command fails with `more than 100 pages; narrow the query or pass --limit` and doesn't print a silently truncated result.
  - `--limit` without `--paginate` is a usage error.

### Tests

- `apiPath`: the table of accepted and rejected paths, including an escaped character in the path and a `jql=` query with `=` and spaces that must reach the fake unchanged in meaning.
- The fake server sees GET with the path and query intact under a gateway-style base (`{{URL}}/ex/jira/abc`), and gets no request at all for a rejected path.
- Pruned by default: `self` and `avatarUrls` are gone, while `id`, `key` and `accountId` survive. `--raw` is byte-for-byte the fake's body.
- A non-JSON 2xx is an error, with the hint for `attachment/content`.
- `--paginate` over `isLast`+`values` (agile), `total`+`comments`, `nextPageToken`+`issues`, a bare array, `--limit` (and its default of 100), and the 100-page cap.
- Limits and budget: the `more:` hint on a single page that says there is more, none when `isLast` is true, and a response over `--max-bytes` giving no stdout, exit 1, and the outline on stderr. `--max-bytes 0` prints it all. A fake that returns a `nextPage` URL on another host proves it is never requested.
- `jira api` and `jira api -h` print the group's usage lines; `jira api get -h` exits 0 with no request.

## C3: `jira api search` and `jira api describe`

```
jira api search TERMS... [--method M] [--limit N]
jira api describe METHOD PATH
```

The raw layer is only useful if the agent can find the endpoint. Cloudflare solves this with `cf cli search`; here, the index comes from Atlassian's published OpenAPI spec, so nothing is written by hand and the skill stays short.

- **Source**: `https://developer.atlassian.com/cloud/jira/platform/swagger.v3.json`. Despite its name, it is OpenAPI 3.0.1 for "The Jira Cloud platform REST API" with 424 paths under `/rest/api/2` (seen 2026-12-11, about 2.5 MB). The agile API (`/rest/agile/1.0`) is probably not in it: P0.4 checks for a published Jira Software spec.
- **Index, not the whole spec**:
  - `scripts/update-apispec.sh` downloads the spec(s) into a scratch directory. These are public, unauthenticated downloads from developer.atlassian.com, never the Jira site, and never with credentials.
  - A stdlib generator (`go run ./internal/apispec/gen SPEC...`, wired to `go generate`) writes `internal/apispec/index.json.gz`, embedded with `embed`. Per operation it keeps: method, path, summary, `operationId`, tags, deprecated, the parameters (name, in, required, type), and the request body's top-level properties, resolving `$ref` one level.
  - The index records the spec's `info.version` and the download date, and `jira api describe` prints them, so a stale index is visible.
  - Expected size: a few hundred KB compressed. The generator prints the size, and the commit message records it.
- **`search`**:
  - Every term must match, case-insensitively, the path, summary, `operationId` or a tag.
  - Ranking: path matches over summary matches, with deprecated operations last.
  - Text: one tab-separated line per operation, `GET	/rest/api/2/issue/{issueIdOrKey}/remotelink	Get remote issue links`.
  - `--method` filters by method, and `--limit` defaults to 20. `--json` gives the same fields as objects.
  - No match is exit 1 with `no endpoint matches; try fewer or other words`.
- **`describe`**:
  - It matches a template path or a concrete one: `/rest/api/2/issue/ACM-1/remotelink` matches `{issueIdOrKey}`, and literal segments win over templates.
  - It prints the summary, the parameters (`in`, name, required, type) and the body's properties.
  - It names the `jira` command that wraps the endpoint, if one does, through a small hand-kept table checked by a test. An agent then uses the safer command, for example `issue attach` rather than a raw multipart POST.
- **Offline at run time**: neither command makes a network call.

### Tests

- The generator on a small fixture spec in `testdata/apispec/`: `$ref` resolution, deprecated flags, and the output stable byte for byte.
- `search`: AND matching, the ranking, `--method`, `--limit`, and the no-match exit code.
- `describe`: template vs concrete paths, a literal segment beating a template, an unknown path, and the wrapping-command note.
- The embedded index loads and holds more than 400 operations.
- Every `/rest/api/2/...` path that `internal/client` calls is in the index (agile too, if P0.4 finds a spec). This catches typos in the client and drift in the spec.
- No HTTP request is made: the fake server fails the test on any call.

## P0: Read probes (live, read-only, no commit until the fixtures)

All of these run through the C2 binary (`go run ./cmd/jira api get …`) with the saved `jira login`. None of them touches the token.

- **P0.1**: `jira api get '/rest/api/2/issue/ACM-10013?fields=comment,attachment' --raw`. This pins the `comment` envelope (`total`, `comments`, `maxResults`) inside an issue GET, and whether Jira truncates the embedded comments. C6 depends on it.
- **P0.2**: `jira api get /rest/api/2/attachment/90001 --raw`. This pins the metadata shape that `attachment download` relies on (`filename`, `size`, `mimeType`) and the `content` host. C5 depends on it.
- **P0.3**: `jira check`. This records which route this machine uses (site or gateway), so P1 knows what it is testing.
- **P0.4** (public web, not the Jira site): check whether Atlassian publishes an OpenAPI spec for the Jira Software (agile) API next to the platform one. If it doesn't, C3 indexes the agile endpoints the CLI already uses (board, sprint) from a small hand-written file in the same format, and says so in `describe`.
- **P0.5**: `jira api get '/rest/api/2/issue/ACM-10013/changelog?maxResults=2' --raw` and `jira api get '/rest/api/2/field/search?maxResults=2' --raw`. These pin the changelog envelope (C9) and whether this token may use the paged field search (C10).
- Sanitise P0.1 and P0.2 into `testdata/cloud/issue_attach.json` and `testdata/cloud/attachment_meta.json`: `example.atlassian.net`, fake account IDs, no real file names or bodies.

The content endpoint can't be probed through `api` (it isn't JSON). It is probed in P1.

## C4: `client.Download`

```go
func (c *Client) Download(path string, query url.Values, w io.Writer) (int64, error)
```

- Jira target only: Basic auth from `authorize`, and `Accept: */*`.
- It uses the upload client (`uploadClient()`): no total timeout, while the shared 60s `ResponseHeaderTimeout` still applies, plus `noRedirect`.
- It expects a settled route. The CLI always reads the attachment's metadata first (C5), so the route is settled by then. To keep the method safe on its own, it goes through the same `settleRoute` path as `do`. A retry is only safe when nothing has been written to `w`, and a 401 arrives before any bytes, so that holds.
- **Non-2xx**:
  - Refactor the error branch of `send` into `responseError(t, resp, body)`, so both paths parse errors the same way. Download reads at most 1 MiB of an error body.
  - A 3xx is an error naming the `Location`, as today, but printed without its query string, in `send` too: Atlassian's media URLs carry a signed `token=` that must not land in an agent's transcript.
  - The request is never replayed, and so the Authorization header never reaches another host.
- **2xx**: `io.Copy` to `w`, returning the count. The "2xx must be JSON" rule doesn't apply to this one method.
- Callers pass `redirect=false` in `query`. The method doesn't add it, which keeps it generic.

### Tests (`internal/client/client_test.go`)

- With `redirect=false`, the fake answers 200 with bytes. The test checks the exact path, the query, Basic auth and `Accept`.
- Without it, the fake answers 303 to a second fake server. The result is an error naming the `Location` without its query, and the second server records no request (so no Authorization was sent).
- A 404 with a Jira error body gives the parsed `*client.Error`.
- Under a gateway-style base, the prefix is kept.
- A slow body isn't cut by the 60s total timeout: the test checks that the client has no `Timeout` set, not by sleeping.

## C5: `issue attachments`, `attachment download` (one, some or all) and the ID in `--fields attachment`

The common workflow is "see what is attached, then fetch all of it or some of it". It takes two commands, and each makes all the requests it needs. Both take the same filters, so the agent previews with the list and then downloads with the same flags, or picks IDs from the list.

New file `cmd/jira/attachment.go`. `issue attachments` is a new case in `cmdIssue`. `cmdAttachment` (`checkGroup("attachment", args)`, with a single case, `download`) gets `case "attachment"` in `run`. Add `attachment` to the `subs` map in `drift_test.go`.

### Shared filters

- `--name GLOB`: `path.Match` on the file name, case-insensitive (`'*.csv'`, `'Page*'`). It may be repeated, and a file that matches any of them is kept.
- `--type T`: a MIME type (`text/csv`) or a prefix ending in `/` (`image/`). It may be repeated.
- A bad glob is a usage error. A filter that matches nothing prints nothing and exits 0 for the list, and exits 1 for a download (`no attachment on ACM-1 matches --name '*.pdf'`), so a download that fetched nothing never looks like success.

### `jira issue attachments KEY [--name GLOB]... [--type T]... [--limit N]`

- One request: `GetIssueFields(key, "attachment")`.
- Text: a tab-separated table `ID FILENAME MIME SIZE CREATED AUTHOR`, newest first. Size goes through `humanSize`, the date is trimmed to `YYYY-MM-DD`, and the author is the `displayName`.
- Defaults: `--limit 20`, with the `more:` hint (the total is known). When anything is listed, a last line on stderr gives the total size and the next step: `total: 3 files, 1.2MB; download with jira attachment download --issue KEY (same filters) or by ID`.
- `--json`: pruned and compact, without `content` and `thumbnail` (see below). `id` survives.

### `jira attachment download`

```
jira attachment download ID... [--dir DIR | -o FILE|DIR|-] [--force] [--dry-run]
jira attachment download --issue KEY [--name GLOB]... [--type T]... [--dir DIR] [--force] [--dry-run]
```

- **Selecting**: either IDs, which are global in Jira, or `--issue KEY` with the shared filters. Giving both is a usage error. `--issue KEY` with no filter means every attachment on the issue, as `gh release download` with no pattern downloads every asset.
- **Requests**, all built from the configured base:
  1. **Metadata.** With `--issue`, one `GetIssueFields(key, "attachment")` for all of them. With IDs, one `GET /rest/api/2/attachment/{id}` per ID (shape pinned by P0.2). Either way, the first call is JSON and settles the route.
  2. **Content.** Per file, `GET /rest/api/2/attachment/content/{id}?redirect=false` through `client.Download`.

  The `content` URL in the metadata is never used (the request's guard; the live `content` URL is on the site host even on the gateway route). A non-numeric ID is a usage error, so no request is sent.
- **Plan before any byte**: every selected file's metadata, file name check and destination are resolved first. Then every conflict is checked: an existing file without `--force`, an unsafe server name, or an unknown ID. If any check fails, the command lists all the problems and downloads nothing. A batch never stops halfway because of something knowable up front.
- **Destination**:
  - `--dir DIR` (default `.`), joined with each server file name. The directory must exist; it isn't created.
  - `-o, --output FILE|DIR|-` works only with a single ID. FILE is any path the user chose. An existing directory gets the server's name inside it. `-` writes to stdout and can't be combined with `--json`.
  - **Duplicate names in one batch**: the newest keeps the name, and the others are saved as `<id>-<name>`. Their output line says so (`renamed: duplicate name`), so nothing is renamed silently.
- **Server file name safety** (only when the name comes from the server, that is, not with `--output FILE`): reject an empty name, `.`, `..`, names containing `/`, `\` or NUL, and names with control characters. The error suggests downloading that one by ID with `--output`. The name is not silently rewritten.
- **`--dry-run`**: prints the plan (ID, name, size, destination, and `overwrite` or `renamed` where those apply) plus the total size, and downloads nothing. It makes the same metadata requests and no content request.
- **Writing**, per file:
  - Download into `os.CreateTemp(dir, "."+name+".*.part")`. Check the count against the attachment's `size`; then `Sync`, `Chmod(0644)` (U3), `Close`.
  - Without `--force`, finish with `os.Link(tmp, dst)` plus removing the temp file. That fails if the destination appeared in the meantime (no clobber, with no race). With `--force`, finish with `os.Rename`.
  - On any error, the temp file is removed. A failed download leaves nothing half-written.
  - This is a small helper of its own (`writeAtomic`), following `config.Save`'s pattern, since `Save` is tied to the config JSON.
- **A failure during the batch** (network, size mismatch, a 404 for an attachment deleted meanwhile): stop there and exit 1. The files already saved stay, and their lines are already printed. The error names what wasn't downloaded, so the agent can rerun with those IDs.
- **stdout (`-o -`)**:
  - If stdout is a terminal and the MIME type isn't textual (`text/*`, `application/json`, `application/xml`, `+json`, `+xml`), refuse unless `--force`.
  - "Terminal" means `os.Stdout.Stat()` has `ModeCharDevice` (stdlib only, the check `login` makes for stdin) **and** stdout is not `os.DevNull` (`os.SameFile` against `os.Stat(os.DevNull)`), since `/dev/null` is a character device too and `-o - >/dev/null` must work.
  - A size mismatch is reported on stderr after the bytes, with exit 1.
- **Output**:
  - Text: one line per file, then a total when there is more than one file:
    ```
    saved Sample+Report.csv (83.0KB) to ./Sample+Report.csv
    saved 90002-Sample+Report.csv (80.1KB) to ./90002-Sample+Report.csv (renamed: duplicate name)
    saved 2 files (162.4KB) to .
    ```
  - Server-supplied names are printed through a helper that quotes them (`strconv.Quote`) only when they contain non-printable characters.
  - `--json`: `[{"id","filename","size","mimeType","path","renamed"}]`, unpruned (a synthesized summary, like `done()`), always an array, so one file and many files have the same shape.
- **Flags**: `-o` would be the CLI's first short flag (U2). Register `output` and `o` on the same variable. If the drift extractor can't read `-o|--output` from the usage line, `TestUsageFlagsMatchLeafHelp` gets a small alias table.

### `issue view --fields attachment`

- Text: `flatEntry` prints `90001 Sample+Report.csv (83.0KB)`, so `attachment download` also takes what `view` shows. The same entry appears in `issue list --fields attachment` cells, joined with ` | `.
- `--json`: drop `content` and `thumbnail` from attachment objects, by shape in `pruneIn` (the `attachment` parent, which also covers `jira api get` output), never through `noisyKeys`. Agents then never see a URL they might be tempted to fetch. `id` survives, as the pruning rules require; `--raw` keeps everything.
- Update the pinned tests and the SKILL.md line (`attachment` as `id file (size)`).

### Tests (`cmd/jira/attachment_test.go`, `runCLI` against fakes)

- `issue attachments`: the table, newest first; `--name` (repeated, case-insensitive) and `--type` (exact and prefix); the limit and the `more:` hint; the total line on stderr; `--json` without `content` or `thumbnail`; a bad glob (exit 2).
- `download ID`: the metadata request, then the content request with `redirect=false` to `/rest/api/2/attachment/content/{id}` on the fake's base, even when the fixture's `content` points to another host.
- `download ID ID`: one metadata call per ID, the files in order, and the total line.
- `download --issue KEY`: one issue request for the metadata (no per-ID metadata calls), then the filtered set. With no filter, all of them. A filter that matches nothing exits 1 with no content request.
- Plan before any byte: an existing file in the batch, an unsafe name, or an unknown ID means no content request at all, and every problem is listed.
- Duplicate names: the newest keeps the name, and the others get `<id>-<name>` and the `renamed` note.
- `--dry-run`: metadata requests only (the fake fails the test on a content request), and the plan with the total.
- A failure in the middle of the batch: the earlier files stay, there is no `.part` file, the exit code is 1, and the error names the IDs not downloaded.
- File safety: server names `../x`, `a/b`, a NUL, `..`, and a control character (all rejected, with no file created), and the same names accepted for one ID with `--output FILE`.
- An existing file, with and without `--force`. A short body (a size mismatch: no file left, and no `.part` file left). `--output DIR`. `-o -` to a non-TTY stdout. A 404 on the metadata call sends no content request. A non-numeric ID sends nothing.
- Usage errors: IDs together with `--issue`, `--name` or `--type` without `--issue`, `-o` with several IDs or with `--issue`, `-o -` with `--json`, `--dir` with `-o`, and no ID or `--issue` at all.
- Flag parsing through the custom `parse`: `-o -`, `--output -`, `--output=-` and `-o -` placed after the ID all give the value `-`. (stdlib `flag` takes the next argument as a non-bool flag's value, and `terminated` skips it, so this should already hold; the tests pin it.)
- `issue view --fields attachment`: the ID in the text, and no URLs in `--json`.
- The group: `jira attachment` and `jira attachment -h` print its usage lines (`TestHelpAtEveryLevel` covers the leaves).
- The TTY guard is a terminal-only path. Test the MIME predicate as a pure function and leave the `Stat` call untested, as with the existing prompt code.

## C6: Comment and attachment hint in the default `issue view`

- Add `comment` and `attachment` to the default field list in `issueView`. The cost is bandwidth, not output: Jira returns the comment bodies with the field (P0.1 confirms how many), and the view prints only the counts.
- Text: one line after the links block, before the description, only when either count is above zero:
  ```
  comments: 1, attachments: 1 (jira issue comment KEY, jira issue attachments KEY)
  ```
  It uses the view's lowercase `key: value` style. The comment count is the envelope's `total`, not `len(comments)`, in case Jira truncates.
- `--json` (default fields): remove the two fields' bodies, and add `"commentCount"` and `"attachmentCount"` when they are above zero (see U4). `--raw` without `--fields` doesn't change: it still sends no `fields` and returns Jira's full body.
- Tests: the line present and absent, `total` preferred over the array length, and the default JSON free of the comment bodies. Update the pinned view tests that this changes.

## C7: `issue comment KEY` lists the comments

Existing commands keep their names (see "Command shape"). This is the one additive change to an existing command, following the sub-resource pattern of `issue transition`.

- `issue comment KEY` without `--body` lists the comments: `GET /rest/api/2/issue/{key}/comment`, paged on `startAt`/`total` with the `comments` key. This works the way `issue transition KEY` lists transitions without `--to`. Either generalise the typed `paged` struct to take `comments`, or use `PagesRaw` from C2.
- Text: one block per comment, in the same format as `issue view --fields comment` (`author date:` then the `compactWiki` body), with mentions resolved as they are there.
- **Defaults**: the newest 20 comments (`orderBy=-created`), printed oldest to newest, with the `more:` hint (`showing 20 of 57`). `--limit N` for more, `--limit 0` for all. Each body goes through `compactWiki`. Comments are the main source of size here, so the cap counts comments, not lines. This changes ADR decision 13 ("lists fetch all by default"), which C12 records.
- `--json`: pruned and compact.
- **List or post is decided by whether `--body` was given** (`fs.Visit`), not by its value. Otherwise `--body "$UNSET"` would silently become a read. An explicitly empty `--body ""` is a usage error. `issue transition` checks `*to != ""` today (`cmd/jira/issue.go`), so `--to ""` lists the transitions. It gets the same fix: an empty `--to` becomes a usage error.
- The help text says plainly that without `--body` the command only reads, as `issue transition`'s does for `--to`.
- Every "ask first" list that names the bare command now says `issue comment --body`: CLAUDE.md's live-site rules, README's "Commands that change something" paragraph and the SKILL.md write list.
- `check`'s capability row for `ADD_COMMENTS` names its commands as `issue comment` (`cmd/jira/check.go`). It becomes `issue comment --body`, since a bare `issue comment KEY` now needs only browse permission. That string is part of `check --json` (`capabilities[].commands`). The Setup app's `Check` struct decodes the capabilities, so check whether the app shows `commands` before changing it, and change both together if it does.
- The usage line becomes `issue comment KEY [--body B] [--limit N]   (lists comments without --body)`, and the SKILL.md row describes both forms.

### Tests

- `issue comment KEY`: GET only (a fake that fails the test on POST), `orderBy=-created`, the newest 20 printed oldest first, the hint, `--limit 0` paging over two pages, and mentions.
- `issue comment KEY --body B` still posts exactly as before.
- `issue comment KEY --body ""` and `issue transition KEY --to ""` are usage errors (exit 2, no request).
- `check`: the capability row's new text, in text and `--json`.

## P1: One live download (a read) and the gateway

- `jira issue attachments ACM-10013`, then `jira attachment download 90001 -o -` piped to `head -5`. This confirms that `redirect=false` gives a 200 with the bytes, and that the count matches `size` (84992). Then `jira attachment download --issue ACM-10013 --name '*.csv' --dir "$SCRATCH" --dry-run` and the same without `--dry-run`, into a scratch directory.
- Run it on the route this machine uses (P0.3). If that is the site route, run it once more with `JIRA_API_URL` set to the gateway, so both routes are seen.
- **If the gateway answers 3xx even with `redirect=false`**: stop. The download stays an error naming `Location`. Whether to follow a redirect to Atlassian's media host, and if so without the Basic header (media URLs are usually signed), is a decision for the user. Nothing is built for it in advance.
- Record the outcome in `docs/cloud-probe-2026-12-09.md` (or a dated addendum). A response worth keeping becomes a sanitised fixture.

## C8: Default limits and the `more:` hint on the existing lists

- `moreHint` (from point 5) is added in C2 and used by every list from then on. C8 applies it to the lists that exist today:
  - `issue list`: keeps its default of 50 and gains the hint. Search pages on `nextPageToken`, so the hint reads "more exist" without a total.
  - `project list`, `board list` and `sprint list`: today they fetch everything (`--limit 0` by default). They default to 50 rows (U9) and print the hint when cut off. `--limit 0` still fetches everything, so a script that needs all of them adds that flag.
  - `tempo list` and `tempo day` are bounded by their date range (a week by default) and get no row limit.
- The typed `paged` helper already knows `total` or `isLast` per page. It returns whether more exist, so the command can print the hint without an extra request.
- The usage lines and `-h` show the new defaults (`--limit N (default 50, 0 = all)`). SKILL.md says once, in the output section, what the `more:` line means and that it goes to stderr.

### Tests

- Each list: the default limit, the hint on stderr when cut off (with and without a total), no hint when everything fits, and `--limit 0` fetching every page with no hint.
- stdout under `--json` stays one valid JSON value when the hint is printed.
- The drift test pins `moreHint`'s wording against SKILL.md.

## C9: `jira issue changelog KEY`

```
jira issue changelog KEY [--field F]... [--limit N] [--since D]
```

- **Why a dedicated command**: an issue's changelog can run to hundreds of entries, each with several items, and through `jira api get` it costs thousands of tokens before the agent sees anything useful.
- **Request**: `GET /rest/api/2/issue/{key}/changelog` (a `values`/`isLast`/`total` envelope; shape pinned by P0.5).
  - To get the newest N, one request with `maxResults=0` reads `total`, then the last pages are fetched from `startAt = total - N`.
  - `--field` filters items client-side and may be repeated (`--field status --field assignee`). The endpoint has no server-side filter (P0.5 checks).
  - `--since D` (`YYYY-MM-DD`, the user's time zone, like `tempo`) stops once entries are older.
- **Text**: one line per changed item, newest N entries, printed oldest to newest:
  ```
  2026-12-10 Ana Lima: status In Progress → In Review
  2026-12-10 Ana Lima: assignee Ana Lima → Bo Chen
  ```
  The `from` and `to` values use `fromString`/`toString`. Long values (a description edit) are cut to 80 characters with `…`, and `--raw` gives the full body.
- **Defaults**: `--limit 20` entries, with the `more:` hint. `--json` is pruned and compact: `[{"created","author","items":[{"field","from","to"}]}]`. Ids such as `from`/`to` account IDs are kept beside the strings.
- **Tests**: the newest-N paging (the `maxResults=0` probe, then the right `startAt`), `--field`, `--since`, the 80-character cut, the hint, and `--json` and `--raw`.

## C10: `jira field list`

```
jira field list [--search S] [--custom] [--limit N]
```

- **Why a dedicated command**: `GET /rest/api/2/field` returns every system and custom field in one unpaged array: hundreds of entries on this site, with schema objects. An agent mostly needs one thing from it, the `customfield_NNNNN` ID behind a name, for `issue view --fields` or `issue create --field`.
- **Request**: `GET /rest/api/2/field`, one call. Filtering and limits are client-side, since the endpoint has none. (`/field/search` pages and filters server-side, but it needs admin permission on some sites; P0.5 checks which this token gets. If it works, use it instead.)
- **Text**: a tab-separated table `ID NAME TYPE`, where TYPE is `schema.type` plus `schema.custom`'s last segment for custom fields, sorted by name.
  - `--search S` is a case-insensitive substring match on the ID or the name.
  - `--custom` shows only custom fields.
- **Defaults**: `--limit 20`, with the `more:` hint (here the total is known). `--json` is pruned and compact (`id`, `name`, `custom`, `schema.type`, `schema.custom`). `--raw` is the full array.
- Dispatch: a new top-level group `field`, with `case "field"` in `run` and `subcommand("field", args)` like `project` and `board` (only `list`). `issue changelog` (C9) is a new case in `cmdIssue`.
- This also covers the lookup that `issue fields`/createmeta does per project and type, for the case where the agent only has a field's name.
- **Tests**: search, `--custom`, sorting, the limit and the hint, and `--json` keeping `id`.

## C11: `jira api post|put|delete`

```
jira api post PATH [--input FILE|-] [--dry-run] [--raw]
jira api put PATH [--input FILE|-] [--dry-run] [--raw]
jira api delete PATH [--dry-run] [--raw]
```

- **The method is the subcommand.** There is no `-X` and no implicit POST.
- **Body**:
  - `--input FILE|-` is the JSON request body, at most 10 MiB, checked with `json.Valid` before any request. Invalid JSON is a usage error, so nothing is sent.
  - `post` and `put` may have no body; `delete` takes none.
  - The body goes through `Do` as `json.RawMessage`, with `Content-Type: application/json`.
  - Multipart uploads aren't supported (`issue attach` does that), and `X-Atlassian-Token` isn't sent.
- **PATH**: the same `apiPath` checks as `get`.
- **`--dry-run`**: prints the method, the path with its query, and the indented body, then exits 0 without a request. This is how the agent shows the user the exact call before asking, the same pattern as Tempo's dry runs, but here it is opt-in, since a raw call has no derived values to review.
- **Output**:
  - A JSON response is pruned by default, with `--raw` for the verbatim body.
  - An empty response (204) prints a `done()` summary: `{"method":"DELETE","path":"/rest/api/2/…","ok":true}`.
  - Errors go through `send` as for every write, with the C1 credential source on 401 and 403.
- **The safety gate is the human, not a flag.** There is no `--yes`, because an agent fills such flags in itself; the secondary sources in the research make the same point.
  - The skill lists `jira api post|put|delete` with the write commands under "ask first": show the `--dry-run` to the user, and run only after a yes.
  - The README shows a Claude Code permission example that allows the reads by prefix and never the whole group: `Bash(jira api get:*)`, `Bash(jira api search:*)` and `Bash(jira api describe:*)`, but not `Bash(jira api:*)`.
  - CLAUDE.md's live-site rules add `jira api post|put|delete` to the list of writes.
- **Live**: no write is run through it until the user explicitly asks for one specific write, as for every Jira write so far.

### Tests

- Each method against a fake: the exact method, path, query, `Content-Type` and body.
- Invalid JSON, `delete --input`, a body over 10 MiB, and a rejected path are usage errors with no request. The fake fails the test on any call.
- `--dry-run` sends nothing (the fake fails on any call) and prints the request.
- A 204 prints the summary. A 400 gives Jira's parsed field errors. `--raw` is verbatim.
- `TestDocsFlagsAreRegistered` and `TestSkillCoversCommands` cover the new usage lines.

## C12: Documentation that spans the commits

The per-command rows are already in place from C2, C3, C5, C7, C8, C9, C10 and C11. This commit adds:

- `skill/jira-cli/SKILL.md`:
  - A short "two layers" section, in this order: use a wrapped command when one exists; otherwise `jira api search WORDS`, then `jira api describe METHOD PATH`, then `jira api get`. Never `--raw | jq` on a wrapped command for something `api get` returns directly, and never the token.
  - The attachment workflow: `jira issue attachments KEY` (with filters) to see what's there, then `jira attachment download --issue KEY` with the same filters, or by IDs.
  - `api get`, `api search`, `api describe`, `issue attachments` and `attachment download` are reads, safe to run freely. `api post|put|delete` are writes under "ask first", with a `--dry-run` shown first.
  - The new `attachment` field format, the default-view hint, and the credential source in 401 errors. The skill should tell the agent: when the error names `JIRA_TOKEN` from the environment, rerun without the injected variables, and don't touch the token.
  - It stays short and doesn't list endpoints: `search` is the index (progressive disclosure).
  - One paragraph on the token budget: lists are capped by default, a `more:` line on stderr means there is more, and the agent should narrow (`--fields`, `--field`, `--since`, `?fields=`) before raising `--limit` or `--max-bytes`.
  - Keep it generic: no personal paths or secret-manager routes.
- `README.md`: the two layers in a few lines, and the permission example from C11.
- `CLAUDE.md`:
  - Architecture: `Download` beside `Upload` (streams, no total timeout, never follows redirects, `redirect=false` from the caller); `PagesRaw`; `internal/apispec` (the embedded index, its generator, and refreshing it with `scripts/update-apispec.sh` plus `go generate`); the `Source` fields in config (`json:"-"`); and the `cmd/jira/api.go` and `attachment.go` files.
  - Commands: the spec refresh step.
  - Testing: the new test files and `testdata/apispec/`.
- ADR: a new `##` section through `manage_adr` `set_sections` (never `update`), recording:
  - the two layers and the graduation rule, with the precedents (AWS, Azure, kubectl, Stripe, gh, Cloudflare) and Anthropic's tool guidance;
  - the method as a subcommand, so permission rules can tell reads from writes, and no `--yes`;
  - the naming rule for new hand-written commands, with existing commands keeping their names;
  - workflow commands in pairs (a list and an action with the same filters, the action taking several IDs, everything checked before anything changes): `issue attachments` and `attachment download`;
  - why the `content` URL is ignored, and the redirect decision from P1;
  - the token budget (point 5): dedicated commands for large responses, default limits with the `more:` hint, and the byte budget on `api`. This replaces decision 13, "lists fetch all by default".

  Also edit the "Consequences and known gaps" section, which lists attachment download as not implemented. Check the result with `outline`.
- Shipping: the skill reaches Claude Code only through a `.pkg` with a higher `VERSION`, followed by `plugin update` and a new session.

## Decisions for the user

Each has a recommended default. The plan assumes it unless told otherwise.

- **U1b, the content verb**: `attachment download ID` (recommended), or `attachment content ID`, which is the literal path segment.
- **U2, `-o` short flag**: add `-o` as an alias of `--output` (recommended), or keep the CLI long-flags-only and use `--output` alone.
- **U3, file mode**: `0644` for downloaded files (recommended; it matches what curl and wget produce under the usual umask), or `0600`, since attachments can be confidential.
- **U4, default `--json` view**: add `commentCount` and `attachmentCount` (recommended, so a `--json` caller gets the same hint as the text view), or leave the default JSON unchanged and print the hint in text only.
- **U5, what to embed for `search`**: a trimmed index generated from the spec (recommended: a few hundred KB, and only what `search` and `describe` show), or the whole 2.5 MB spec, which `describe` could then show in full.
- **U6, when C11 (writes) lands**: in this round, with no live write until you ask (recommended, since full coverage is the goal), or later, after the reads have been used for a while.
- **U7, default limits**: 20 rows for new lists and 50 for `issue list` and the existing lists (recommended), or one number everywhere.
- **U8, the dedicated commands' default output**: lean text, with pruned compact JSON on `--json` (recommended: text is the smaller of the two, and it is what every other command prints), or pruned compact JSON by default, as Cloudflare's `cf` does.
- **U9, existing lists**: give `project`, `board` and `sprint list` a default limit of 50 with the hint (recommended), or keep them fetching everything and only add the hint to `issue list`.
- **U10, `api get`'s byte budget**: 64 KiB after pruning (recommended), or another figure. The budget is per call, not per session.

## Risks and open points

- The gateway's behaviour for `attachment/content` is unknown until P1. If it redirects, `download` works only on the site route until the user decides how to handle the redirect (see P1).
- An issue with many large comments makes every default `issue view` heavier (C6). If P0.1 shows this matters, either accept the cost or drop the comment count and keep only the attachment count. No cheaper way to get the comment `total` from the issue GET is known.
- `api get` can reach any GET under `/rest/`, including endpoints that return other users' data the user is allowed to see. That is no more than the token already allows. It is documented in the skill rather than restricted.
- `api post|put|delete` can do anything the token can, including deletes that the hand-written commands deliberately don't offer. The gates are the skill's "ask first" rule, `--dry-run`, and Claude Code's permission prompt. None of them is enforced by the CLI itself. A read-only scoped token is the only hard limit, and that is the user's choice.
- The OpenAPI spec can lag behind the live API, or describe endpoints the site doesn't enable. `search` only helps find endpoints: `api get` sends any valid `/rest/` path, listed or not, and the 404 hint points back to `search`.
- The spec covers the platform API only. If P0.4 finds no agile spec, agile discovery is limited to the hand-written entries.
- `Chmod` and `os.Link` behave differently on non-darwin file systems (for example, some network mounts lack hard links). If `Link` fails with anything other than `EEXIST`, fall back to the existence check plus `Rename`.
- C8 changes the default of `project`, `board` and `sprint list` from everything to 50. A script that needs everything must add `--limit 0`. The hint on stderr makes the cut visible, so it never looks like the full list.
- The byte budget can refuse a response the agent really needs whole. The outline and the hint name the way out (`?fields=`, `--max-bytes 0`), so it costs at most one retry.
- `check --json` gains a key. Swift's `Decodable` ignores it. Any other consumer that decodes strictly would need updating; none is known.
- Several research points rest on secondary sources only (see "References"). None of the plan's decisions depends on them alone.

## Out of scope

- Converting wiki markup to Markdown.
- Tempo endpoints through `api`. A later `jira api --tempo` would need its own path rules, the Tempo base and the Tempo token, and Tempo's spec for `search`.
- Other workflow commands. Candidates, each with a pair like the attachments: a whole-ticket digest (fields, the newest comments, the attachment list and the links in one bounded view, which is what the ACM-10013 session needed), and linked or child issues with their status. They go through the graduation rule when agents keep needing them.
- Generating hand-written commands from the spec. Generated commands would wrap endpoints one to one, which the raw layer already does, and they would make the skill longer.

## References (researched 2026-12-11)

Primary sources:

- Anthropic, "Writing effective tools for AI agents": https://www.anthropic.com/engineering/writing-tools-for-agents
- Anthropic, "Equipping agents for the real world with Agent Skills" (progressive disclosure): https://www.anthropic.com/engineering/equipping-agents-for-the-real-world-with-agent-skills
- Cloudflare, "Introducing cf: the agentic CLI for the entire Cloudflare API": https://blog.cloudflare.com/cloudflare-cf-cli-launch, and the Forge generation pipeline: https://blog.cloudflare.com/forge-open-source-generation-pipeline/
- Command Line Interface Guidelines: https://clig.dev/
- `gh api`: https://cli.github.com/manual/gh_api
- AWS `s3` and `s3api`: https://docs.aws.amazon.com/cli/latest/userguide/cli-services-s3-commands.html and https://docs.aws.amazon.com/cli/latest/reference/s3api/index.html
- Azure `az rest`: https://learn.microsoft.com/en-us/cli/azure/use-azure-cli-rest-command, and commands generated from OpenAPI: https://github.com/Azure/aaz-dev-tools
- kubectl `get --raw` and `api-resources`: https://kubernetes.io/docs/reference/kubectl/generated/kubectl_get/ and https://kubernetes.io/docs/reference/kubectl/generated/kubectl_api-resources/
- Stripe CLI (`stripe get|post|delete`, sandbox unless `--live`, confirmation on delete): https://docs.stripe.com/stripe-cli/use-cli
- Atlassian `acli` (task-shaped `jira workitem …`): https://developer.atlassian.com/cloud/acli/reference/commands/jira-workitem/
- Jira Cloud platform OpenAPI spec (REST v2 paths): https://developer.atlassian.com/cloud/jira/platform/swagger.v3.json

Secondary or unverified:

- CLI vs MCP token and reliability benchmarks for coding agents.
- `cf --dry-run` and `cf schema`.
- Whether the AWS CLI is generated from botocore models.
- Write-safety advice for agent passthroughs (a `--yes` flag is no guard; the human approval prompt is).
