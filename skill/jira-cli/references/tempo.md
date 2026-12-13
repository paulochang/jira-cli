# Tempo: accounts, approval periods and write details

Purpose: the Tempo commands beyond `tempo list` and `tempo day`, and how Tempo writes behave.

The rules in SKILL.md apply, in particular "Write commands: ask first".

## Reads

In `tempo list` the ACCOUNT column is the worklog's ACCOUNT work attribute.

| Command | Purpose |
|---|---|
| `jira tempo period [--user U] [--date D]` | Approval period containing D (default: today): `period` (`from..to`, usually a week), `status` (Tempo's: normally `OPEN`, `IN_REVIEW` or `APPROVED`; anything other than `OPEN` needs `--force` to write), `worked` and `required` hours; the period bounds come from Tempo |
| `jira tempo accounts KEY [--user U] [--all]` | OPEN accounts allowed on an issue (stderr says `more: N non-OPEN accounts, --all` when some are hidden); `--all` adds the non-OPEN ones with a STATUS column, OPEN first. They are never defaulted. DEFAULT = the issue's Account field, LAST = last used on it by you (or by U) in the past 365 days |

## Tempo writes in detail

The dry-run flow (dry run, show it, `--apply` after a yes) is in SKILL.md under "Write commands: ask first". A dry run sends only reads: the schedule, the worklog search, the accounts and the approval period. It ends with `dry run: add --apply to write` on stderr, and the line `note: account allocation is checked by Tempo at create time` goes to stderr too. `jira tempo edit ID [--hours H] [--comment C] [--account A]` prints `before:`/`after:`; `jira tempo delete ID...` takes one or more IDs and prints `would delete worklog ID: ...` per worklog; both refuse someone else's worklog without `--force` (which covers every ID). Show the user per day `DATE logged→total (+new) / required`, then the entries with the account and its source, plus any skips and warnings.

Log: `jira tempo log --issue KEY --date D --hours H|fill [--comment C] [--account A] [--start HH:MM] [--billable H] [--force]`, or `jira tempo log --plan FILE|- [--force]` for a batch (`--plan` can't be combined with the single-entry flags). A batch is a JSON array of `{"date","issue","hours"[,"comment","account","start","billable"]}`; `hours` is a number or `"fill"`, unknown keys are rejected. Without `--account` the account is the one last used on the issue in the past 365 days (skipped if it is closed), else the issue's own Account field, else none (sent without the attribute, with a warning). An empty comment gives a warning (Tempo stores `Working on issue KEY`). `--billable 0` is non-billable. `fill` is the rest of the day's required hours after what is logged and the other planned entries (one per day); on a non-working day it is an error, so give explicit hours. Add `--json` to save the dry run: the saved output can be fed back with `--plan -`.

What the dry run catches:
- **Hard errors** (exit 1, nothing written): two `fill` entries, `day already full`, `fill` on a non-working day (`no required hours`), a duplicate inside the plan, and `fill` on a date with no schedule in Tempo.
- **`--force` error:** an `--apply` into a period whose status isn't `OPEN` (a dry run only warns; the same holds for `edit` and `delete`). `--force` lifts it.
- **Warnings** (never errors): a day that goes over its required hours, explicit hours on a non-working day or a date with no schedule, hours that are not a multiple of 0.5h, an empty comment, a date of today or later, a date before the last booked day (backfill), an account not in the issue's account list, `--billable` above the hours, an explicit `--account` that is not OPEN (`account X is STATUS, not OPEN; Tempo may reject it at --apply`), and no account found for an issue (the worklog is then sent without one, `-(none)` in the dry run). A closed or missing account can make `--apply` stop partway if Tempo rejects the write; fix the cause and re-run, since what was already written is skipped. The CLI doesn't refuse what Tempo accepts, so check these before saying yes.
- **Skips:** an entry that is already logged (same date, issue, comment and hours; for `fill`, same date, issue and comment) is skipped and reported. So re-applying a partly applied plan is safe.

`--apply` is not atomic: it writes entry by entry and stops at the first failure, printing the IDs created so far; re-running the same plan skips what was written. Once part of a plan has been applied, change a comment with `tempo edit ID --comment C`, not by editing the plan and re-applying (the changed entry would no longer match and would be booked twice). Tempo Cloud writes have not been run live yet, so expect surprises on the first one. Edit sends the whole worklog back, so fields you didn't change are kept. It needs at least one of `--hours` (a number, not `fill`), `--comment`, `--account`; raising `--hours` warns when the day goes over its required hours and is checked for duplicates; billable follows the new hours only if it equalled the old hours; a closed `--account` is a warning. `billable` on `log` is left to Tempo unless given, and Tempo then sets it to the hours. Nothing changes when everything is already logged (`nothing to do: N already logged`), when `edit` would set the values the worklog already has, or when a `delete` ID is already gone (`nothing to do: worklog N not found (already deleted?)`, exit 0). In a `delete` batch a failing ID prints `error: ...` on stderr and the rest still run (exit 1 at the end); with `--json` it is left out of the array. `edit` of an ID that doesn't exist is an error naming `jira tempo list`. More than five plan errors print five, then `+N more`.
