# jira

`jira` is a small program you run in the Terminal to work with your company's Jira Cloud and its Tempo timesheets. A program like this is called a command-line tool, or CLI: you type a command, press Enter, and it prints the answer as text.

People can use it directly. Claude Code can use it too, through a skill called `jira-cli` that comes with the installer. The default output is kept short (plain tables and `key: value` lines, with Jira's extra fields left out) so it is quick to read and cheap for Claude to process.

It talks to Jira Cloud (REST API v2) and Tempo Cloud (API v4). Jira Server is no longer supported.

## What you can do with it

Look at one issue:

```
jira issue view ACM-1234
```

Search with JQL, which is Jira's query language (the same text you type into Jira's advanced search):

```
jira issue list --jql "assignee = currentUser() AND resolution = Unresolved ORDER BY updated DESC" --limit 20
```

Show only the fields you care about:

```
jira issue view ACM-1234 --fields summary,status,fixVersions
```

List an issue's attachments, then download some or all of them (the download plans and checks everything first, and `--dry-run` shows the plan):

```
jira issue attachments ACM-1234 --name '*.csv'
jira attachment download --issue ACM-1234 --name '*.csv' --dir ./files
jira attachment download 90001 90002
```

Read an issue's comments (newest 20; `--body` would post one, which is a change):

```
jira issue comment ACM-1234
```

Show what changed on an issue (newest 20 entries, or filter by field and date):

```
jira issue changelog ACM-1234 --field status --since 2026-12-01
```

Find a board and list its active sprints:

```
jira board list --project ACM
jira sprint list --board 123 --state active
```

Find a field ID (for example a custom field):

```
jira field list --search "story points"
jira field list --custom --limit 0
```

Check your Tempo hours. Tempo is the timesheet app inside Jira.

```
jira tempo list          # your logged time entries (worklogs) this week
jira tempo day           # per day: required, logged and remaining hours
jira tempo period        # the approval period (the stretch of time your timesheet is approved for) you are in, and its status
```

The program works in two layers. The commands above are hand-written and print short output; use them when one exists. For anything else there is a generic layer: find an endpoint in the built-in index (`api search`, `api describe`), then call it (`api get`, or `api post`/`put`/`delete` for changes).

Read any other Jira endpoint (a GET only) with `jira api get`. The path starts with `/rest/`. The output is pruned JSON; it stops with an outline instead of printing more than 64 KB, and `--paginate` merges the pages of a list:

```
jira api get /rest/api/2/issue/ACM-1234/remotelink
jira api get "/rest/api/2/issue/ACM-1234/comment?maxResults=5"
jira api get /rest/api/2/field --max-bytes 0
```

To find an endpoint, search the index of Atlassian's OpenAPI specs built into the program (no network needed), then look at its parameters:

```
jira api search remote link
jira api describe GET /rest/api/2/issue/ACM-1234/remotelink
```

`jira api post PATH`, `jira api put PATH` and `jira api delete PATH` change data. Put `--dry-run` on them to see the request (`would METHOD PATH (N bytes)` and the body, or one JSON line with `--json`) without sending anything; the body comes from `--input FILE` or `--input -`. To let Claude Code read freely but ask before any write, allow only the read subcommands in `.claude/settings.json` and never `Bash(jira api:*)`:

```
{ "permissions": { "allow": ["Bash(jira api get:*)", "Bash(jira api search:*)", "Bash(jira api describe:*)"] } }
```

`jira help` lists every command, and `jira <command> -h` (or `jira help <command>`) lists the flags of one command. Add `--json` to any command when a program needs exact values instead of a table.

## Safety

Reading is always safe. Commands that change something are `issue create`, `issue comment --body`, `issue transition --to`, `issue assign`, `issue attach` and the three `tempo` writes, all with `--apply`, plus `api post`, `api put`, `api delete` and `login`. Run them only when you mean to. The Claude skill follows the same rule: it asks before it writes.

`attachment download` changes nothing in Jira. It writes files to disk atomically and never over an existing file without `--force`.

The Jira issue writes and the Tempo write commands are dry runs by default. A dry run is a rehearsal: the tool reads what it needs, shows what it would do, and sends nothing. Nothing is written until you add `--apply`:

```
jira tempo log --issue ACM-1234 --date 2026-12-10 --hours 4 --comment "Code review"
jira tempo log --issue ACM-1234 --date 2026-12-10 --hours 4 --comment "Code review" --apply
```

The Jira writes work the same way: `jira issue transition ACM-1234 --to Done` prints `would transition ACM-1234: ...` and says `dry run: add --apply to write` on stderr, and `--apply` does it. The Tempo dry runs say the same on stderr. A write that would change nothing (the issue is already Done, the worklogs are already logged, a worklog is already deleted) prints `nothing to do: ...` on stderr and exits 0. An empty list prints nothing on stdout and `no results` on stderr. `jira issue view` takes several keys and `jira tempo delete` several worklog IDs; a failure on one is reported as `error: KEY: message` and the rest still run.

Check the first output before you run the second. The tool warns, and doesn't refuse, when a day goes over its required hours or falls on a non-working day. It still skips entries that are already logged and asks for `--force` before writing into a period that is no longer open (the dry run only warns about that).

None of the Jira or Tempo write commands has been run against the live site yet. The tests use fake servers, so the first real write may fail in ways the tests did not catch. Run the dry run first and tell the maintainer if something looks wrong.

## Getting started

### For colleagues (macOS)

Download the installer, `jira-VERSION.dmg`, from the latest release on the [GitHub Releases page](https://github.com/paulochang/jira-cli/releases/latest). Each release lists what changed, the same text as its section in `CHANGELOG.md`. The `.dmg` is signed and notarized by Apple, so macOS opens it without a warning. Open it and run the `.pkg` inside. It installs three things: the `jira` command, an app called Jira Setup in Applications, and the Claude Code plugin files. Jira Setup opens by itself when the installer finishes.

Jira Setup needs macOS 15 or later; you can open it again from Applications at any time. It asks for four things.

- The URL of your Jira Cloud site, starting with `https://` (for example `https://your-site.atlassian.net`). It is filled in when a login is already saved or the installer came with a default site.
- Your Atlassian email.
- A Jira API token. An API token is a long password made for programs. You create it on Atlassian's account page, and the app links to it.
- Optionally, a Tempo API token, which you need for the `tempo` commands. You create it in Tempo's settings under API Integration.

Jira Setup checks the tokens before it saves them and keeps them in your macOS keychain (macOS's built-in password store). It also has a Claude Code section where you can install or update the `jira-cli` plugin. Start a new Claude Code session afterwards. Then open Terminal (Applications > Utilities > Terminal) and try `jira me`, or `jira check` to see what your login can do (it only reads; it exits 1 when something you configured fails). It also says where each credential comes from (environment, keychain or config file), and a 401 or 403 error ends with the same note, which helps when an environment variable hides your saved login.

Never paste a token into a chat. Jira Setup is the place for it.

### Updating

`jira version` prints the version you have. To update, download the newer `.dmg` from the [Releases page](https://github.com/paulochang/jira-cli/releases) and run its `.pkg`; your saved login stays. Then click Update in Jira Setup's Claude Code section (it shows only when the installed plugin is not the one in this installer) and start a new Claude Code session, since Claude Code keeps its own copy of the skill and loads the new one only after that.

Coming from 0.5.0 or older (installers shared before the GitHub releases): the plugin's marketplace was renamed in 0.5.1. Jira Setup 0.5.3 and later notices the old one, says it will replace it, and removes it (with its plugin) when you click Update. If that fails, remove it yourself: `claude plugin marketplace list` shows the old name next to `/usr/local/share/jira-cli/claude-plugin`, and `claude plugin marketplace remove OLD-NAME` removes it and its plugin; then click Install in Jira Setup.

### For developers

You need Go (the version in `go.mod`). The code uses only Go's standard library. From the repository root:

```
go build ./...             # compile
go vet ./... && gofmt -l . # lint; gofmt should print nothing
go test ./...              # all tests, fully offline
go run ./cmd/jira me       # try your change without installing it
```

Install `jira` only from the `.pkg` (see above), not with `go install`: a copy in `~/go/bin` usually comes first on `PATH` and hides the installed one.

The tests never contact a real Jira. They use local fake servers, and any new test should do the same.

To run against the real site, set the environment variables `JIRA_URL`, `JIRA_EMAIL` and `JIRA_TOKEN` (and `TEMPO_TOKEN` for Tempo), for example `export JIRA_URL=https://your-site.atlassian.net`, or run `jira login` once. The tool never reads a `.env` file itself.

Building the installer needs Xcode's `swiftc`. Running `scripts/package-macos.sh` (it reads the version from the `VERSION` file) produces the `.pkg` and `.dmg` in `dist/`. Site, IDs and names are environment settings with neutral defaults: `JIRA_SITE_URL` (an https site, default empty; Jira Setup's prefilled site and the installer text), `PKG_ID` (default `io.github.paulochang.jira-cli`), `PLUGIN_MARKETPLACE` (default `jira-cli-marketplace`; the plugin id is `jira-cli@` plus it) and `PLUGIN_OWNER` (default `jira-cli`; owner and author in the plugin manifests). The script stamps them into the app's Info.plist (`JiraDefaultSiteURL`, `JiraPluginID`). Claude Code picks up a changed skill only when the version number is higher, so raise `VERSION` (and add an entry to `CHANGELOG.md`) whenever a file under `skill/jira-cli/` (`SKILL.md` or `references/`) changes. The release PR sets the date in the `CHANGELOG.md` heading (`## X.Y.Z (YYYY-MM-DD)`). After it is merged, run `scripts/release.sh --dry-run` and then `scripts/release.sh` on `main` (with `TEAM_ID` and `NOTARY_PROFILE` to sign and notarize): it checks `VERSION`, `CHANGELOG.md` and the tags, tags `vX.Y.Z` and builds the installer, but never pushes or publishes. Push the tag (`git push origin vX.Y.Z`) and publish a GitHub release with only the new `dist/jira-X.Y.Z.dmg`, with the `CHANGELOG.md` section as its notes; the script prints the `gh release create` command for that.

## How the code is laid out

- `cmd/jira` has the commands and everything printed to the screen, one file per command group.
- `internal/client` is the only code that makes HTTP requests. It keeps the Jira and Tempo credentials apart so neither token can reach the other service.
- `internal/apispec` holds the embedded index of Atlassian's OpenAPI specs behind `api search` and `api describe`.
- `internal/config` loads settings from the config file and environment variables, and stores tokens in the macOS keychain.
- `macos` has the Jira Setup app (a single SwiftUI file), its icon (`AppIcon.svg`, built into `AppIcon.icns`) and the installer's `postinstall` script.
- `skill/jira-cli` is the source of the Claude skill: `SKILL.md` plus `references/` with the detail it loads on demand.
- `scripts` has the packaging script (`package-macos.sh`), the release script (`release.sh`), the icon build (`make-icon.sh`), the API index refresh (`update-apispec.sh`) and the tests of the release and postinstall scripts.
- `testdata/cloud` holds sanitised Jira and Tempo responses used by the tests.

`CLAUDE.md` describes the design and the conventions in detail, and `docs/` has the plans, the probe notes and archived design records (marked Historical).
