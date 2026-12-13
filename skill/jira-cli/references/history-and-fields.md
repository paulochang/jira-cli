# History and fields: changelog, createmeta, field definitions

Purpose: see who changed what, and find field IDs and values for `issue create` and `--fields`.

The rules in SKILL.md apply, in particular "Write commands: ask first".

| Command | Purpose |
|---|---|
| `jira issue changelog KEY [--field F]... [--limit N] [--since D]` | Field changes of an issue, one line per changed item: `2026-12-10 Ana Lima: status In Progress → In Review`. The newest 20 entries (`--limit N` for more, `0` = all), printed oldest to newest, with the `more: showing 20 of 57` line on stderr when cut off. `--field` keeps only changes of that field, by name or id (repeatable; filtered client-side; when cut off, the `more:` line still appears but says `more: showing N, more exist` without the total); `--since YYYY-MM-DD` keeps entries from that day on, in your Jira time zone. The text view cuts values to 80 characters (ending in `…`, with one `note: N values cut` on stderr); `--json` and `--raw` have them whole. `--json` is `[{created, author, authorId, items:[{field, from, to, fromId, toId}]}]` (`from`/`to` the display strings, `fromId`/`toId` the ids such as account IDs); `--raw` is the entries as Jira sent them |
| `jira issue fields --project P [--type T] [--required]` | Createmeta: without `--type` lists creatable issue types; with it lists the fields (FIELD, NAME, REQ, TYPE, ALLOWED values). Run before `issue create` on an unfamiliar project |
| `jira field list [--search S] [--custom] [--limit N]` | Field definitions (`ID`, `NAME`, `TYPE`: `schema.type` plus the custom field type in parentheses), sorted by name, default `--limit 20` (`0` = all). `--search` (case-insensitive substring of the ID or the name) and `--custom` narrow it; use it to find a `customfield_NNNNN` ID for `issue create --field` or `issue list --fields`. `--json` gives `id`, `name`, `custom`, `schema`. A partial ID (`10010`) only matches when it is also in the name; give the whole ID (`customfield_10010`) to find a field by ID |

## `issue create --field ID=VALUE`

`jira issue create` `--field ID=VALUE` sets extra/custom fields. VALUE is parsed as JSON when valid, e.g. `customfield_10010='{"value":"X"}'`, `customfield_5='"42"'` to force a string (unquoted `customfield_5="42"` reaches the CLI as `42` and becomes a number); otherwise a plain string.
