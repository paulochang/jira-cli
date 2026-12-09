# Cloud probe report (2026-12-09, read-only)

Auth: scoped token works only via gateway `https://api.atlassian.com/ex/jira/<cloudId>` (cloudId from `<site>/_edge/tenant_info`), basic `email:token` or Bearer. Site URL gives 401. Tempo: `Authorization: Bearer <TEMPO_TOKEN>` on `https://api.tempo.io/4` (responses' `self` links use the EU host `api.eu.tempo.io`, so the global host redirects/serves EU data fine; do not follow `self`/`next` blindly, reuse own base).
Fixtures: fixtures/<name>.json (sanitised). Names match raw/ file names.

## Jira (gateway, /rest/api/2)
| Endpoint | Status | Facts |
|---|---|---|
| GET serverInfo | 200 | deploymentType "Cloud", version 1001.0.0-SNAPSHOT, buildNumber, serverTime, serverTimeZone Etc/UTC. `baseUrl` is the gateway URL, `displayUrl` is the site. |
| GET myself | 200 | accountId, accountType "atlassian", displayName, emailAddress, timeZone, locale, active, groups{size,items}, applicationRoles. NO `name`, NO `key`. (serverinfo/myself fixtures) |
| POST search/jql | 200 | Body `{jql,fields,maxResults,nextPageToken?}`. Response `{issues, nextPageToken, isLast}`. NO `total`, NO `startAt`. Last page: no nextPageToken, `isLast:true` (inferred; page 2 had token + isLast:false). |
| POST search/approximate-count | 200 | `{"count":N}` (approximate). Only way to get a total. |
| POST search (old) | 410 | `errorMessages: "The requested API has been removed. Please migrate to /rest/api/3/search/jql"`. Note: message names v3, but `/rest/api/2/search/jql` works. |
| GET issue/{key} | 200 | `fields.description`, comment bodies are wiki-markup strings in v2 (confirmed). Mentions render as `[~accountid:<id>]`. `parent` = {id,key,fields{summary,status,priority,issuetype}} (issuetype has hierarchyLevel). `subtasks` array, `issuelinks` [{id,type,outwardIssue|inwardIssue}], `attachment` [{id,filename,size,mimeType,content,author,created}], `worklog` {startAt,maxResults,total,worklogs}, `comment` {comments,total,maxResults,startAt}. Each comment: author, updateAuthor, body, created, updated, jsdPublic. All `self` URLs use the gateway host. |
| GET issue/{key}/transitions | 200 | `{expand, transitions:[{id,name,to{...status},hasScreen,isGlobal,isInitial,isAvailable,isConditional,isLooped}]}` same as Server. |
| GET issue/{key}/comment | 200 | `{startAt,maxResults,total,comments}` |
| GET project | 200 | plain array (no paging, no `lead`). Entries: id,key,name,projectTypeKey,simplified,style,isPrivate,projectCategory,avatarUrls. |
| GET project/search | 200 | `{maxResults,startAt,total,isLast,nextPage,values}`; `expand=lead` adds `lead` (without it, absent). Total N projects. |
| GET issue/createmeta/{PK}/issuetypes | 200 | `{startAt,maxResults,total,issueTypes?/values?}` (list key is `issueTypes`). Items: id,name,subtask,hierarchyLevel,untranslatedName. |
| GET issue/createmeta/{PK}/issuetypes/{id} | 200 | `{startAt,maxResults,total,fields}` list of {fieldId,name,required,operations,hasDefaultValue,schema,allowedValues,key}. Paged (default 50). |
| GET mypermissions (no params) | 400 | `The 'permissions' query parameter is required.` |
| GET mypermissions?permissions=... | 200 | `{permissions:{KEY:{id,key,name,type,description,havePermission}}}`; all 7 requested keys true. |
| GET user/search?query= | 200 | array of users: accountId, accountType, active, avatarUrls, displayName, emailAddress (key present; for other users it is a string, possibly empty or visible depending on privacy settings; I did not print values), guest, locale, self, timeZone. |
| GET user/assignable/search?issueKey= | 200 | same user shape. |
| GET user?accountId= | 200 | user + groups, applicationRoles, expand. |
| JQL `assignee = "<accountId>"` | 200 | works. `assignee = "<email>"` and `assignee = "<displayName>"` ALSO returned 200 with a match for my own user (email works only if visible; display name can be ambiguous). Use accountId. |
| Agile: GET /rest/agile/1.0/board, /sprint/{id} | 401 | body `{"code":401,"message":"Unauthorized; scope does not match"}` with basic and Bearer. **The scoped token lacks the Jira Software scopes (read:board-scope:jira-software, read:sprint:jira-software ...). Board/sprint commands cannot work until the token is recreated with them.** Sprint info is still on issues via `customfield_10020` (field list in fields.json). |
| GET /rest/api/2/field | 200 | Sprint=customfield_10020, Epic Link=customfield_10014, Story points=customfield_10016/10078, Team=10001, **Account (Tempo)=customfield_10079** (Forge custom renderer, schema type object, no `com.tempoplugin...` key anymore), Tempo Team=10080. |

### Account field on issues (Tempo Cloud)
`customfield_10079` = `{id:5209, value:"<account name>", optionProperties:{name,id,status:"OPEN",global,key:"<contract no.>",customer{name,key,id},category{}}}` or null. `optionProperties.key` equals Tempo account `key`, and equals the `_Contract_` work attribute value on worklogs. Tempo account `id` (5209) is what `GET /4/accounts/{id}` takes.

## Tempo Cloud (https://api.tempo.io/4)
Paging model: `{self, metadata:{count,offset,limit,next?}, results:[]}` ; `next` absent on last page. Unpaged lists: schedule (metadata.count only), periods.
| Endpoint | Status | Facts |
|---|---|---|
| GET /work-attributes | 200 | one attribute: `{key:"_Contract_",name:"Contract",type:"ACCOUNT",required:true}`. No `_Account_`. Value on worklog = Tempo account `key` (string). `/work-attributes/_Contract_` 200 same shape. |
| GET /worklogs/user/{accountId}?from&to&limit | 200 | paged. Worklog: tempoWorklogId, `issue:{self,id}` (numeric id ONLY, no key; resolve key via Jira issue lookup), timeSpentSeconds, billableSeconds, startDate, startTime, startDateTimeUtc, description, createdAt, updatedAt, `author:{self,accountId}` (no displayName), `attributes:{self,values:[{key,value}]}`. |
| POST /worklogs/search | 200 | body `{authorIds:[...],from,to}` works, paged (limit default 50). Without `authorIds` it still returned 200 (probe returned 2 worklogs for 12-01..12-02; whether those are all users' is unverified - keep always sending authorIds). |
| GET /worklogs | 200 | all worklogs in range (global), paged. |
| GET /worklogs/{id} | 200 | same shape as list item. |
| GET /worklogs/issue/{issueId} | 200 | by numeric issue id (empty for the issue tried). |
| GET /user-schedule/{accountId}?from&to ; /user-schedule?from&to | 200 | `results:[{date,requiredSeconds,type}]`, types seen: WORKING_DAY, NON_WORKING_DAY, HOLIDAY, HOLIDAY_AND_NON_WORKING_DAY; holiday days carry `holiday{id,schemeId,type,name,durationSeconds,date}`. Self variant needs no accountId. |
| GET /timesheet-approvals/user/{accountId}?from&to | 400 on a non-period range | `This is not a valid period. Did you mean from '2026-11-30' to '2026-12-06'?` so from/to must be EXACTLY a period (week, Monday start, approvalPeriod WEEK). Valid: `{period{from,to},requiredSeconds,timeSpentSeconds,status{key:OPEN|...,comment,actor,updatedAt,requiredSecondsAtSubmit,timeSpentSecondsAtSubmit},user,actions{submit{self}},worklogs{self}}`. Seen: OPEN, APPROVED. Other keys (READY_TO_SUBMIT, WAITING_FOR_APPROVAL, ...) unverified. Server's `ready_to_submit`/`open` guard maps to OPEN (+ possibly READY_TO_SUBMIT). |
| GET /periods?from&to | 200 | `{periods:[{from,to}]}` use this to compute the period containing a date. |
| GET /globalconfiguration | 200 | the approval period, week start and per-day limits of the Tempo tenant ... |
| GET /accounts?limit&status=OPEN | 200 | paged. Item: self,key,id,name,status (OPEN/CLOSED seen; ARCHIVED unverified),global,lead{accountId},category?,customer?{key,id,name},contact?,links. `status=` filter accepted. |
| GET /accounts/{id} | 200 | by numeric id works (`/accounts/1`, `/accounts/5209`). `/accounts/{key}` ("HR", "ACC405") -> 404/odd 400-ish generic error ("Something went wrong"). Use ids. |
| GET /account-links/project/{projectId} | 200 | `{self,metadata:{count},results:[{id,scope{id,type:PROJECT},account{self:".../accounts/<id>"},default}]}`. The account is only a self URL: take the id from the URL then GET /accounts/{id} for key/name/status. Project id is Jira's numeric project id (from project/search `id`). |
| GET /account-links/account/{id} | 404 | not a valid route. |

Mapping to current CLI Tempo features: search worklogs -> GET /worklogs/user/{accountId} or POST /worklogs/search with authorIds; get -> GET /worklogs/{id}; schedule -> /user-schedule; approval -> /timesheet-approvals/user/{id} with period from /periods; work attribute -> /work-attributes (`_Contract_`, still present, ACCOUNT type, required); accounts per issue -> project account-links (+ per-account GET, filter status OPEN) plus issue field customfield_10079 (`id`, `optionProperties.key`).
Create/update/delete (docs, NOT probed, unverified): POST /4/worklogs body `{issueId (numeric; docs also mention issueKey is not accepted for v4 - unverified), timeSpentSeconds, billableSeconds, startDate, startTime, description, authorAccountId, attributes:[{key,value}], remainingEstimateSeconds}`; PUT /4/worklogs/{id} (full body, same fields; issueId can't be changed); DELETE /4/worklogs/{id}. Verify against https://apidocs.tempo.io before building (I did not fetch the docs).

## Differences from Server the rewrite must handle
- Users: accountId only (no name/key); emailAddress may be hidden; mention syntax `[~accountid:...]`; JQL use accountId. `flat` user rendering and `--assignee`/`assign --user` need accountId or a user search by name/email.
- Search: no total/startAt, token paging; old /search is 410; count via approximate-count.
- Gateway host in all `self` links; Tempo `self` links use api.eu.tempo.io.
- Agile endpoints 401 with this token (missing scopes) -> `board`/`sprint` unavailable until token rescoped.
- Tempo worklog issue has id only; author accountId only (no names): need lookups (Jira issue by id, user by accountId).
- Tempo account: lookup by numeric id; links endpoint returns self URLs only. Account field is a Forge field (customfield_10079) with different shape.
- Approval needs exact period bounds.
- createmeta/project/search paging fields: startAt/maxResults/total (+ isLast on project/search).

## Open questions
- Scopes needed for Jira Software (agile) and which write scopes the token has (writes not probed).
- Exact approval status keys beyond OPEN/APPROVED; does Tempo accept `issueKey` on create.
- Whether /worklogs/search without authorIds is unscoped (security).

Correction (after review): the approval status keys on Cloud are exactly OPEN, IN_REVIEW and APPROVED (tempo-openapi.yaml); READY_TO_SUBMIT and WAITING_FOR_APPROVAL above were guesses and do not exist.
