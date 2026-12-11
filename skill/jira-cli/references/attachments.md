# Attachments: list and download

Purpose: list an issue's attachments and download them.

The rules in SKILL.md apply, in particular "Write commands: ask first".

| Command | Purpose |
|---|---|
| `jira issue attachments KEY [--name GLOB]... [--type T]... [--limit N]` | Files attached to an issue, newest first: ID, FILENAME, MIME, SIZE, CREATED, AUTHOR. `--name` is a case-insensitive glob on the file name (`'*.csv'`), `--type` a MIME type (`text/csv`) or a prefix ending in `/` (`image/`); both repeat, and a file matching any is kept. Default `--limit 20` (0 = all), with the `more:` line on stderr; a last stderr line gives the count and total size. One request. `--json` leaves out the `content` and `thumbnail` URLs (never fetch those; use `attachment download`) |
| `jira attachment download ID... [--dir DIR \| -o\|--output FILE\|DIR\|-] [--force] [--dry-run] [--follow-redirects]` | Download attachments by ID (IDs are global; take them from `issue attachments` or `issue view --fields attachment`). Files are saved under their Jira name in `--dir` (default `.`, must exist). `-o` works with one ID: a file path, an existing directory, or `-` for stdout (not with `--json`; binary data to a terminal needs `--force`). Everything is planned before any byte: an existing file (without `--force`), an unsafe server file name (`/`, `\`, control characters, `..`) or an unknown ID lists every problem and downloads nothing. A failure mid-batch stops with exit 1 and names the IDs not downloaded; files already saved stay. `--dry-run` prints the plan (name, size, destination) and the total without downloading. `--json` is an array of `{id, filename, size, mimeType, path, renamed}` |
| `jira attachment download --issue KEY [--name GLOB]... [--type T]... [--dir DIR] [--force] [--dry-run] [--follow-redirects]` | Every attachment of the issue, or only those matching the same filters as `issue attachments` (one metadata request). A filter that matches nothing exits 1. Two files with the same name: the newest keeps it, the others are saved as `<id>-<name>` and the line says `renamed: duplicate name` |

List with `issue attachments KEY`, then `attachment download` (add `--dry-run` to see the plan first). Never fetch the `content` URLs yourself. `--name` and `--type` of `attachment download` need `--issue`. If Jira answers with a redirect, the download stops and names the target host. Rerun with `--follow-redirects` only if that host is expected (Atlassian's media service). Credentials are never sent to it.
