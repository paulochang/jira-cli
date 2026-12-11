# Tasks: `jira api`, attachment download, credential source

Status: done (released in 0.4.0). The boxes below were never ticked.

Source: `docs/implementation-plan-attachments-api.md`. Execute commit by commit, in the order below.

## Constraints

- Use Go stdlib only.
- Keep every test offline with `httptest`.
- Make `go build ./... && go vet ./... && gofmt -l . && go test ./...` pass at the end of every commit (`gofmt -l` prints nothing).
- Keep `config.Keychain = nil` in tests. Opt in only with `useFakeKeychain(t)`. Never run a path that uses the real `Security` store.
- Reset `seedConfig`, `seedTempoURL` and `seedTempoToken` with `t.Cleanup`.
- Never print tokens or dump the environment.
- Live-site commands: read-only only, with the saved `jira login`.
- Run no live write (Jira or Tempo) at all.
- Update in each commit its own usage line, `-h` text, `skill/jira-cli/SKILL.md` row and `README.md` mention, so the drift tests pass (`TestSkillCoversCommands`, `TestUsageMatchesDispatch`, `TestDocsFlagsAreRegistered`, `TestUsageFlagsMatchLeafHelp`, `TestHelpAtEveryLevel`).
- Change `check --json` and `macos/JiraSetup.swift` together.
- Keep SKILL.md generic: no personal paths, no `.env` or 1Password routes.
- Edit the ADR only through `manage_adr` `set_sections` (project `<index-project>`). Never use `update`. Check the result with `outline`.
- Write commit messages as subject plus body. Add no AI attribution and no Co-Authored-By.
- Do not commit until the orchestrator says so.

**Order:** C1, C2, P0, C3, C4, C5, C6, C7, P1, C8, C9, C10, C11, C12.

Not in this round: converting wiki markup to Markdown; Tempo endpoints through `api`; other workflow commands (whole-ticket digest, linked or child issues); generating hand-written commands from the spec.

Settled defaults used below: the download verb is `download`; `-o` is an alias of `--output`; downloaded files get 0644; `commentCount`/`attachmentCount` are added to default view JSON; a trimmed index is embedded; new lists default to 20 rows, `issue list` and the existing lists to 50; dedicated commands print lean text by default and pruned compact JSON with `--json`; `project`/`board`/`sprint list` default to 50 with the hint; `--max-bytes` defaults to 64 KiB.

Shared command-shape rules:

- Name new commands after their resource within two levels: the group is the resource root (`issue`, `board`, `attachment`); path parameters are positionals; query and body parameters are flags; a sub-resource is a subcommand of its parent's group with the parent's ID as the positional; the verb follows the method (`list`, `view`, `create`, `edit`, `delete`).
- Keep existing command names.
- Output: `jira api` subcommands print pruned JSON by default. Every other command prints lean text by default and pruned compact JSON with `--json`. `--raw` prints the body exactly as Jira sent it.
- Every list that can be large has a default limit. `--limit N` asks for more, `--limit 0` for all.
- Print this hint to stderr (never stdout) when a list is cut off:
  ```
  more: showing 20 of 312; --limit N for more, --limit 0 for all
  ```
- When Jira gives no total (`search/jql` pages on `nextPageToken`) print:
  ```
  more: showing 50, more exist; --limit N for more, --limit 0 for all
  ```
- Show the newest first where order matters (comments, changelog), and print the rows oldest to newest.

---

## C1: Credential source in auth errors and in `check`

Depends on: none.

### Code: `internal/config`

- [ ] Add `type Source string` with the values `env`, `keychain`, `file`, `flag` (`check --url/--email`) and `stdin`.
- [ ] Add fields `EmailSource`, `TokenSource` and `TempoTokenSource` to `Config`.
- [ ] Add fields `TokenShadows` and `TempoTokenShadows` to `Config` (the saved source that an env value hides, else empty).
- [ ] Tag all of them `json:"-"`, like `TempoURL`, so `Save` never writes them.
- [ ] In `Load()`, set the env overlay (`JIRA_EMAIL`, `JIRA_TOKEN`, `TEMPO_TOKEN`) source to `env`.
- [ ] If the file, for the same server, had a token or keychain marker for that credential, set `…Shadows` to `keychain` or `file`.
- [ ] When the `SameServer` check drops the saved credentials, set no shadows.
- [ ] Set `keychain` for a keychain read.
- [ ] Set `file` for any other non-empty value from the file.

### Code: `cmd/jira`

- [ ] In `check --token-stdin` and `--tempo-token-stdin`, set the source to `stdin` where they override the token.
- [ ] In `check --email`, set the source to `flag`.
- [ ] Leave `login`'s sources empty.
- [ ] Make an empty source append nothing to an error (no dangling `token from`).

### Code: `internal/client`

- [ ] Make `New` copy the sources.
- [ ] Add `Source string` to `*client.Error`.
- [ ] In `send`, on a 401 or 403, set `e.Source` from the target's credential: Jira's token (plus the email when their sources differ) or Tempo's token.
- [ ] Never expose Jira's source in a Tempo error or the reverse.
- [ ] In `Error()`, append the source in parentheses at the very end, after the hint and after any server messages.
- [ ] Produce these texts:
  - `jira: HTTP 401: unauthorized (check token/credentials) (token from JIRA_TOKEN in the environment, which overrides the keychain login saved by jira login)`
  - `jira: HTTP 401: unauthorized (check token/credentials) (email from JIRA_EMAIL in the environment, token from the keychain)`
  - `tempo: HTTP 401: unauthorized (check token/credentials): Token is invalid (token from the keychain, saved by jira login)`
- [ ] On a 403, print the same text without the credentials hint (`parseError` adds the hint only for 401).
- [ ] Print only the source: no value, length or prefix.
- [ ] Report only the final error for a 401 during route settling (site 401 then gateway retry), as now.

### Code: `cmd/jira/check.go`

- [ ] Text: add one line per credential after `route`:
  ```
  jira login: email file, token env (JIRA_TOKEN; hides the keychain login saved by jira login)
  tempo token: keychain
  ```
- [ ] `--json` (unpruned, as now): add
  `"credentials":{"jira":{"email":"file","token":"env","shadows":"keychain"},"tempo":{"token":"keychain"}}`
- [ ] Leave out `tempo` when Tempo isn't configured.
- [ ] Leave `macos/JiraSetup.swift` unchanged (`struct Check: Decodable` ignores unknown keys). If it ever shows the source, make the Swift property optional.
- [ ] Note in the commit message that the key is new and the Setup app needs no change.

### Tests

- [ ] `internal/config`: each source (env, keychain via `useFakeKeychain`, file).
- [ ] `internal/config`: `shadows` set only on the same server.
- [ ] `internal/config`: sources never persisted by `Save`.
- [ ] `internal/client`: 401 and 403 from Jira and from Tempo carry the right text.
- [ ] `internal/client`: a Jira source never shows in a Tempo error, nor the reverse.
- [ ] `internal/client`: an empty source adds nothing.
- [ ] Keep the tests that pin the exact 401 text (`route_test.go`, `client_test.go`, `check_test.go`) valid with an empty source, and add new cases with a source.
- [ ] `cmd/jira/check_test.go`: the text lines and the `credentials` JSON key, including the env-over-keychain case.

### Docs

- [ ] Update `check` rows in SKILL.md and README for the new lines and key.

Commit: `Show the credential source in auth errors and in check`

---

## C2: `jira api get`

Depends on: none.

```
jira api get PATH [--paginate] [--limit N] [--raw] [--max-bytes N]
```

### Code: the `api` group

- [ ] Create `cmd/jira/api.go` with `cmdAPI` (`checkGroup("api", args)`).
- [ ] Add `case "api"` in `run`.
- [ ] Add `api` to the `subs` map in `drift_test.go`.
- [ ] Make `jira api -h` name `search` first.
- [ ] Add `moreHint(shown, total int, more bool)` as the shared helper that prints the `more:` lines above. Use it everywhere.

### Code: `apiPath`

- [ ] Add pure `apiPath(string) (path string, q url.Values, err error)`, shared with C11. Return usage errors (exit 2) for all failures.
- [ ] Require the path to start with `/rest/`. Accept and normalise `rest/api/2/…` (no leading `/`).
- [ ] Reject an absolute URL (any scheme or `//host`).
- [ ] On the raw string, reject `%2e`, `%2E`, `%2f`, `%2F`, `%5c`, a backslash, `#` and control characters.
- [ ] On the decoded path, reject `.` or `..` segments and empty segments (`//`).
- [ ] Send the path exactly as the user escaped it (never the decoded form), so `%20` or `+` arrive byte-for-byte.
- [ ] Allow a query string. Parse it into `url.Values` and pass it to `Do`, which re-encodes it.

### Code: transport and output

- [ ] Call `cl.Do("GET", path, q, nil, &raw)` with `raw json.RawMessage`. Never use `url.ResolveReference`; the gateway prefix `/ex/jira/<cloudId>` must survive.
- [ ] Default output: pruned JSON through `c.printJSON`.
- [ ] `--raw`: print the body verbatim plus a newline, not re-encoded, key order kept.
- [ ] Accept `--json` and change nothing. State this in `-h`.
- [ ] On a non-JSON 2xx, keep the existing `send` error. Under `/rest/api/2/attachment/content/`, append `(use jira attachment download ID)`. Never send binary bytes to stdout through `api`.
- [ ] On a 404, append `(find the endpoint with jira api search)` once C3 exists.

### Code: limits and byte budget

- [ ] Without `--paginate`, send the PATH as given.
- [ ] When the response says there is more (`isLast: false`, a `nextPageToken`, or `startAt + len < total`), print to stderr:
  `more: showing 50 of 312; --paginate --limit N for more, or startAt=/maxResults= in PATH`
- [ ] With `--paginate`, default `--limit` to 100 items (`--limit 0` for all). The hint names `--limit`.
- [ ] Make `--limit` without `--paginate` a usage error.
- [ ] Add `--max-bytes N`, default 64 KiB of output after pruning, `0` for all. Apply it to `--raw` too.
- [ ] Over the budget: print nothing to stdout, exit 1, and print to stderr:
  ```
  error: response is 412 KB after pruning, over --max-bytes 64KB
  outline: fields (object, 830 keys), names (object, 830 keys), renderedFields (object)
  narrow it: ?fields=a,b in PATH, --limit N, or --max-bytes 0 for all
  ```
- [ ] Make the outline list top-level keys with their type and item or key count, one level deep.

### Code: `--paginate`

- [ ] Add `client.PagesRaw(path, q, limit)`. Leave the typed `paged` alone.
- [ ] Choose the item key: the first of `values`, `issues`, `comments`, `worklogs` that holds an array; else the single top-level key holding an array; else treat the response as not paged: print it as is with a note on stderr.
- [ ] For a bare-array response (`/field`, `/issue/X/remotelink`), print it as is.
- [ ] Next page: `nextPageToken` if present, else `startAt += len(items)`.
- [ ] Stop on `isLast: true`, on `startAt >= total` when there is no `isLast`, or on an empty page.
- [ ] Treat a `startAt` given in PATH as the first page.
- [ ] Never request `self`, `nextPage` or any other URL from the body (same rule as `tempoPages`).
- [ ] Output the first page's object with the item key replaced by all items, `isLast: true`, and `nextPageToken`, `startAt`, `maxResults` removed. Prune it like a single page unless `--raw`.
- [ ] `--limit N` stops after N items (default 100, `0` for all).
- [ ] Hard cap of 100 pages: past it, fail with `more than 100 pages; narrow the query or pass --limit` and print no truncated result.

### Tests

- [ ] `apiPath`: table of accepted and rejected paths, including an escaped character and a `jql=` query with `=` and spaces that reaches the fake unchanged in meaning.
- [ ] Fake sees GET with the path and query intact under a gateway-style base (`{{URL}}/ex/jira/abc`). A rejected path makes no request at all.
- [ ] Pruned by default: `self` and `avatarUrls` gone; `id`, `key`, `accountId` survive. `--raw` is byte-for-byte the fake's body.
- [ ] A non-JSON 2xx is an error, with the hint for `attachment/content`.
- [ ] `--paginate` over `isLast`+`values` (agile), `total`+`comments`, `nextPageToken`+`issues`, a bare array, `--limit`, its default of 100, and the 100-page cap.
- [ ] The `more:` hint on a single page that says there is more; none when `isLast` is true.
- [ ] A response over `--max-bytes`: no stdout, exit 1, outline on stderr. `--max-bytes 0` prints all.
- [ ] A fake returning a `nextPage` URL on another host proves it is never requested.
- [ ] `jira api` and `jira api -h` print the group's usage lines. `jira api get -h` exits 0 with no request.
- [ ] A drift test pins `moreHint`'s wording against SKILL.md.

### Docs

- [ ] Add the usage line, `-h`, SKILL.md row and README mention for `api get`.
- [ ] Explain the `more:` stderr line once in SKILL.md's output section.

Commit: `Add jira api get with pruning, pagination and a byte budget`

---

## P0: Read probes

Depends on: C2.

Run only when the orchestrator says so. All commands are live and read-only. Run them through `go run ./cmd/jira api get …` with the saved `jira login`. Never touch the token. No commit until the fixtures are written.

- [ ] P0.1: run `jira api get '/rest/api/2/issue/ACM-10013?fields=comment,attachment' --raw`. Record the `comment` envelope (`total`, `comments`, `maxResults`) inside an issue GET and whether Jira truncates the embedded comments.
- [ ] P0.2: run `jira api get /rest/api/2/attachment/90001 --raw`. Record the metadata shape (`filename`, `size`, `mimeType`) and the `content` host.
- [ ] P0.3: run `jira check`. Record which route this machine uses (site or gateway).
- [ ] P0.4: check on the public web (not the Jira site) whether Atlassian publishes an OpenAPI spec for the Jira Software (agile) API next to the platform one. Record yes or no. If no, C3 indexes the agile endpoints the CLI already uses (board, sprint) from a small hand-written file in the same format, and `describe` says so.
- [ ] P0.5: run `jira api get '/rest/api/2/issue/ACM-10013/changelog?maxResults=2' --raw` and `jira api get '/rest/api/2/field/search?maxResults=2' --raw`. Record the changelog envelope, whether the changelog endpoint has a server-side filter, and whether this token may use the paged field search.
- [ ] Sanitise P0.1 into `testdata/cloud/issue_attach.json` and P0.2 into `testdata/cloud/attachment_meta.json`: `example.atlassian.net`, fake account IDs, no real file names or bodies.
- [ ] Do not probe the content endpoint through `api`. It is probed in P1.

---

## C3: `jira api search` and `jira api describe`

Depends on: C2, P0.4.

```
jira api search TERMS... [--method M] [--limit N]
jira api describe METHOD PATH
```

### Code: the index

- [ ] Add `scripts/update-apispec.sh`. Make it download the spec(s) into a scratch directory, unauthenticated and without credentials, from developer.atlassian.com only. Platform spec: `https://developer.atlassian.com/cloud/jira/platform/swagger.v3.json`.
- [ ] Add a stdlib generator, `go run ./internal/apispec/gen SPEC...`, wired to `go generate`. Make it write `internal/apispec/index.json.gz`, embedded with `embed`.
- [ ] Per operation keep: method, path, summary, `operationId`, tags, deprecated, the parameters (name, in, required, type), and the request body's top-level properties, resolving `$ref` one level.
- [ ] Record the spec's `info.version` and the download date in the index. Make `describe` print them.
- [ ] Make the generator print the compressed size. Record it in the commit message.
- [ ] If P0.4 found no agile spec, add a small hand-written file in the same format for the agile endpoints the CLI uses (board, sprint). Make `describe` say so for those.

### Code: `search`

- [ ] Require every term to match, case-insensitively, the path, summary, `operationId` or a tag.
- [ ] Rank path matches over summary matches, deprecated operations last.
- [ ] Text output: one tab-separated line per operation, for example `GET	/rest/api/2/issue/{issueIdOrKey}/remotelink	Get remote issue links`.
- [ ] `--method` filters by method. `--limit` defaults to 20. `--json` gives the same fields as objects.
- [ ] With no match, exit 1 with `no endpoint matches; try fewer or other words`.

### Code: `describe`

- [ ] Match a template path or a concrete one (`/rest/api/2/issue/ACM-1/remotelink` matches `{issueIdOrKey}`). Literal segments win over templates.
- [ ] Print the summary, the parameters (`in`, name, required, type) and the body's properties.
- [ ] Name the `jira` command that wraps the endpoint, if any, from a small hand-kept table checked by a test (for example `issue attach` rather than a raw multipart POST).
- [ ] Make neither command make a network call.
- [ ] Add the 404 hint `(find the endpoint with jira api search)` to `api get` if not yet added.

### Tests

- [ ] Generator on a small fixture spec in `testdata/apispec/`: `$ref` resolution, deprecated flags, output stable byte for byte.
- [ ] `search`: AND matching, ranking, `--method`, `--limit`, no-match exit code.
- [ ] `describe`: template vs concrete paths, a literal segment beating a template, an unknown path, the wrapping-command note.
- [ ] The embedded index loads and holds more than 400 operations.
- [ ] Every `/rest/api/2/...` path that `internal/client` calls is in the index (agile too, if P0.4 found a spec or the hand-written file exists).
- [ ] The fake server fails the test on any HTTP request.

### Docs

- [ ] Add usage lines, `-h`, SKILL.md rows and README mention for `api search` and `api describe`.

Commit: `Add jira api search and describe from an embedded OpenAPI index`

---

## C4: `client.Download`

Depends on: P0.

```go
func (c *Client) Download(path string, query url.Values, w io.Writer) (int64, error)
```

### Code

- [ ] Target Jira only: Basic auth from `authorize`, header `Accept: */*`.
- [ ] Use `uploadClient()`: no total timeout, the shared 60s `ResponseHeaderTimeout` still applies, plus `noRedirect`.
- [ ] Go through the same `settleRoute` path as `do`. Retry only when nothing has been written to `w`.
- [ ] Refactor the error branch of `send` into `responseError(t, resp, body)`. Use it in both paths. Make `Download` read at most 1 MiB of an error body.
- [ ] On a 3xx, return an error naming the `Location` printed without its query string. Apply the same in `send`.
- [ ] Never replay the request, so Authorization never reaches another host.
- [ ] On 2xx, `io.Copy` to `w` and return the count. The "2xx must be JSON" rule does not apply to this method.
- [ ] Do not add `redirect=false` inside the method. Callers pass it in `query`.

### Tests (`internal/client/client_test.go`)

- [ ] With `redirect=false`, the fake answers 200 with bytes. Assert the exact path, query, Basic auth and `Accept`.
- [ ] Without it, the fake answers 303 to a second fake server. Assert an error naming the `Location` without its query, and that the second server recorded no request.
- [ ] A 404 with a Jira error body gives the parsed `*client.Error`.
- [ ] Under a gateway-style base, the prefix is kept.
- [ ] Assert the client has no `Timeout` set (do not sleep).
- [ ] Add a test that the `send` 3xx error also prints `Location` without its query.

### Docs

- [ ] None beyond code comments (no user-facing command).

Commit: `Add client.Download and hide redirect query strings in errors`

---

## C5: `issue attachments`, `attachment download`, ID in `--fields attachment`

Depends on: C4, P0.2.

### Code: wiring

- [ ] Create `cmd/jira/attachment.go`.
- [ ] Add `issue attachments` as a new case in `cmdIssue`.
- [ ] Add `cmdAttachment` (`checkGroup("attachment", args)`, single case `download`) and `case "attachment"` in `run`.
- [ ] Add `attachment` to the `subs` map in `drift_test.go`.

### Code: shared filters

- [ ] `--name GLOB`: `path.Match` on the file name, case-insensitive (`'*.csv'`, `'Page*'`). Repeatable; a file matching any is kept.
- [ ] `--type T`: a MIME type (`text/csv`) or a prefix ending in `/` (`image/`). Repeatable.
- [ ] A bad glob is a usage error (exit 2).
- [ ] A filter matching nothing: the list prints nothing and exits 0; a download exits 1 with `no attachment on ACM-1 matches --name '*.pdf'`.

### Code: `jira issue attachments KEY [--name GLOB]... [--type T]... [--limit N]`

- [ ] Make one request: `GetIssueFields(key, "attachment")`.
- [ ] Text: tab-separated table `ID FILENAME MIME SIZE CREATED AUTHOR`, newest first. Size through `humanSize`, date trimmed to `YYYY-MM-DD`, author is the `displayName`.
- [ ] Default `--limit 20` with the `more:` hint (total known).
- [ ] When anything is listed, print a last stderr line: `total: 3 files, 1.2MB; download with jira attachment download --issue KEY (same filters) or by ID`.
- [ ] `--json`: pruned and compact, without `content` and `thumbnail`. `id` survives.

### Code: `jira attachment download`

```
jira attachment download ID... [--dir DIR | -o FILE|DIR|-] [--force] [--dry-run]
jira attachment download --issue KEY [--name GLOB]... [--type T]... [--dir DIR] [--force] [--dry-run]
```

- [ ] Select by IDs (global) or by `--issue KEY` with the shared filters. Giving both is a usage error. `--issue KEY` with no filter means every attachment on the issue.
- [ ] Reject a non-numeric ID as a usage error with no request sent.
- [ ] Request 1, metadata: with `--issue`, one `GetIssueFields(key, "attachment")` for all; with IDs, one `GET /rest/api/2/attachment/{id}` per ID. The first call settles the route.
- [ ] Request 2, content: per file, `GET /rest/api/2/attachment/content/{id}?redirect=false` through `client.Download`, built from the configured base.
- [ ] Never use the `content` URL from the metadata.
- [ ] Plan before any byte: resolve every file's metadata, file name check and destination first. Then check every conflict: an existing file without `--force`, an unsafe server name, an unknown ID. If any check fails, list all problems and download nothing.
- [ ] `--dir DIR` (default `.`) is joined with each server file name. The directory must exist; do not create it.
- [ ] `-o, --output FILE|DIR|-` works only with a single ID. FILE is any path the user chose. An existing directory gets the server's name inside it. `-` writes to stdout and cannot combine with `--json`.
- [ ] Duplicate names in one batch: the newest keeps the name; the others are saved as `<id>-<name>`. Mark their output line `renamed: duplicate name`.
- [ ] Server file name safety (only when the name comes from the server, not with `--output FILE`): reject an empty name, `.`, `..`, names containing `/`, `\` or NUL, and names with control characters. The error suggests downloading that one by ID with `--output`. Never rewrite the name silently.
- [ ] `--dry-run`: make the same metadata requests and no content request. Print the plan (ID, name, size, destination, and `overwrite` or `renamed` where they apply) plus the total size.
- [ ] Add `writeAtomic` helper, following `config.Save`'s pattern:
  - [ ] Download into `os.CreateTemp(dir, "."+name+".*.part")`.
  - [ ] Check the byte count against the attachment's `size`.
  - [ ] `Sync`, `Chmod(0644)`, `Close`.
  - [ ] Without `--force`, finish with `os.Link(tmp, dst)` then remove the temp file (fails if the destination appeared meanwhile).
  - [ ] If `os.Link` fails with anything other than `EEXIST`, fall back to an existence check plus `os.Rename`.
  - [ ] With `--force`, finish with `os.Rename`.
  - [ ] On any error, remove the temp file; leave nothing half-written.
- [ ] A failure during the batch (network, size mismatch, a 404 for an attachment deleted meanwhile): stop and exit 1. Keep the files already saved; their lines are already printed. Name in the error what was not downloaded, so the agent can rerun with those IDs.
- [ ] `-o -` to a terminal: if stdout is a terminal and the MIME type is not textual (`text/*`, `application/json`, `application/xml`, `+json`, `+xml`), refuse unless `--force`.
- [ ] Define "terminal" as `os.Stdout.Stat()` having `ModeCharDevice` and stdout not being `os.DevNull` (`os.SameFile` against `os.Stat(os.DevNull)`), so `-o - >/dev/null` works.
- [ ] Add a pure MIME-textual predicate function.
- [ ] A size mismatch on stdout: report on stderr after the bytes, exit 1.
- [ ] Text output: one line per file, then a total line when more than one file:
  ```
  saved Sample+Report.csv (83.0KB) to ./Sample+Report.csv
  saved 90002-Sample+Report.csv (80.1KB) to ./90002-Sample+Report.csv (renamed: duplicate name)
  saved 2 files (162.4KB) to .
  ```
- [ ] Print server-supplied names through a helper that quotes them (`strconv.Quote`) only when they contain non-printable characters.
- [ ] `--json`: `[{"id","filename","size","mimeType","path","renamed"}]`, unpruned, always an array (one file or many).
- [ ] Register `output` and `o` on the same variable (`-o` is the CLI's first short flag).
- [ ] If the drift extractor cannot read `-o|--output` from the usage line, add a small alias table to `TestUsageFlagsMatchLeafHelp`.
- [ ] Usage errors (exit 2): IDs together with `--issue`; `--name` or `--type` without `--issue`; `-o` with several IDs or with `--issue`; `-o -` with `--json`; `--dir` with `-o`; no ID and no `--issue`.

### Code: `issue view --fields attachment`

- [ ] Make `flatEntry` print `90001 Sample+Report.csv (83.0KB)` for an attachment.
- [ ] Use the same entry in `issue list --fields attachment` cells, joined with ` | `.
- [ ] In `--json`, drop `content` and `thumbnail` from attachment objects by shape in `pruneIn` (the `attachment` parent, which also covers `jira api get` output). Never use `noisyKeys`. Keep `id`.
- [ ] Keep everything under `--raw`.
- [ ] Update the pinned tests and the SKILL.md line (`attachment` as `id file (size)`).

### Tests (`cmd/jira/attachment_test.go`, `runCLI` against fakes)

- [ ] `issue attachments`: the table, newest first; `--name` (repeated, case-insensitive); `--type` (exact and prefix); the limit and `more:` hint; the total line on stderr; `--json` without `content`/`thumbnail`; a bad glob (exit 2).
- [ ] `download ID`: the metadata request, then the content request with `redirect=false` to `/rest/api/2/attachment/content/{id}` on the fake's base, even when the fixture's `content` points to another host.
- [ ] `download ID ID`: one metadata call per ID, files in order, the total line.
- [ ] `download --issue KEY`: one issue request for metadata (no per-ID calls), then the filtered set. With no filter, all of them. A filter matching nothing exits 1 with no content request.
- [ ] Plan before any byte: an existing file in the batch, an unsafe name, or an unknown ID means no content request at all, and every problem is listed.
- [ ] Duplicate names: the newest keeps the name, the others get `<id>-<name>` and the `renamed` note.
- [ ] `--dry-run`: metadata requests only (the fake fails on a content request), and the plan with the total.
- [ ] Failure mid-batch: earlier files stay, no `.part` file, exit 1, the error names the IDs not downloaded.
- [ ] File safety: server names `../x`, `a/b`, a NUL, `..`, and a control character are rejected with no file created; the same names are accepted for one ID with `--output FILE`.
- [ ] An existing file with and without `--force`.
- [ ] A short body (size mismatch): no file and no `.part` file left.
- [ ] `--output DIR`.
- [ ] `-o -` to a non-TTY stdout.
- [ ] A 404 on the metadata call sends no content request.
- [ ] A non-numeric ID sends nothing.
- [ ] Every usage error listed above.
- [ ] Flag parsing through `parse`: `-o -`, `--output -`, `--output=-` and `-o -` placed after the ID all give the value `-`.
- [ ] `issue view --fields attachment`: the ID in the text, no URLs in `--json`.
- [ ] `jira attachment` and `jira attachment -h` print the group's usage lines (`TestHelpAtEveryLevel` covers the leaves).
- [ ] Test the MIME predicate as a pure function. Leave the `Stat` call untested.
- [ ] Test the `os.Link` non-EEXIST fallback to Rename where it can be forced.

### Docs

- [ ] Add usage lines, `-h`, SKILL.md rows and README mention for `issue attachments` and `attachment download`.
- [ ] Update the SKILL.md `attachment` field format line.
- [ ] Add the `attachment` group to the drift `subs` map.

Commit: `Add issue attachments and attachment download`

---

## C6: Comment and attachment hint in the default `issue view`

Depends on: P0.1.

### Code

- [ ] Add `comment` and `attachment` to the default field list in `issueView`.
- [ ] Text: add one line after the links block and before the description, only when either count is above zero:
  ```
  comments: 1, attachments: 1 (jira issue comment KEY, jira issue attachments KEY)
  ```
- [ ] Use the view's lowercase `key: value` style.
- [ ] Take the comment count from the envelope's `total`, not `len(comments)`.
- [ ] `--json` (default fields): remove the two fields' bodies. Add `"commentCount"` and `"attachmentCount"` when above zero.
- [ ] Leave `--raw` without `--fields` unchanged (no `fields` sent, Jira's full body).
- [ ] If P0.1 shows heavy comment bodies matter, report it to the orchestrator before dropping the comment count.

### Tests

- [ ] The line present and absent.
- [ ] `total` preferred over the array length.
- [ ] Default JSON free of the comment bodies, with the two counts.
- [ ] Update the pinned view tests this changes.

### Docs

- [ ] Update SKILL.md and README for the new line and JSON keys.

Commit: `Show comment and attachment counts in issue view`

---

## C7: `issue comment KEY` lists the comments

Depends on: none.

### Code

- [ ] Without `--body`, list comments: `GET /rest/api/2/issue/{key}/comment`, paged on `startAt`/`total`, key `comments`. Either generalise the typed `paged` struct to take `comments` or use `PagesRaw` from C2.
- [ ] Send `orderBy=-created`. Print the newest 20 by default, oldest to newest, with the `more:` hint (`showing 20 of 57`). `--limit N` for more, `--limit 0` for all. Count comments, not lines.
- [ ] Text: one block per comment, same format as `issue view --fields comment` (`author date:` then the `compactWiki` body), mentions resolved as there.
- [ ] `--json`: pruned and compact.
- [ ] Decide list or post by presence of `--body` (`fs.Visit`), not by its value. An explicit `--body ""` is a usage error.
- [ ] Fix `issue transition` the same way (`cmd/jira/issue.go` checks `*to != ""` today): an explicit empty `--to` is a usage error (exit 2, no request).
- [ ] State in the help text that without `--body` the command only reads.
- [ ] Change every "ask first" list that names the bare command to `issue comment --body`: CLAUDE.md live-site rules, README "Commands that change something" paragraph, the SKILL.md write list.
- [ ] Change `check`'s `ADD_COMMENTS` capability row `commands` string (`cmd/jira/check.go`) from `issue comment` to `issue comment --body`. This is in `check --json` (`capabilities[].commands`).
- [ ] Check whether `macos/JiraSetup.swift`'s `Check` struct shows `commands`. If it does, change both together.
- [ ] Usage line: `issue comment KEY [--body B] [--limit N]   (lists comments without --body)`.
- [ ] SKILL.md row describes both forms.
- [ ] Record in the commit message that this changes ADR decision 13 ("lists fetch all by default"); C12 records it in the ADR.

### Tests

- [ ] `issue comment KEY`: GET only (a fake that fails on POST), `orderBy=-created`, the newest 20 printed oldest first, the hint, `--limit 0` paging over two pages, mentions.
- [ ] `issue comment KEY --body B` still posts exactly as before.
- [ ] `issue comment KEY --body ""` and `issue transition KEY --to ""` are usage errors (exit 2, no request).
- [ ] `check`: the capability row's new text, in text and `--json`.

Commit: `List comments with issue comment and decide by --body presence`

---

## P1: One live download and the gateway

Depends on: C5.

Run only when the orchestrator says so. All commands are live and read-only. Use a scratch directory as `$SCRATCH`.

- [ ] Run `jira issue attachments ACM-10013`.
- [ ] Run `jira attachment download 90001 -o -` piped to `head -5`. Record that `redirect=false` gives a 200 with the bytes and that the count matches `size` (84992).
- [ ] Run `jira attachment download --issue ACM-10013 --name '*.csv' --dir "$SCRATCH" --dry-run`, then the same without `--dry-run`, into the scratch directory.
- [ ] Run it on the route this machine uses (P0.3). If that is the site route, run once more with `JIRA_API_URL` set to the gateway, so both routes are seen.
- [ ] If the gateway answers 3xx even with `redirect=false`: stop. Keep the download as an error naming `Location`. Build nothing for redirects. Report to the orchestrator that the user must decide whether to follow a redirect to Atlassian's media host and whether without the Basic header.
- [ ] Record the outcome in `docs/cloud-probe-2026-12-09.md` (or a dated addendum). Write a sanitised fixture for any response worth keeping.

---

## C8: Default limits and the `more:` hint on the existing lists

Depends on: C2.

### Code

- [ ] `issue list`: keep the default of 50. Add the hint. Search pages on `nextPageToken`, so use the "more exist" form without a total.
- [ ] `project list`, `board list`, `sprint list`: default to 50 rows (was `--limit 0`). Print the hint when cut off. `--limit 0` still fetches everything.
- [ ] Give `tempo list` and `tempo day` no row limit.
- [ ] Make the typed `paged` helper return whether more exist (from `total` or `isLast` per page), so no extra request is needed.
- [ ] Show the new defaults in usage lines and `-h`: `--limit N (default 50, 0 = all)`.
- [ ] Explain the `more:` line (stderr) once in SKILL.md's output section.

### Tests

- [ ] Each list: the default limit; the hint on stderr when cut off, with and without a total; no hint when everything fits; `--limit 0` fetching every page with no hint.
- [ ] stdout under `--json` stays one valid JSON value when the hint is printed.
- [ ] The drift test pins `moreHint`'s wording against SKILL.md.

### Docs

- [ ] Update usage lines, `-h`, SKILL.md rows and README for the new defaults. Note in the commit message that scripts needing everything must add `--limit 0`.

Commit: `Default limits and a more: hint on the existing lists`

---

## C9: `jira issue changelog KEY`

Depends on: C2, P0.5.

```
jira issue changelog KEY [--field F]... [--limit N] [--since D]
```

### Code

- [ ] Add `changelog` as a new case in `cmdIssue`.
- [ ] Request `GET /rest/api/2/issue/{key}/changelog` (`values`/`isLast`/`total` envelope, as pinned by P0.5).
- [ ] To get the newest N, send one request with `maxResults=0` to read `total`, then fetch the last pages from `startAt = total - N`.
- [ ] `--field` filters items client-side. Repeatable (`--field status --field assignee`). Use a server-side filter only if P0.5 found one.
- [ ] `--since D` (`YYYY-MM-DD`, the user's time zone like `tempo`) stops once entries are older.
- [ ] Text: one line per changed item, newest N entries, printed oldest to newest:
  ```
  2026-12-10 Ana Lima: status In Progress → In Review
  2026-12-10 Ana Lima: assignee Ana Lima → Bo Chen
  ```
- [ ] Use `fromString`/`toString` for the values. Cut long values to 80 characters with `…`. `--raw` gives the full body.
- [ ] Default `--limit 20` entries, with the `more:` hint.
- [ ] `--json`: pruned and compact: `[{"created","author","items":[{"field","from","to"}]}]`. Keep `from`/`to` account IDs beside the strings.

### Tests

- [ ] The newest-N paging (the `maxResults=0` probe, then the right `startAt`).
- [ ] `--field`, `--since`, the 80-character cut, the hint.
- [ ] `--json` and `--raw`.

### Docs

- [ ] Add usage line, `-h`, SKILL.md row and README mention.

Commit: `Add issue changelog`

---

## C10: `jira field list`

Depends on: C2, P0.5.

```
jira field list [--search S] [--custom] [--limit N]
```

### Code

- [ ] Add a new top-level group `field`: `case "field"` in `run`, `subcommand("field", args)` like `project` and `board`, only `list`. Add `field` to the drift `subs` map if the drift test needs it.
- [ ] Request `GET /rest/api/2/field`, one call. Filter and limit client-side.
- [ ] If P0.5 showed `/field/search` works for this token, use it instead (server-side paging and filtering).
- [ ] Text: tab-separated table `ID NAME TYPE`, sorted by name. TYPE is `schema.type` plus `schema.custom`'s last segment for custom fields.
- [ ] `--search S`: case-insensitive substring match on the ID or the name.
- [ ] `--custom`: show only custom fields.
- [ ] Default `--limit 20` with the `more:` hint (total known).
- [ ] `--json`: pruned and compact (`id`, `name`, `custom`, `schema.type`, `schema.custom`). `--raw` is the full array.

### Tests

- [ ] `--search`, `--custom`, sorting, the limit and hint, and `--json` keeping `id`.

### Docs

- [ ] Add usage line, `-h`, SKILL.md row and README mention.

Commit: `Add field list`

---

## C11: `jira api post|put|delete`

Depends on: C2.

```
jira api post PATH [--input FILE|-] [--dry-run] [--raw]
jira api put PATH [--input FILE|-] [--dry-run] [--raw]
jira api delete PATH [--dry-run] [--raw]
```

### Code

- [ ] Add `post`, `put` and `delete` to `cmdAPI`. The method is the subcommand. Add no `-X` and no implicit POST.
- [ ] Apply the same `apiPath` checks as `get`.
- [ ] `--input FILE|-` is the JSON request body, at most 10 MiB, validated with `json.Valid` before any request. Invalid JSON is a usage error with nothing sent.
- [ ] Allow `post` and `put` with no body. `delete` takes none (`delete --input` is a usage error).
- [ ] Send the body through `Do` as `json.RawMessage` with `Content-Type: application/json`.
- [ ] Do not support multipart uploads. Do not send `X-Atlassian-Token`.
- [ ] `--dry-run`: print the method, the path with its query and the indented body. Exit 0 with no request.
- [ ] Output: a JSON response is pruned by default; `--raw` prints the verbatim body.
- [ ] For an empty response (204), print a `done()` summary: `{"method":"DELETE","path":"/rest/api/2/…","ok":true}`.
- [ ] Send errors through `send` as for every write, with the C1 credential source on 401 and 403.
- [ ] Add no `--yes` flag.
- [ ] SKILL.md: list `jira api post|put|delete` with the write commands under "ask first": show the `--dry-run` to the user and run only after a yes.
- [ ] README: add a Claude Code permission example that allows `Bash(jira api get:*)`, `Bash(jira api search:*)` and `Bash(jira api describe:*)`, and never `Bash(jira api:*)`.
- [ ] CLAUDE.md live-site rules: add `jira api post|put|delete` to the list of writes.
- [ ] Run no write through it live until the user explicitly asks for one specific write.

### Tests

- [ ] Each method against a fake: the exact method, path, query, `Content-Type` and body.
- [ ] Usage errors with no request (the fake fails on any call): invalid JSON, `delete --input`, a body over 10 MiB, a rejected path.
- [ ] `--dry-run` sends nothing (the fake fails on any call) and prints the request.
- [ ] A 204 prints the summary.
- [ ] A 400 gives Jira's parsed field errors.
- [ ] `--raw` is verbatim.
- [ ] `TestDocsFlagsAreRegistered` and `TestSkillCoversCommands` pass with the new usage lines.

### Docs

- [ ] Add usage lines, `-h`, SKILL.md rows and README mention.

Commit: `Add jira api post, put and delete with --dry-run`

---

## C12: Documentation that spans the commits

Depends on: C1 to C11, P1.

### Docs: `skill/jira-cli/SKILL.md`

- [ ] Add a short "two layers" section in this order: use a wrapped command when one exists; otherwise `jira api search WORDS`, then `jira api describe METHOD PATH`, then `jira api get`. Never `--raw | jq` on a wrapped command for something `api get` returns directly, and never the token.
- [ ] Add the attachment workflow: `jira issue attachments KEY` (with filters), then `jira attachment download --issue KEY` with the same filters, or by IDs.
- [ ] State that `api get`, `api search`, `api describe`, `issue attachments` and `attachment download` are reads, safe to run freely. State that `api post|put|delete` are writes under "ask first", with a `--dry-run` shown first.
- [ ] Document the new `attachment` field format, the default-view hint, and the credential source in 401 errors. Tell the agent: when the error names `JIRA_TOKEN` from the environment, rerun without the injected variables and do not touch the token.
- [ ] Add one paragraph on the token budget: lists are capped by default; a `more:` line on stderr means there is more; narrow (`--fields`, `--field`, `--since`, `?fields=`) before raising `--limit` or `--max-bytes`.
- [ ] Do not list endpoints. Keep it short and generic (no personal paths or secret-manager routes).

### Docs: `README.md`

- [ ] Describe the two layers in a few lines.
- [ ] Include the permission example from C11.

### Docs: `CLAUDE.md`

- [ ] Architecture: add `Download` beside `Upload` (streams, no total timeout, never follows redirects, `redirect=false` from the caller); `PagesRaw`; `internal/apispec` (the embedded index, its generator, refreshing with `scripts/update-apispec.sh` plus `go generate`); the `Source` fields in config (`json:"-"`); the `cmd/jira/api.go` and `attachment.go` files.
- [ ] Commands: add the spec refresh step.
- [ ] Testing: add the new test files and `testdata/apispec/`.

### Docs: ADR (`manage_adr`, `set_sections`, never `update`)

- [ ] Add a new `##` section recording:
  - the two layers and the graduation rule, with the precedents (AWS, Azure, kubectl, Stripe, gh, Cloudflare) and Anthropic's tool guidance;
  - the method as a subcommand, so permission rules can tell reads from writes, and no `--yes`;
  - the naming rule for new hand-written commands, with existing commands keeping their names;
  - workflow commands in pairs (a list and an action with the same filters, the action taking several IDs, everything checked before anything changes): `issue attachments` and `attachment download`;
  - why the `content` URL is ignored, and the redirect decision from P1;
  - the token budget: dedicated commands for large responses, default limits with the `more:` hint, the byte budget on `api`. This replaces decision 13, "lists fetch all by default".
- [ ] Edit the "Consequences and known gaps" section, which lists attachment download as not implemented.
- [ ] Check the result with `outline`.

### Shipping

- [ ] Bump `VERSION` for the `.pkg` so the skill reaches Claude Code (then `plugin update` and a new session).

Commit: `Document the two layers, the token budget and the credential source`
