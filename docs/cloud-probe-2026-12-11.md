# Cloud probe addendum (2026-12-11, read-only)

Probes for the attachments and `jira api` work (`docs/tasks-attachments-api.md`, P0 and P1). All reads, run with the saved `jira login` (keychain token), through `jira api get … --raw`.

## P0

- **P0.3 route:** this machine uses the **site** route (`https://<site>`), token from the keychain, email from the config file.
- **P0.1 comment envelope inside an issue GET** (`/issue/KEY?fields=comment,attachment`): `fields.comment` is `{comments, maxResults, self, startAt, total}`. On the probed issue `total` = `maxResults` = 1, so truncation of the embedded list could not be observed; the CLI takes the count from `total`, never `len(comments)`. Comment bodies are wiki strings (the probed one: 789 chars), so the default view drops them and keeps the count. Attachment objects carry `id, filename, author, created, size, mimeType, content, self` (no `thumbnail` for a CSV). Fixture: `testdata/cloud/issue_attach.json`.
- **P0.2 attachment metadata** (`/attachment/{id}`): `id, filename, author, created, size, mimeType, content, self, properties`. `size` is bytes (84992 for the probed CSV). `content` is `https://<site>/rest/api/2/attachment/content/{id}`, on the configured site host; the CLI still builds the content path from the configured base and ignores this URL. Fixture: `testdata/cloud/attachment_meta.json`.
- **P0.4 agile spec:** **yes**. Atlassian publishes `https://developer.atlassian.com/cloud/jira/software/swagger.v3.json` (OpenAPI 3.0.1, `info.version` 1001.0.0, title "Jira Software Cloud API", 78 paths of which 35 under `/rest/agile/1.0`, the rest `/rest/software/1.0`; several agile operations are deprecated with a 2027-01-30 end date). The platform spec `…/cloud/jira/platform/swagger.v3.json` is OpenAPI 3.0.1, 424 paths under `/rest/api/2`. No hand-written agile file is needed.
- **P0.5 changelog** (`/issue/KEY/changelog?maxResults=2`): envelope `{values, isLast, maxResults, startAt, total, self, nextPage}`; entries `{id, author, created, items[]}`, items `{field, fieldId, fieldtype, from, fromString, to, toString}`. The GET has only `startAt`/`maxResults`: **no server-side field filter** (the filterable `POST /changelog/bulkfetch` is a POST and not used), so `--field` filters client-side. The CLI never requests `nextPage`.
- **P0.5 field search** (`/field/search?maxResults=2`): works for this token, envelope `{values, isLast, maxResults, startAt, total}` (total 1369). Values carry `id, name, schema, description, typeDisplayName, …` but no top-level `custom` flag.

## P1: one live download, both routes

Read-only, after C5, into a scratch directory (deleted afterwards).

- `jira issue attachments ACM-10013`: one row (`text/csv`, 83.0KB) and the `total:` line on stderr.
- `jira attachment download 90001 -o -`: `GET /rest/api/2/attachment/content/90001?redirect=false` answers **200 with the bytes** on the site route; 84992 bytes, equal to the metadata `size`.
- `--issue ACM-10013 --name '*.csv' --dry-run` printed the plan and sent no content request; the same without `--dry-run` saved the file with mode 0644; a rerun without `--force` refused with `exists (use --force to overwrite)` and downloaded nothing.
- Gateway (`JIRA_API_URL=https://api.atlassian.com/ex/jira/<cloudId>`, Basic `email:token`): the same `redirect=false` request also answers **200 with the bytes** (84992, identical file). No 3xx on either route, so no redirect handling is needed: a 3xx stays an error naming the `Location` without its query.
