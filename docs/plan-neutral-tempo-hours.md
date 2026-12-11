# Plan: stop the CLI from capping Tempo hours per day

Status: proposed 2026-12-11. Meant to be executed by a subagent end to end.

## Codebase index (read first)

The repo is indexed in codebase-memory-mcp as project `<index-project>`. Start with:

- `search_graph(project=..., name_pattern="^(planDay|cutDay|checkRaise|planAll|buildLogPlan|printLogPlan)$")`
- `get_code_snippet` on each hit; `trace_path(function_name="cutDay", direction="inbound")` to confirm its callers.

Go files can also be read and grepped directly. Read `CLAUDE.md` before editing: its "Tempo" and "Testing patterns" sections apply.

## Goal

The CLI should be neutral. It must not refuse a booking that Tempo's REST API would accept. Today `jira tempo log` and `jira tempo edit --hours` refuse to book more than the day's required hours, and nothing overrides that, not even `--force`. They also refuse non-working days unless `--force` is given, and with `--force` they cap such a day at the hours of the nearest working day.

After this change, going over the required hours and booking on a non-working day are **warnings**, shown in the dry run before the user adds `--apply`. They are no longer errors.

## Decisions (already made, don't revisit)

1. **Day cap becomes a warning.** It used to be a hard error in `planDay` and in `checkRaise`. Warning text: `DATE: Xh logged plus Yh new is over the Zh required` (use `fmtHM`, as the old error did).
2. **`fill` is unchanged.** It is the rest of the day's required hours, after what is logged and the day's other planned entries. If nothing is left, it is still the error `DATE: day already full`. The user can always give explicit hours instead.
3. **Non-working days: Branch A (decided 2026-12-11, because it makes the code simpler).** Do every *(A only)* item and ignore every *(B)* note.
   - **Branch A (yes, drop `--force`):** explicit hours on a day with `RequiredSeconds == 0` are allowed and get the warning `DATE: non-working day (TYPE), no hours are required`, with `day.Holiday` instead of the type when it is set, if that's easy. `fill` on such a day is an error: `DATE: no required hours (TYPE), give explicit hours instead of fill`. The nearest-working-day borrowing in `cutDay` is deleted.
   - **Branch B (no, keep `--force`):** `cutDay` keeps its `force` parameter, the `DATE is a non-working day (TYPE), pass --force` error and the nearest-working-day borrowing. Only the rename in decision 5 applies (`cutDay` → `requiredOn(sched, date, force)`). The borrowed hours become `Required`, so on a forced non-working day `fill` uses them and the over-required warning compares against them. Skip every step, test and doc edit marked *(A only)*.
4. **These stay as they are:**
   - the input checks: hours > 0, at most one `fill` per day, `dup-in-plan`, entry without an issue, no account, closed account
   - skipping duplicates of existing worklogs, which keeps re-applying a plan safe
   - the other warnings
   - `--force` for an approval period that isn't `OPEN` at `--apply`, and for someone else's worklog in `edit`/`delete`. These are overridable confirmations, not limits.
5. **Rename "cap" to "required" in the code:** `dayInput.Cap` and `dayResult.Cap` become `Required`, and `cutDay` becomes `requiredOn`. The value now means only "the schedule's required seconds", which matches what the output already calls it (`/ required`, JSON `"required"`). JSON keys and the text output format don't change.
6. **The schedule fetch keeps its ±7-day range** (`tempolog.go` around line 213, `tempoedit.go` around line 214). The range is no longer needed, but narrowing it would mean reworking the test fakes. Leave a short comment only if the code would otherwise mislead a reader.

## Steps

Line numbers below are hints taken before any edit. Find each place by its function name: steps 1–3 move lines in the files they touch.

### 1. `cmd/jira/tempoplan.go`

- *(A only)* `cutDay` → `requiredOn(sched, date) (seconds int, dayType string, err error)`. Drop the `force` parameter and the borrowing loop. A date missing from the schedule stays an error (`no schedule for DATE`). Return `day.Type`, or the holiday name if that reads better, so `planDay` can word the warning and the fill error. If you would rather not return the type, pass it through `dayInput` as `DayType string`. Pick one way and use it in both callers.
- `dayInput`: `Cap` → `Required`, plus the day type if you chose that route. `dayResult`: `Cap` → `Required`.
- `planDay`:
  - Step "2. Day cap": replace the error with a warning appended to `res.Warnings` when `sum > in.Required && in.Required > 0`. When `in.Required == 0` and there are live non-fill entries, add the non-working-day warning instead (once per day, not once per entry). Update the doc comment above `planDay`.
  - Step "3. Resolve fill": *(A only)* when `in.Required == 0`, return the non-working fill error. Otherwise keep `rest := in.Required - sum` and `day already full` when `rest <= 0`.
- `planAll`: call `requiredOn`. *(A only)* `planCtx.Force` probably has no other use left in `planAll`. Remove the field if nothing else reads it (grep for `ctx.Force` and `Force:`).

### 2. `cmd/jira/tempoedit.go`, `checkRaise`

- Use `requiredOn`. *(A only)* Drop the `force` parameter if nothing else in the function needs it. Update the call site near line 168.
- The over-required warning now arrives through `res.Warnings`, which the function already prints to `stderr` as `warning: …`. The duplicate check stays an error.
- Update the doc comment: it now runs the duplicate check and the warnings, not "the day-cap guard".

### 3. `cmd/jira/tempolog.go`

- *(A only)* `--force` help text (line 36): `when applying, allow approved/submitted periods`. Also update the usage lines in `cmd/jira/main.go` (lines 41 to 44) if they mention non-working days; they currently don't.
- Check where `printLogPlan`/`dayOut` print `d.Cap` (around lines 369 and 412) and switch them to `d.Required`. Output is unchanged.

### 4. Tests (`cmd/jira`)

Change them to the new behaviour; don't delete their intent.

- `tempoplan_test.go`
  - `in()` helper (line 31) and the literals at lines 161, 168, 175 and 183: `Cap:` → `Required:`. Line 236: `res.Cap` → `res.Required`.
  - Case "cap exceeded across issues" (line 53): now succeeds with `wantHours: []int{2*h1 + 1800}` and `wantWarn` containing `over the 8h required`. Rename it to "over required is a warning".
  - *(A only)* Add a case where required is 0 and there is one explicit entry: it resolves and has the non-working warning.
  - *(A only)* Add a case where required is 0 and there is a `fill`: error `no required hours`.
  - Keep "fill on a full day" → `day already full`.
  - Add a case where 8h is logged and there is an explicit 1h entry plus a `fill`: the explicit entry pushes the sum over, so the result is `day already full` and the `fill` doesn't become negative. Check the order in `planDay` gives exactly that.
  - *(A only)* `TestCutDay` (line 243) → `TestRequiredOn`: a working day returns its seconds, a non-working day returns 0 without an error, and a missing date is an error. Delete the force and nearest-day cases. Also delete the trailing "force with no working day should error" check at line 281. *(B)* Keep every case and just rename the test and the function.
- `tempolog_test.go`
  - `TestTempoLogOverCapWritesNothing` (line 207) → `TestTempoLogOverRequiredWarns`. The same plan with `--apply` now succeeds and creates 2 worklogs. Stderr, or stdout if the warnings go there (check how warnings are printed), contains `2026-10-20: 0h logged plus 9h new is over the 8h required`.
  - *(A only)* `TestTempoLogNonWorkingDayAndHoliday` (line 413): without `--force`, `--apply` now creates 1 worklog and warns. Add a sub-check that `--hours fill` on that day fails and writes nothing. The fake already counts the one create from the explicit-hours run, so assert that `len(f.creating())` **stays at 1**, not that it is 0. *(B)* Leave this test as it is.
- `tempoedit_test.go`
  - `TestTempoEditRaiseOverCap` (line 152) → `TestTempoEditRaiseOverRequiredWarns`. `--hours 4.5 --apply` sends one PUT and prints a warning containing `over the 8h required`. The dry run also succeeds, sends no PUT and prints the warning.
- Search for any other test still matching `day cap`, `exceeds the`, `pass --force` on non-working days, or `cutDay`, and update it.

### 5. Docs

- `skill/jira-cli/SKILL.md`: first `cmp` it against the installed copy. The path is the `installPath` of `jira-cli@jira-cli-marketplace` in `~/.claude/plugins/installed_plugins.json`, plus `/skills/jira-cli/SKILL.md`. If they differ, report the diff and don't merge anything from the installed copy.
  - Line 66 ("Hard errors"): remove "over the day's required hours". *(A only)* Add the non-working `fill` error. Keep the rest of the list.
  - *(A only)* Line 67 ("`--force` errors"): only the non-`OPEN` period at `--apply` is left (the same holds for `edit` and `delete`, plus someone else's worklog, as now).
  - Add to the warnings: over the required hours, and *(A only)* a non-working day. *(B)* On line 67, the cap on a forced non-working day becomes "`fill` uses the nearest working day's required hours".
  - *(A only)* Line 61: `fill` on a non-working day is an error.
  - Line 70: "raising `--hours` is checked against the day cap" → "raising `--hours` warns when the day goes over its required hours and is checked for duplicates".
  - Keep the skill generic (no personal paths). `drift_test.go` checks SKILL.md against the code, so run the tests after editing.
- `README.md` line 57: the tool warns, and doesn't refuse, when a day goes over its required hours or falls on a non-working day. It still skips entries that are already logged and asks for `--force` before writing into a period that is no longer open. *(B)* It warns only about the required hours, and still asks for `--force` before touching a non-working day.
- `CLAUDE.md`, "Tempo writes are dry runs unless `--apply`" bullet: replace "a cap at the day's required hours (a non-working day needs `--force`), at most one `fill` per day" with "at most one `fill` per day (an error on a non-working day or a full day); going over the required hours or booking a non-working day is a warning, never an error, because the CLI must not refuse what Tempo accepts". *(B)* Keep "(a non-working day needs `--force`)" and drop "or booking a non-working day".
- Don't edit `docs/implementation-plan-tempo.md`, `docs/plan-cloud.md` or `docs/adr-server-2026-11-02.md`: they are historical.
- **Don't** touch the codebase-memory ADR. The main session updates decision 14 after review.

## Verification

Run these in the repo root. All must pass, and `gofmt -l .` must print nothing:

```bash
go build ./... && go vet ./... && gofmt -l . && go test ./...
```

Then do a dry-run smoke test **offline only**, through the existing tests. Never run `jira tempo …` against the live site, and never pass `--apply` outside tests.

## Constraints

- Stdlib only, and tests stay offline (`httptest` fakes). Follow the existing `t.Cleanup` rules for `seedConfig`, `seedTempoURL` and `seedTempoToken`.
- Don't commit. The main session reviews and commits.
- Report back with:
  - the list of changed files
  - the new warning and error strings, verbatim
  - anything in this plan that turned out wrong or needed a judgement call (for example, the day-type plumbing choice in step 1)
