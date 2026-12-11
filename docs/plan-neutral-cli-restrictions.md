# Plan: remove the remaining CLI-only restrictions

Status: approved 2026-12-11, to be executed by a subagent end to end. It follows `docs/plan-neutral-tempo-hours.md`, which removed the Tempo day cap. Its changes are in the working tree, uncommitted. Build on them and don't revert them.

## Codebase index (read first)

The repo is indexed in codebase-memory-mcp as project `<index-project>`. Start with:

- `search_graph(project=..., name_pattern="^(Accounts|account|markClosed|IsClosedAccount|buildLogPlan|tempoEdit|tempoAccounts|requiredOn|planAll|checkRaise|resolveUser|SearchUsers|AssignableUsers|WriteBody)$")`
- `get_code_snippet` on each hit.
- `trace_path(function_name="Accounts", direction="inbound")` and `trace_path(function_name="IsClosedAccount", direction="inbound")`.

Go files can also be read and grepped directly. The index may be stale for files the previous plan changed, so read those files before editing them. Read `CLAUDE.md` first: the "Tempo" and "Testing patterns" sections apply.

## Goal

The CLI must not refuse what Jira or Tempo would accept. Where the CLI used to refuse, it now sends the request and warns, and if the API rejects it, the API's error is shown. The CLI may still choose its own **defaults** carefully, since those are values the user didn't type: it never picks a closed account by itself.

Line numbers below are hints taken before any edit. Find each place by its function name.

## Lean output (applies to every decision below)

Default output stays token-lean. Neutral means nothing is *refused*. It doesn't mean everything is *printed*. Where the default output leaves something out, print **one** short hint line to `stderr` that names the flag which shows it, following the existing pattern `showing the first N issues; more match (raise --limit, 0 = all)` in `cmd/jira/issue.go`. Print it in both table and `--json` mode, since stderr keeps the JSON clean. Keep every new warning to one line, with no explanations or advice beyond the flag or the consequence.


1. **Closed accounts are allowed when given explicitly, and shown.**
   - An explicit `--account` (or plan `account`) whose Tempo status isn't `OPEN` becomes a **warning**, not an error. This applies to `tempo log` (`buildLogPlan`, the `closedSeen` block around `tempolog.go:269`) and `tempo edit` (`tempoEdit`, `IsClosedAccount` around `tempoedit.go:147`).
     - Warning text: `account X is STATUS, not OPEN; Tempo may reject it at --apply`. If the status is unknown, use `not OPEN`. If the status isn't at hand, drop ` (STATUS)`.
     - Emit it once per account, as `closedSeen` does today. In `tempo log` it goes to `p.warnings`; in `tempo edit` it goes to `stderr` as `warning: …`, like the existing "not in the account list" warning next to it.
   - Defaults stay OPEN-only. A closed last-used account is still skipped in favour of the issue default, and a closed issue default is never selected. `selected` and the `allowed` list in `buildLogPlan` stay OPEN-only too, so the "not in the issue's account list" warning still fires for a closed account.
   - `client.Accounts` returns **every** linked account with its `Status` (the `Account.Status` field already exists), including a closed Forge-field own account. It no longer filters. Filtering moves to the callers:
     - `buildLogPlan` builds `allowed`/`selected` from the OPEN ones only.
     - `tempoEdit`'s membership check considers OPEN ones only.
     - `tempo accounts` lists them all.
     - Add a small helper only if it removes duplication.
   - `client.account` currently caches only OPEN accounts and returns `"OPEN"` from the cache. Cache every account with its real status (key by id; `Account` holds `Status`), so a cached closed account doesn't come back as OPEN. Keep `markClosed`/`IsClosedAccount`, since the last-used check needs them.
   - `a.Selected` must only ever be true for an OPEN account.
   - `tempo accounts KEY`:
     - **By default** it lists only OPEN accounts, with the same columns and JSON as today. If any accounts were left out, it prints the stderr hint `N non-OPEN accounts hidden (--all lists them)`.
     - **New flag `--all`** lists every account and adds a `STATUS` column after `NAME` (and `"status"` in the JSON). Rows are sorted OPEN first, then by key.
     - The `DEFAULT` column is `yes` only for an OPEN account. `LAST` stays as it is: a closed account can still have been last used.
     - `drift_test.go` requires the new flag in the `usage` line in `main.go`, in `-h`, and in the SKILL.md `` `jira tempo accounts …` `` span.
2. **A date with no schedule entry is no longer an error.**
   - `requiredOn` returns `(0, "", nil)` for a date missing from the schedule. Add a `missing bool` return if that's needed to word the warning.
   - `planDay` treats such a day like a non-working day: explicit hours get the warning `DATE: no schedule in Tempo`, used instead of the non-working warning for that day, and `fill` is an error: `DATE: no schedule in Tempo, give explicit hours instead of fill`.
   - Keep the schedule fetch ranges as they are.
3. **Inactive users are a fallback for reads.**
   - In `resolveUser`, writes (`scope.Write`) keep dropping inactive users, since Jira refuses them as assignees.
   - For reads, match against the active candidates first, exactly as today. Only if that gives **no** match, run the same matching again on all candidates, inactive included. So an active user always wins over an inactive namesake, and a deactivated user can still be found by name.
   - The candidate lists in errors may include inactive users. Mark them as `(inactive)` in `userRef.String()` output only if `userRef` can carry that without touching other callers. Otherwise skip the marking.
   - Update the doc comment above `resolveUser`.
   - Not verified: whether Cloud `GET /user/search` and `/user/assignable/search` return inactive users at all. Cloud user objects do carry `active:false` (`testdata/cloud/project_search_lead.json`), and the current filter was added in the Cloud rewrite, so keep this decision. Report whether any fixture returns an inactive user from a search.
4. **User search asks for 1000 results.** *Reverted 2026-12-11: the CLI keeps Jira's default page sizes (only a smaller one is allowed), so user search sends no `maxResults`; an accountId always resolves.*
   - `SearchUsers` and `AssignableUsers` send `maxResults=1000` (the documented maximum for both endpoints; not verified live), not Jira's default of 50.
   - Don't add paging.
   - Update `listUsers` only if needed. It already caps the printed list at 10.
5. **A missing account is no longer an error.**
   - In `buildLogPlan`, when no account can be derived and none was given, send the worklog **without** the account attribute. Tempo then accepts it or rejects it with its own error, if the attribute is mandatory there.
   - Replace the `no account for KEY, pass --account` error with the warning `KEY: no account, sent without one; Tempo may reject it at --apply`, once per issue.
   - The entry's account source (`e.src`) shows `none`. The dry-run table shows the account cell as `-(none)`, or whatever reads cleanly in `printDryRun`'s format `%s(%s)`. Pick something unambiguous and report it.
   - Check how the create body is built for `tempo log`, and make sure an empty account produces **no** attribute entry, not one with an empty value. `Worklog.WriteBody` already skips an empty account when the attribute is absent. Verify the `tempo log` path too.
   - The `--plan -` round trip must still work for such entries. The dry run's `--json` output feeds back in, so an empty or missing `account` must decode back to "derive again".

## Unchanged

Don't touch any of these:

- dry runs and `--apply`
- `--force` for non-OPEN approval periods and for someone else's worklog
- skipping duplicates and the `dup-in-plan` error
- one `fill` per day, and `day already full`
- the whole plan being validated before any write, for every check the CLI still makes. Decisions 1 and 5 knowingly give this up for closed and missing accounts: Tempo's rejection now comes during `--apply`. `--apply` stops at the first failure, so earlier entries are already written. Re-running after the fix is safe, because the written entries are skipped as duplicates.
- exact name match for writes
- the `issue list` default `--limit 50`
- all security rules (https, no redirects, tokens never cross hosts, never following Tempo `next`/`self`)
- comment truncation in tables

## Tests (offline, `httptest` fakes only)

Change existing tests to the new behaviour, keeping their intent, and add the new ones.

- **Closed account in `tempo log`** (`tempolog_test.go` around line 474, `account OLD is not OPEN in Tempo`): with `--apply`, the write is now sent and the output has the warning. Also assert that a closed last-used account is still not picked as the default.
- **Closed account in `tempo edit`** (`tempoedit_test.go` around line 327): `--account OLD --apply` now sends one PUT and warns on stderr.
- **No account** (`tempolog_test.go` around lines 256 and 482):
  - The entry now plans with the warning.
  - With `--apply`, the POST body has no account attribute. Assert on the recorded request body.
  - The dry run's `--json` fed back through `--plan -` gives the same request.
- **`tempo accounts`:** a fake with one OPEN and one closed linked account.
  - By default it gives only the OPEN row, with the old columns, plus the stderr hint `1 non-OPEN accounts hidden (--all lists them)`. Add the singular form only if it's trivial.
  - With `--all` it gives both rows, OPEN first, with `STATUS`. `DEFAULT` is `yes` only for the OPEN one. The JSON has `status`.
  - With no closed accounts there is no hint.
- **`client.Accounts`** (`internal/client/tempo_test.go`): it returns closed accounts with their status. A cached closed account keeps its status on a second lookup.
- **No schedule:** a `planDay`/`planAll` test for a date missing from the schedule covers explicit hours (warning) and `fill` (error). Also update `TestRequiredOn`.
- **Users** (`user_test.go`, which has the `user(id, name, email, active)` helper):
  - A read with only an inactive exact match resolves to it.
  - A read with an active and an inactive namesake resolves to the active one.
  - A write with only an inactive match is still `no user matches`, or `no exact match`, whichever the code gives today.
- **`maxResults`:** assert in `internal/client/client_test.go` that `/rest/api/2/user/search` and `/rest/api/2/user/assignable/search` send `maxResults=1000`.
- Grep the tests for `not OPEN`, `no account for`, `no schedule for`, `inactive` and the `tempo accounts` header `KEY\tNAME`, and update every hit.

## Docs

- `skill/jira-cli/SKILL.md`:
  - The `tempo accounts` row: OPEN accounts by default, and `--all` adds the non-OPEN ones with a STATUS column. They are never defaulted.
  - The "Hard errors" bullet: remove "no account".
  - The "Warnings" bullet: add a closed explicit account, no account found, and no schedule.
  - Line 85 ("Accounts that are not OPEN are never offered or defaulted; a closed `--account` is an error ..."): accounts that aren't OPEN are listed with their status but never defaulted, and an explicit closed `--account` is sent with a warning.
  - The `tempo edit` paragraph ("a closed `--account` is an error"): it's now a warning.
  - The user-flag text: reads fall back to inactive users.
  - Next to the warnings, say that a closed or missing account warning can make `--apply` stop partway if Tempo rejects the write, and that re-running after fixing the cause skips what was already written.
  - Keep the skill generic. `drift_test.go` checks it against the code.
- `README.md`: update any sentence that says closed accounts or missing accounts are refused. Grep for `account`.
- `CLAUDE.md`, "Conventions that aren't obvious":
  - Tempo accounts bullet: "Non-OPEN accounts are never offered or defaulted" becomes "Non-OPEN accounts are listed with their status and sent with a warning when given explicitly, but never defaulted".
  - `resolveUser` bullet: reads fall back to inactive users when no active one matches.
  - Tempo writes bullet: a missing account sends the worklog without the attribute.
  - "Output is token-lean by default" bullet: add one clause. Output that the default leaves out gets one stderr hint naming the flag that shows it (`issue list`, `tempo accounts`).
  - Keep each edit to one clause.
- Don't touch the codebase-memory ADR or the historical docs (`docs/implementation-plan-tempo.md`, `docs/plan-cloud.md`, `docs/adr-server-2026-11-02.md`).

## Verification

```bash
go build ./... && go vet ./... && gofmt -l . && go test ./...
```

All must pass, and `gofmt -l .` must print nothing. Use `go build ./...` from the repo root, or `go build -o /dev/null`, so no binary is left in `cmd/jira`.

## Constraints

- Never run `jira` against the live site, and never pass `--apply` outside tests.
- Stdlib only. Reset `seedConfig`, `seedTempoURL` and `seedTempoToken` with `t.Cleanup`.
- Don't commit.
- Report back with:
  - the changed files
  - every new or changed user-facing string, verbatim
  - the new `tempo accounts` header and sort order
  - how a missing account shows in the dry run
  - anything in this plan that was wrong or needed a judgement call
