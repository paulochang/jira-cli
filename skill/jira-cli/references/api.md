# Generic REST layer: `jira api`

Purpose: reach any Jira REST endpoint that no wrapped command covers. `api post`, `api put` and `api delete` are writes listed in SKILL.md.

The rules in SKILL.md apply, in particular "Write commands: ask first".

| Command | Purpose |
|---|---|
| `jira api get PATH [--paginate] [--limit N] [--max-bytes N]` | GET any REST path that starts with `/rest/` (`/rest/api/2/...`, `/rest/agile/1.0/...`) for what no other command shows. Quote the PATH when it has a `?query`. Output is pruned JSON; `--raw` is Jira's body verbatim (with `--paginate` the pages are merged and re-encoded); `--json` is accepted and changes nothing. No URLs, `..`, `%2f` or `#` in the PATH. A list answers one page, with a `more:` line on stderr; `--paginate` merges the pages (`--limit` defaults to 100 items there, 0 for all, and needs `--paginate`). Output over `--max-bytes` (default 64 KB, 0 for all) is not printed: the command exits 1 with an outline of the top-level keys, so narrow it with `?fields=a,b` |
| `jira api search TERMS... [--method M] [--limit N]` | Find a REST endpoint when no command covers it. Every term must match the path, summary, operationId or a tag of an operation in the index embedded from Atlassian's OpenAPI specs (Jira platform and Jira Software). One tab-separated line per endpoint: method, path, summary; `--limit` defaults to 20 (0 for all). Offline: it sends no request. Exits 1 when nothing matches |
| `jira api describe METHOD PATH` | Show the summary, the parameters (in, name, required, type) and the body properties of one endpoint, the version and date of the spec it came from, and the `jira` command that wraps it, if any (use that command rather than the raw endpoint). PATH may be a template (`{issueIdOrKey}`) or concrete (`ACM-1`). Offline. The index only helps to find endpoints: `jira api get` sends any `/rest/` path, listed or not. For an endpoint you do not know, run `api search`, then `api describe`, then `api get` |

`api post|put|delete` are writes (SKILL.md); they have no confirmation flag, `--dry-run` is the preview. Their `--dry-run` is text (`would METHOD PATH (N bytes)`, then the body on one line); with `--json` it is one line `{"dryRun":true,"method","path","body"}`. An empty answer prints `{"method":"DELETE","path":"/rest/api/2/...","ok":true}`; otherwise the response is pruned JSON, or verbatim with `--raw`.
