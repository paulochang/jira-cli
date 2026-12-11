# Feature request: attachment download, a read-only `api` command and the credential source in auth errors, 2026-12-11

Status: done (released in 0.4.0).

Goal: let an agent read a whole ticket through `jira` alone (description, comments, attachments and anything the CLI doesn't wrap yet) without ever handling the token or calling REST itself.

It comes from one session on ACM-10013 (an AEM page report) in which Claude Code wrote an ADR from the ticket:

- The PO's decision on the two export formats was in a comment. `issue view` shows comments only with `--fields comment`, and the default view gives no sign that there are any. The agent found the comment through `--raw | jq`.
- The ticket's main input was an attached `Sample+Report.csv`, an export of the current PROD report that the new one must match. `jira` can upload an attachment (`issue attach`) but not download one, so the only route was to take the token out of the keychain, which an agent must not do. The comparison stayed undone.
- The agent ran `jira` under a secrets wrapper that injected an old `JIRA_TOKEN`. The non-empty env var replaced the keychain login (as `internal/config` intends), and the result was `HTTP 401: unauthorized (check token/credentials)`, with no sign of which credential had been used. Running `jira` bare worked.

"Verified" below means seen live on example.atlassian.net on 2026-12-11 with read commands only. "From the docs" means taken from Atlassian's REST v2 documentation and not called yet.

## Proposed commands

All of them are reads, safe to run freely.

### Attachments

```
jira issue attachments KEY                                  # ID, FILENAME, MIME, SIZE, CREATED, AUTHOR
jira issue attachment get KEY ID|FILENAME [-o PATH|DIR/|-] [--force]
```

- `get` takes the ID or the exact file name. If two attachments share a name, it is an error listing their IDs.
- `-o` defaults to `./<filename>`. A trailing `/` means a directory. `-` writes to stdout, which lets an agent pipe a CSV into `head` or `csvlook`.
- Prints one line, `saved Sample+Report.csv (84992 bytes) to ./Sample+Report.csv`. With `--json`, prints `{"id","filename","size","mimeType","path"}`.
- `issue view --fields attachment` adds the ID to each line, e.g. `90001 Sample+Report.csv (83.0KB)`, so `get` can use what `view` shows.

### Comments and attachments in the default view

The default view doesn't need the bodies, only a hint that they exist. Add one line after the fields when either is present:

```
Comments: 1, Attachments: 1 (--fields comment,attachment to show them)
```

That costs two more fields in the default `GetIssueFields` call (`comment` is a `{total,...}` envelope, so only `total` and the attachment count are needed for the line).

### `jira api` (read-only passthrough)

```
jira api /rest/api/2/issue/ACM-10013/remotelink
jira api /rest/api/2/issue/ACM-10013/changelog --paginate
jira api /rest/agile/1.0/board/42/sprint
```

- GET only. There is no `--method`. Writes keep going through the wrapped commands and their "ask first" rule.
- Uses the client's settled route (site or gateway) and credentials, so callers never see the token.
- Prints the response body unpruned, the same as `--raw`. `--paginate` reuses `paged` and merges the `values`/`issues` arrays (`isLast` and `total` envelopes).
- Covers what the CLI doesn't wrap: remote links, changelog, watchers, worklog details, fields and agile endpoints.

### Credential source in auth errors and in `check`

- On a Jira 401 or 403, append where the token came from: `(token from JIRA_TOKEN in the environment, which overrides the keychain login)`, `(token from the keychain, saved by jira login)` or `(token from the config file)`. The same goes for Tempo with `TEMPO_TOKEN`.
- `check` prints a `source` per credential (env / keychain / file), and warns when an env value hides a saved login for the same site.
- No values, lengths or prefixes are printed, only the source.

## Guards

- **`get` never follows the attachment's `content` URL.** It builds `GET /rest/api/2/attachment/content/{id}` against the configured base, so the token only ever goes to the host the user set up. This matches how `tempoPages` ignores `metadata.next`.
- **Redirects.** From the docs: `attachment/content/{id}` answers with a redirect to Atlassian's media service unless `redirect=false` is passed, in which case it returns the bytes itself. Send `redirect=false`. If a 3xx arrives anyway, keep today's behaviour (an error naming `Location`) rather than replaying the Basic auth header to another host.
- **Downloads are not JSON.** They need their own path in `client` beside `Upload`: they stream to the destination, have no total timeout (the shared `ResponseHeaderTimeout` still applies), and skip the "2xx body that isn't JSON is an error" rule for that one call only.
- **File safety.** Take the base name of the server's file name, reject `.`, `..` and names with `/` or NUL, and never overwrite without `--force`. Write to a temp file in the same directory, then rename, so a failed download leaves nothing half-written. Check the byte count against the attachment's `size`.
- **Binary to a terminal.** Refuse `-o -` for a non-text MIME type when stdout is a TTY, unless `--force`.
- **`api` paths.** Accept only paths that start with `/rest/`. Reject absolute URLs, `..` segments and a query string that repeats the path. Non-2xx responses go through `send`, so they keep the existing error parsing and hints.

## Facts found on 2026-12-11

- Verified: `jira issue view ACM-10013 --fields attachment,comment` prints `Sample+Report.csv (83.0KB)` with no ID, and prints the comment with author, date and the wiki body.
- Verified: `--raw` gives the attachment as `id 90001`, `filename Sample+Report.csv`, `mimeType text/csv`, `size 84992`, `content https://example.atlassian.net/rest/api/2/attachment/content/90001`. That `content` URL is on the site host, even though `docs/cloud-probe-2026-12-09.md` says the `self` URLs are on the gateway host. One more reason for `get` to build its own URL.
- Verified: with a stale `JIRA_TOKEN` in the environment, `jira issue view` fails with `HTTP 401: unauthorized (check token/credentials)`, and bare `jira` with the keychain login succeeds.
- Verified: `GET https://example.atlassian.net/rest/api/2/attachment/content/90001?redirect=false` with Basic auth (email + classic API token) returns `200`, `Content-Type: text/csv;charset=UTF-8`, 84992 bytes (equal to `size`) and no redirect.
- To probe before building: the same call without `redirect=false` (expected: a redirect to the media service), `GET /rest/api/2/attachment/{id}` (metadata), and the gateway route (`api.atlassian.com/ex/jira/<cloudId>`) for `content`.

## Testing

- Offline, as now: a fake server serving `attachment/content/{id}` with `redirect=false` → 200 bytes, without it → 303 to another host (must error and must not send Authorization there), plus a 404.
- File-name cases: duplicate names, `../x`, an existing file with and without `--force`, a short body (size mismatch), and `-o -`.
- `api`: GET only, paths outside `/rest/` and absolute URLs rejected, `--paginate` over both envelope shapes.
- Credential source: an env token over a keychain login is named in the 401 text, and `check --json` gets the new `source` field. `macos/JiraSetup.swift` decodes `check --json`, so change both together.
- Add the probe responses to `testdata/cloud/`, sanitized.
- Update `skill/jira-cli/SKILL.md` and the drift tests between code, help and skill.

## Out of scope

- Deleting or replacing attachments, and writes through `api`.
- Converting wiki markup to Markdown (`{panel}`, `{{code}}`, `[text|url]`). It would help agents, but it is a separate request.
- Downloading every attachment of an issue at once. `attachments --json` plus a loop over `get` covers that.
