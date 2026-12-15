# Changelog

## 0.5.3 (2026-12-15)

- Jira Setup replaces the plugin of an installer from 0.5.0 or older by itself. That installer registered the same plugin directory under the old marketplace name, so `claude plugin marketplace add` kept the old name and installing the plugin failed with `not found in marketplace`. Jira Setup now finds a marketplace registered for its directory under another name, says it will replace it, and on Update removes it (which also uninstalls its plugin) before installing. The manual `claude plugin uninstall` and `claude plugin marketplace remove` from 0.5.1 are no longer needed.

## 0.5.2 (2026-12-14)

- Installing over a Jira Setup with the old bundle id (`biz.netcentric.jira-cli.setup`) no longer leaves the old app in place: macOS Installer put the new one in `/Applications/Jira Setup.localized/`, and the old app, which looks for the old plugin marketplace, was the one that opened. The installer now moves the new app into place and removes those folders.
- The skill's `description` is quoted in the frontmatter. Unquoted, its `Tempo Cloud: ` made the YAML invalid (`mapping values are not allowed in this context`).

## 0.5.1 (2026-12-14)

- Jira Setup has its own app icon: a terminal window with a blue J (`macos/AppIcon.svg`, built into `macos/AppIcon.icns` by `scripts/make-icon.sh`).
- Jira Setup asks for the Jira site URL (https), prefilled from the saved login or from the build's default site. The package's site, IDs and names are build settings of `scripts/package-macos.sh` (`JIRA_SITE_URL`, `PKG_ID`, `PLUGIN_MARKETPLACE`, `PLUGIN_OWNER`), with neutral defaults. The plugin's marketplace was renamed to jira-cli-marketplace: remove the old jira-cli plugin once with `claude plugin uninstall` and its marketplace with `claude plugin marketplace remove`, then install it from Jira Setup.
- Jira Setup's window opens at 560×760 and can be made larger, so the new site field and the plugin section fit without scrolling.

## 0.5.0 (2026-12-13)

- `scripts/release.sh` tags with `--cleanup=verbatim`, so the `## X.Y.Z (date)` heading survives in the tag message.
- Breaking (small): an explicitly empty or blank `--user` on `tempo list`, `day`, `period` and `accounts` is now a usage error (exit 2, nothing sent) instead of meaning you; leave the flag out for yourself.
- Skill: how to list a sprint's issues, the dry-run rule without the "if in doubt" ambiguity, `tempo day`'s default range, the `issue changelog` `more:` line, exact user matching for `issue assign`, the default account of `tempo log`, `attachment download --dir` must exist, and `statusCategory != Done` for "not done".
- Breaking: `issue create`, `issue comment --body`, `issue transition --to`, `issue assign` and `issue attach` are now dry runs and need `--apply` to write, like the Tempo writes. A dry run does the reads and checks, prints `would ...` (or `"dryRun":true` with `--json`) and says `dry run: add --apply to write` on stderr.
- Breaking: a flag value that starts with `-` needs the `=` form, e.g. `--assignee=-1` or `--body=-x`; `--body --json` and `--assignee -1` are usage errors (exit 2, nothing sent). A lone `-` (stdin or stdout) is still a value.
- Breaking: `login --token` and `--tempo-token` are gone, so a token never shows in the process list. Use `--token-stdin` or `--tempo-token-stdin`, or the prompt.
- `jira check` prints its full report, then exits 1 when something configured fails (the board/sprint row with a scope or server error, a Tempo token that is set but rejected; a plain 403 "no board access" is only a "no"). Its two `note:` lines now go to stderr. Jira Setup still reads the report on exit 1.
- `issue assign --user ""` is an error that points at `--unassign`; `issue create` rejects an explicit empty `--assignee`, `--description` or `--label` instead of ignoring it.
- Skill: the write rules describe the dry-run flow and `check`'s exit code.
- `jira <command> -h` now starts with the command's usage line (positionals included), lists one line per flag with `--long` names and no doubled `(default N)`, and says what the command prints: the table `Columns:`, the `JSON fields:` and the `more:` hint of capped lists.
- A stray positional is reported as `unexpected argument X` (not `--jql is required`), and an unknown subcommand lists the valid ones.
- Usage errors point at the command's own help (`run 'jira issue list -h' for usage`); the root usage shows the defaults of `--limit` and `--max-bytes`.
- Requested help (`-h`, `--help`, `jira help`) is printed on stdout with exit 0; help after a usage error stays on stderr with exit 2. `jira help <command>` shows the same help as `jira <command> -h`.
- Skill: describes the new error hints and `-h` output.
- Breaking: an empty list prints nothing on stdout and `no results` on stderr (exit 0), also for the text of `issue comment`, `issue changelog` and `issue attachments`; before, a table printed only its header line. `--json` still prints `[]`.
- Breaking: `tempo log` with everything already logged prints `nothing to do: N already logged` on stderr (was `nothing to log: ...` on stdout; with `--apply --json`, `{"nothingToDo":true,"reason":...}` replaces `{"created":[]}`; the dry run keeps its plan JSON and says `nothing to do: N already logged` on stderr instead of the dry-run hint). New `nothing to do: ...` (stderr, no write, exit 0, the same JSON) for `issue transition --to X` when the issue is already in status X, `tempo edit` that would set the values it already has, and `tempo delete` of a worklog that is already gone.
- Breaking: the `tempo log`, `tempo edit` and `tempo delete` dry runs end with `dry run: add --apply to write` on stderr, and the `account allocation is checked by Tempo at create time` line of `tempo log` moved from stdout to stderr as a `note:`. The `saved NAME (SIZE) to stdout` line of `attachment download -o -` is a `note:` too. The `tempo delete` dry run prints `would delete worklog ID: ...` instead of `key: value` lines; its `--json` form gains `"dryRun":true`.
- `issue view` takes one or more keys and `tempo delete` one or more IDs. A failure on one prints `error: ID: message` on stderr, the rest still run, and the exit code is 1 at the end. Several issues print blocks separated by a blank line, and `--json` an array (one key keeps the plain object).
- Breaking: status lines use the standard labels on stderr. The `tempo accounts` line is `more: N non-OPEN accounts, --all`; the `issue attachments` last line is `note: N files, SIZE; download with ...` (was `total: ...`); the `issue view` line `comments: N, attachments: M (...)` moved from stdout to stderr as a `note:`.
- Page sizes are 50 for the createmeta requests and the Tempo lists (were 100 and 1000).
- Breaking: values cut to 80 characters in `tempo list` and `issue changelog` now end with `…` inside the 80 (the Tempo comment ended with `...` after 80, the changelog value had `…` after 80), and one `note: N values cut to 80 chars; --json shows them whole` goes to stderr.
- Errors: a 404 on an issue key says `issue KEY not found; find it with jira issue list --jql ...` (Jira's own message follows), `tempo edit` of an unknown worklog says `worklog ID not found; list them with jira tempo list`. Lists of failures (the plan errors of `tempo log`, the problems of `attachment download`) show five lines, then `+N more`.
- `api post|put|delete --dry-run` prints text (`would METHOD PATH (N bytes)` and the body on one line, with `dry run: drop --dry-run to send` on stderr) instead of the indented body, and `{"dryRun":true,"method","path","body"}` with `--json`.
- Skill: shorter (SKILL.md under 10 KB, description under 350 bytes), with one rule for the output modes and one list entry for the Tempo writes; the repeated dry-run text and the credential explanations the CLI's errors already give are gone. The packaging script stamps `metadata.version` into the shipped SKILL.md only, drops `.DS_Store` files and refuses a skill whose relative links do not resolve.
- `-h` or `--help` anywhere on the command line now shows that command's help, even after an unknown flag (`jira issue list --bogus -h` used to fail with exit 2).
- `scripts/release.sh` checks that the packaging script exists and is executable before it tags, instead of failing after the tag exists.
- Upgrading from 0.4.1: the Jira writes (`issue create`, `comment --body`, `transition --to`, `assign`, `attach`) are now dry runs until `--apply`, `login --token` is gone (use `--token-stdin`), and several hint lines moved from stdout to stderr; scripts that use them need updating (see the Breaking items). Press Update in the Claude Code section of Jira Setup, then start a new Claude Code session.

## 0.4.1 (2026-12-11)

- Skill: `login` keeps a token in the config file when the keychain fails or the machine isn't a Mac. `attachment download` writes local files (never over an existing one without `--force`) and changes nothing in Jira.
- Skill: the Tempo dry-run warnings list is complete (half-hour rounding, empty comment, today or future dates, backfill, an account not on the issue, billable above hours).
- Skill: `api get --raw --paginate` re-encodes the merged pages, and `issue changelog --json` has values whole.

## 0.4.0 (2026-12-11)

- `jira api get`, `post`, `put` and `delete` send any Jira REST request, `jira api search` finds an endpoint and `jira api describe` shows its parameters. `post`, `put` and `delete` take a JSON body from `--input FILE` or `-`, and `--dry-run` shows the request without sending it.
- `jira issue attachments KEY` lists an issue's files and `jira attachment download` saves them, by ID or with `--issue KEY`.
- `jira attachment download` stops at a redirect and names the target. Add `--follow-redirects` to follow it.
- `jira issue changelog KEY` shows an issue's history, with `--field`, `--since` and `--limit`.
- `jira field list` lists field definitions, with `--search`, `--custom` and `--limit`.
- `jira issue comment KEY` without `--body` lists the newest 20 comments. An empty `--body ""` or `--to ""` is now an error.
- `jira issue view` shows how many comments and attachments an issue has.
- `project list`, `board list` and `sprint list` now show the first 50 rows. A line on stderr tells you when more exist.
- 401 and 403 errors say where the rejected credential came from (environment, keychain, config file, flag or stdin), and `jira check` shows the same. Neither shows the token.
- Tempo no longer refuses what Tempo itself would accept. Hours over the day's requirement, a non-working day, a closed account and a date without a schedule are warnings in the dry run. `tempo accounts --all` also lists accounts that are not open.
- `tempo --user` also finds inactive users when no active one matches.
- The Claude Code skill is split into a short main file and reference files, and covers the new commands.
- Upgrading from 0.3.1: scripts that need every project, board or sprint must add `--limit 0`. Press Update in the Claude Code section of Jira Setup, then start a new Claude Code session.

## 0.3.1 (2026-12-10)

- `jira issue -h`, `jira tempo -h`, `jira project -h`, `jira board -h` and `jira sprint -h` now list the subcommands of that group.
- The help text and the Claude Code skill were checked against the code and corrected. Among the corrections: a Tempo batch with `--apply` that fails partway keeps the entries already written, and running the same plan again finishes it; `tempo edit` needs at least one of `--hours`, `--comment` or `--account`; `--assignee -1` and `assign --user -1` pick the project's automatic assignee.
- Upgrading from 0.3.0: press Update in the Claude Code section of Jira Setup, then start a new Claude Code session.

## 0.3.0 (2026-12-09)

- Works with Jira Cloud (example.atlassian.net) and Tempo Cloud. The old Jira Server is no longer supported.
- You sign in with your Atlassian email and an Atlassian API token. Tempo uses its own Tempo API token, and Jira Setup has a field for each.
- Scoped API tokens work too: the tool finds Atlassian's API gateway by itself.
- People are shown by their display name. `--assignee`, `assign --user` and `tempo --user` accept `me`, an email, a name or an account ID. Commands that change something need an exact match.
- Mentions in descriptions and comments show as @Display Name.
- `jira check` also reports whether you can read boards and sprints, and whether your Tempo token works.
- Upgrading from 0.2.x: enter your email and an Atlassian API token in Jira Setup again, since the Jira Server token doesn't work on Cloud. Then press Update in the Claude Code section.
- Known limitation: commands that change Jira or Tempo haven't been tried on the Cloud site yet. Run the Tempo dry run first (it is what you get without `--apply`) and report anything that looks wrong.

## 0.2.1 (2026-11-12)

- `jira help` now points to `jira <command> -h` for each command's flags, and the help text matches the Claude Code skill.
- `tempo accounts` accepts `--user`, and its "last used" account looks back over the past 365 days.
- The instructions now say that a new plugin version takes effect only after Update in Jira Setup and a new Claude Code session.

## 0.2.0 (2026-11-02)

- The installer ships the `jira-cli` skill as a Claude Code plugin, and Jira Setup can install or update it.

## 0.1.0 (2026-11-02)

- First macOS installer, for Jira Server and Tempo Server: the `jira` command and the Jira Setup app.
- Jira Setup saves your login in the macOS keychain and runs `jira check` to show what you can access.
- Commands for issues (list, view, fields, create, comment, transition, assign, attach), projects, boards, sprints and Tempo (list, day, period, accounts, log, edit, delete).
