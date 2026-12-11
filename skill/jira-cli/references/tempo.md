# Tempo: accounts, approval periods and write details

Purpose: the Tempo commands beyond `tempo list` and `tempo day`, and how Tempo writes behave.

The rules in SKILL.md apply, in particular "Write commands: ask first".

## Reads

| Command | Purpose |
|---|---|
| `jira tempo period [--user U] [--date D]` | Approval period containing D (default: today): `period` (`from..to`, usually a week), `status` (Tempo's: normally `OPEN`, `IN_REVIEW` or `APPROVED`; anything other than `OPEN` needs `--force` to write), `worked` and `required` hours; the period bounds come from Tempo |
| `jira tempo accounts KEY [--user U] [--all]` | OPEN accounts allowed on an issue (stderr says how many non-OPEN are hidden); `--all` adds the non-OPEN ones with a STATUS column, OPEN first. They are never defaulted. DEFAULT = the issue's Account field, LAST = last used on it by you (or by U) in the past 365 days |

## Tempo writes in detail

`jira tempo log`, `jira tempo edit ID [--hours H] [--comment C] [--account A]` and `jira tempo delete ID` are **dry runs unless `--apply` is given** (edit prints `before:`/`after:`, delete prints the entry; both refuse someone else's worklog without `--force`). Without it, it sends only reads: the schedule, the worklog search, the accounts and the approval period (`jira tempo period`). The CLI derives values the user never typed: the account (last used on the issue, then the issue's Account field), the 09:00 start and the `fill` hours. So:

1. Run the dry run: `jira tempo log --issue KEY --date D --hours H|fill [--comment C] [--account A] [--start HH:MM] [--billable H] [--force]`, or `jira tempo log --plan FILE|- [--force]` for a batch (`--plan` can't be combined with the single-entry flags). A batch is a JSON array of `{"date","issue","hours"[,"comment","account","start","billable"]}`; `hours` is a number or `"fill"`, unknown keys are rejected. An empty comment gives a warning (Tempo stores `Working on issue KEY`). `--billable 0` is non-billable. `fill` is the rest of the day's required hours after what is logged and the other planned entries (one per day); on a non-working day it is an error, so give explicit hours. Add `--json` to save the dry run: the saved output can be fed back with `--plan -`.
2. Show the user the result: per day `DATE logged→total (+new) / required`, then the entries with the account and its source, plus any skips and warnings.
3. Add `--apply` only after the user says yes to that dry run.

What the dry run catches:
- **Hard errors** (exit 1, nothing written): two `fill` entries, `day already full`, `fill` on a non-working day (`no required hours`), a duplicate inside the plan, and `fill` on a date with no schedule in Tempo.
- **`--force` error:** an `--apply` into a period whose status isn't `OPEN` (a dry run only warns; the same holds for `edit` and `delete`). `--force` lifts it.
- **Warnings** (never errors): a day that goes over its required hours, explicit hours on a non-working day or a date with no schedule, hours that are not a multiple of 0.5h, an empty comment, a date of today or later, a date before the last booked day (backfill), an account not in the issue's account list, `--billable` above the hours, an explicit `--account` that is not OPEN (`account X is STATUS, not OPEN; Tempo may reject it at --apply`), and no account found for an issue (the worklog is then sent without one, `-(none)` in the dry run). A closed or missing account can make `--apply` stop partway if Tempo rejects the write; fix the cause and re-run, since what was already written is skipped. The CLI doesn't refuse what Tempo accepts, so check these before saying yes.
- **Skips:** an entry that is already logged (same date, issue, comment and hours; for `fill`, same date, issue and comment) is skipped and reported. So re-applying a partly applied plan is safe.

`--apply` is not atomic: it writes entry by entry and stops at the first failure, printing the IDs created so far; re-running the same plan skips what was written. Once part of a plan has been applied, change a comment with `tempo edit ID --comment C`, not by editing the plan and re-applying (the changed entry would no longer match and would be booked twice). Tempo Cloud writes have not been run live yet, so expect surprises on the first one. Edit sends the whole worklog back, so fields you didn't change are kept. It needs at least one of `--hours` (a number, not `fill`), `--comment`, `--account`; raising `--hours` warns when the day goes over its required hours and is checked for duplicates; billable follows the new hours only if it equalled the old hours; a closed `--account` is a warning. `billable` on `log` is left to Tempo unless given, and Tempo then sets it to the hours. A worklog ID that doesn't exist reports `tempo: worklog N not found`.
