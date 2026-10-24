package client_test

// Tests for the Tempo endpoints. The constants are sanitized captures of the
// live server (Phase 0, 2026-10-24); no test here can reach a real server.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
)

const searchResp = `[
  {
    "billableSeconds": 7200,
    "timeSpent": "2h",
    "comment": "**ACM-1** prepared the workshop",
    "location": {
      "name": "Utopia",
      "id": 3
    },
    "attributes": {
      "_Contract_": {
        "workAttributeId": 1,
        "value": "1000000004",
        "type": "ACCOUNT",
        "key": "_Contract_",
        "name": "Contract"
      }
    },
    "timeSpentSeconds": 7200,
    "tempoWorklogId": 9100003,
    "issue": {
      "versions": [],
      "key": "ACM-10004",
      "id": 2447597,
      "issueStatus": "Open",
      "accountKey": "1000000004",
      "parentKey": "ACM-10002",
      "parentIssue": {
        "summary": "Maintenance work",
        "issueType": "Task",
        "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=10918&avatarType=issuetype"
      },
      "reporterKey": "JIRAUSER10001",
      "internalIssue": false,
      "epicKey": "ACM-10001",
      "epicIssue": {
        "summary": "Time tracking",
        "issueType": "Epic",
        "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=14807&avatarType=issuetype"
      },
      "components": [],
      "summary": "Internal work",
      "issueType": "General Task",
      "projectId": 10999,
      "projectKey": "ACM",
      "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=14816&avatarType=issuetype"
    },
    "originId": 9100003,
    "worker": "alice.example",
    "updater": "alice.example",
    "started": "2026-09-28 05:43:00.000",
    "originTaskId": 2447597,
    "dateCreated": "2026-10-01 05:43:49.000",
    "dateUpdated": "2026-10-01 05:43:49.000"
  },
  {
    "billableSeconds": 28800,
    "timeSpent": "1d",
    "comment": "**ACM-2** fixed the build\nsynced the content to Stage",
    "location": {
      "name": "Utopia",
      "id": 3
    },
    "attributes": {
      "_Contract_": {
        "workAttributeId": 1,
        "value": "1000000004",
        "type": "ACCOUNT",
        "key": "_Contract_",
        "name": "Contract"
      }
    },
    "timeSpentSeconds": 28800,
    "tempoWorklogId": 9100001,
    "issue": {
      "versions": [],
      "key": "ACM-10003",
      "id": 9000001,
      "issueStatus": "Open",
      "accountKey": "1000000004",
      "estimatedRemainingSeconds": 0,
      "parentKey": "ACM-10002",
      "parentIssue": {
        "summary": "Maintenance work",
        "issueType": "Task",
        "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=10918&avatarType=issuetype"
      },
      "reporterKey": "JIRAUSER10001",
      "internalIssue": false,
      "epicKey": "ACM-10001",
      "epicIssue": {
        "summary": "Time tracking",
        "issueType": "Epic",
        "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=14807&avatarType=issuetype"
      },
      "components": [],
      "summary": "Project work",
      "issueType": "General Task",
      "projectId": 10999,
      "projectKey": "ACM",
      "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=14816&avatarType=issuetype"
    },
    "originId": 9100001,
    "worker": "alice.example",
    "updater": "alice.example",
    "started": "2026-09-28 09:00:00.000",
    "originTaskId": 9000001,
    "dateCreated": "2026-10-01 02:30:00.000",
    "dateUpdated": "2026-10-01 05:43:17.000"
  },
  {
    "billableSeconds": 14400,
    "timeSpent": "4h",
    "comment": "Working on issue HR-10001",
    "location": {
      "name": "Utopia",
      "id": 3
    },
    "attributes": {
      "_Contract_": {
        "workAttributeId": 1,
        "value": "1000000005",
        "type": "ACCOUNT",
        "key": "_Contract_",
        "name": "Contract"
      }
    },
    "timeSpentSeconds": 14400,
    "tempoWorklogId": 9100002,
    "issue": {
      "versions": [],
      "key": "HR-10001",
      "id": 9000002,
      "issueStatus": "Open",
      "accountKey": "1000000003",
      "parentKey": "HR-10002",
      "parentIssue": {
        "summary": "Alice Example",
        "issueType": "Epic",
        "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=18104&avatarType=issuetype"
      },
      "reporterKey": "JIRAUSER10002",
      "internalIssue": false,
      "components": [],
      "summary": "Alice Example: Absence",
      "issueType": "Task",
      "projectId": 10200,
      "projectKey": "HR",
      "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=14811&avatarType=issuetype"
    },
    "originId": 9100002,
    "worker": "alice.example",
    "updater": "alice.example",
    "started": "2026-09-29 09:00:00.000",
    "originTaskId": 9000002,
    "dateCreated": "2026-10-01 05:26:35.000",
    "dateUpdated": "2026-10-01 05:26:35.000"
  }
]`

const worklogResp = `{
  "billableSeconds": 28800,
  "timeSpent": "1d",
  "comment": "**ACM-2** fixed the build\nsynced the content to Stage",
  "location": {
    "name": "Utopia",
    "id": 3
  },
  "attributes": {
    "_Contract_": {
      "workAttributeId": 1,
      "value": "1000000004",
      "type": "ACCOUNT",
      "key": "_Contract_",
      "name": "Contract"
    }
  },
  "timeSpentSeconds": 28800,
  "tempoWorklogId": 9100001,
  "issue": {
    "versions": [],
    "key": "ACM-10003",
    "id": 9000001,
    "reporterKey": "JIRAUSER10001",
    "issueStatus": "Open",
    "internalIssue": false,
    "accountKey": "1000000004",
    "parentKey": "ACM-10002",
    "parentIssue": {
      "issueType": "Task",
      "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=10918&avatarType=issuetype",
      "summary": "Maintenance work"
    },
    "estimatedRemainingSeconds": 0,
    "epicKey": "ACM-10001",
    "epicIssue": {
      "issueType": "Epic",
      "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=14807&avatarType=issuetype",
      "summary": "Time tracking"
    },
    "components": [],
    "issueType": "General Task",
    "projectId": 10999,
    "projectKey": "ACM",
    "iconUrl": "/secure/viewavatar?size=xsmall&avatarId=14816&avatarType=issuetype",
    "summary": "Project work"
  },
  "originId": 9100001,
  "worker": "alice.example",
  "updater": "alice.example",
  "started": "2026-09-28 09:00:00.000",
  "originTaskId": 9000001,
  "dateCreated": "2026-10-01 02:30:00.000",
  "dateUpdated": "2026-10-01 05:43:17.000"
}`

const scheduleResp = `{
  "numberOfWorkingDays": 3,
  "requiredSeconds": 86400,
  "days": [
    {
      "date": "2026-12-21",
      "requiredSeconds": 28800,
      "type": "WORKING_DAY"
    },
    {
      "date": "2026-12-22",
      "requiredSeconds": 28800,
      "type": "WORKING_DAY"
    },
    {
      "date": "2026-12-23",
      "requiredSeconds": 28800,
      "type": "WORKING_DAY"
    },
    {
      "date": "2026-12-24",
      "requiredSeconds": 0,
      "type": "HOLIDAY",
      "holiday": {
        "name": "Company Christmas Eve",
        "description": "",
        "durationSeconds": 86400
      }
    },
    {
      "date": "2026-12-25",
      "requiredSeconds": 0,
      "type": "HOLIDAY",
      "holiday": {
        "name": "1. Weihnachtstag",
        "description": "",
        "durationSeconds": 86400
      }
    },
    {
      "date": "2026-12-26",
      "requiredSeconds": 0,
      "type": "HOLIDAY_AND_NON_WORKING_DAY",
      "holiday": {
        "name": "2. Weihnachtstag",
        "description": "",
        "durationSeconds": 86400
      }
    },
    {
      "date": "2026-12-27",
      "requiredSeconds": 0,
      "type": "NON_WORKING_DAY"
    }
  ]
}`

const periodOpenResp = `{
  "user": {
    "self": "https://jira.example.com/rest/api/2/user?username=alice.example",
    "name": "alice.example",
    "key": "alice.example",
    "displayName": "Alice Example",
    "avatar": "https://jira.example.com/secure/useravatar?size=small&ownerId=alice.example&avatarId=10122"
  },
  "status": "ready_to_submit",
  "workedSeconds": 108000,
  "submittedSeconds": 0,
  "requiredSeconds": 144000,
  "requiredSecondsRelativeToday": 144000,
  "period": {
    "periodView": "WEEK",
    "dateFrom": "2026-09-28",
    "dateTo": "2026-10-04"
  },
  "smartDateString": "Period 28/Sep/26",
  "worklogs": {
    "href": "https://jira.example.com/rest/tempo-timesheets/3/worklogs?username=alice.example&dateFrom=2026-09-28&dateTo=2026-10-04"
  }
}`

const periodApprovedResp = `{
  "user": {
    "self": "https://jira.example.com/rest/api/2/user?username=alice.example",
    "name": "alice.example",
    "key": "alice.example",
    "displayName": "Alice Example",
    "avatar": "https://jira.example.com/secure/useravatar?size=small&ownerId=alice.example&avatarId=10122"
  },
  "status": "approved",
  "workedSeconds": 144000,
  "submittedSeconds": 144000,
  "requiredSeconds": 144000,
  "requiredSecondsRelativeToday": 144000,
  "period": {
    "periodView": "WEEK",
    "dateFrom": "2026-09-21",
    "dateTo": "2026-09-27"
  },
  "smartDateString": "Period 21/Sep/26",
  "action": {
    "name": "approve",
    "comment": "",
    "reviewer": {
      "self": "https://jira.example.com/rest/api/2/user?username=jreviewer",
      "name": "jreviewer",
      "key": "JIRAUSER10001",
      "displayName": "J Reviewer",
      "avatar": "https://jira.example.com/secure/useravatar?size=small&ownerId=JIRAUSER10001&avatarId=36601"
    },
    "actor": {
      "self": "https://jira.example.com/rest/api/2/user?username=jreviewer",
      "name": "jreviewer",
      "key": "JIRAUSER10001",
      "displayName": "J Reviewer",
      "avatar": "https://jira.example.com/secure/useravatar?size=small&ownerId=JIRAUSER10001&avatarId=36601"
    },
    "created": "2026-10-01T13:07:12.000"
  },
  "worklogs": {
    "href": "https://jira.example.com/rest/tempo-timesheets/3/worklogs?username=alice.example&dateFrom=2026-09-21&dateTo=2026-09-27"
  }
}`

const accountsResp = `[
  {
    "id": 1,
    "key": "HR",
    "name": "Leave",
    "lead": {
      "key": "JIRAUSER10004",
      "username": "alead",
      "name": "alead",
      "active": true,
      "displayName": "A Lead"
    },
    "leadAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "contactAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "status": "OPEN",
    "category": {
      "id": 1,
      "key": "Internal",
      "name": "Internal",
      "categorytype": {
        "id": 3,
        "name": "Internal",
        "color": "#eb9111"
      }
    },
    "global": false
  },
  {
    "id": 161,
    "key": "Sick",
    "name": "Absence",
    "lead": {
      "key": "JIRAUSER10004",
      "username": "alead",
      "name": "alead",
      "active": true,
      "displayName": "A Lead"
    },
    "leadAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "contactAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "status": "OPEN",
    "customer": {
      "id": 1,
      "key": "CUST-1",
      "name": "Example Customer"
    },
    "category": {
      "id": 1,
      "key": "Internal",
      "name": "Internal",
      "categorytype": {
        "id": 3,
        "name": "Internal",
        "color": "#eb9111"
      }
    },
    "global": false
  },
  {
    "id": 4252,
    "key": "1000000002",
    "name": "Closed_Account",
    "lead": {
      "key": "JIRAUSER10004",
      "username": "alead",
      "name": "alead",
      "active": true,
      "displayName": "A Lead"
    },
    "leadAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "contactAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "status": "CLOSED",
    "customer": {
      "id": 615,
      "key": "CUST-1",
      "name": "Example Customer"
    },
    "global": false
  },
  {
    "id": 5377,
    "key": "1000000005",
    "name": "Example Bench Account",
    "lead": {
      "key": "JIRAUSER10004",
      "username": "alead",
      "name": "alead",
      "active": true,
      "displayName": "A Lead"
    },
    "leadAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "contactAvatar": "https://jira.example.com/secure/useravatar?avatarId=1",
    "status": "OPEN",
    "customer": {
      "id": 81,
      "key": "CUST-1",
      "name": "Example Customer"
    },
    "global": false
  }
]`

const issueAccountResp = `{
  "id": "9000002",
  "key": "HR-10001",
  "fields": {
    "project": {
      "id": "10200",
      "key": "HR",
      "name": "Operations"
    },
    "customfield_10801": {
      "self": "https://jira.example.com/rest/tempo-accounts/1/account/4250",
      "id": "4250",
      "key": "1000000003",
      "name": "Example_Project_Account"
    }
  }
}`

const workAttributeResp = `[{"id":1,"key":"_Contract_","name":"Contract","type":{"name":"Account","value":"ACCOUNT","systemType":false},"externalUrl":"/rest/tempo-rest/1.0/accounts/json/billingKeyList/{IssueKey}","required":true,"sequence":0}]`

const errMissingResp = `{"errors":{},"errorMessages":[],"reasons":[]}`

const errBadDateResp = `{
  "message": "Cannot parse \"2026-13-02\": Value 13 for monthOfYear must be in the range [1,12]",
  "status-code": 500,
  "stack-trace": "Please contact your admin passing attached Log''s referral number: 00000000-0000-0000-0000-000000000000"
}`

const fieldsResp = `[
  {"id":"summary","name":"Summary","custom":false,"schema":{"type":"string","system":"summary"}},
  {"id":"customfield_10801","name":"Account","custom":true,"schema":{"type":"com.tempoplugin.tempo-accounts:accounts.customfield","custom":"com.tempoplugin.tempo-accounts:accounts.customfield","customId":10801}},
  {"id":"customfield_10001","name":"Other","custom":true,"schema":{"type":"string","custom":"com.atlassian.jira.plugin.system.customfieldtypes:textfield","customId":10001}}
]`

func TestWorklogDecoding(t *testing.T) {
	var ws []client.Worklog
	if err := json.Unmarshal([]byte(searchResp), &ws); err != nil {
		t.Fatal(err)
	}
	if len(ws) != 3 {
		t.Fatalf("got %d worklogs", len(ws))
	}
	w := ws[1]
	if w.ID != 9100001 || w.Started != "2026-09-28 09:00:00.000" || w.Seconds != 28800 || w.BillableSeconds != 28800 ||
		w.Comment != "**ACM-2** fixed the build\nsynced the content to Stage" ||
		w.Issue.Key != "ACM-10003" || w.Issue.Summary != "Project work" ||
		w.Worker != "alice.example" || w.Account != "1000000004" {
		t.Errorf("decoded %+v", w)
	}
	var one client.Worklog
	if err := json.Unmarshal([]byte(worklogResp), &one); err != nil {
		t.Fatal(err)
	}
	if one.ID != 9100001 || one.Account != "1000000004" || one.Seconds != 28800 {
		t.Errorf("GET-one decoded %+v", one)
	}
	// A worklog without the Contract attribute decodes with an empty Account.
	var bare client.Worklog
	if err := json.Unmarshal([]byte(`{"tempoWorklogId":1,"issue":{"key":"A-1"}}`), &bare); err != nil || bare.Account != "" || bare.Issue.Key != "A-1" {
		t.Errorf("bare: %+v %v", bare, err)
	}
}

func TestSearchWorklogsBody(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, searchResp) })
	ws, err := c.SearchWorklogs(client.WorklogQuery{From: "2026-09-28", To: "2026-10-04", Workers: []string{"alice.example"}})
	if err != nil || len(ws) != 3 {
		t.Fatalf("%v %v", ws, err)
	}
	r := (*reqs)[0]
	if r.Method != "POST" || r.Path != "/rest/tempo-timesheets/4/worklogs/search" {
		t.Errorf("request %s %s", r.Method, r.Path)
	}
	want := map[string]any{"from": "2026-09-28", "to": "2026-10-04", "worker": []any{"alice.example"}}
	if got := r.json(t); !reflect.DeepEqual(got, want) { // no taskKey without issues
		t.Errorf("body %v want %v", got, want)
	}

	_, err = c.SearchWorklogs(client.WorklogQuery{From: "2026-09-28", To: "2026-10-04",
		Workers: []string{"a", "b"}, Issues: []string{"ACM-10003", "HR-10001"}})
	if err != nil {
		t.Fatal(err)
	}
	want = map[string]any{"from": "2026-09-28", "to": "2026-10-04", "worker": []any{"a", "b"},
		"taskKey": []any{"ACM-10003", "HR-10001"}}
	if got := (*reqs)[1].json(t); !reflect.DeepEqual(got, want) {
		t.Errorf("body %v want %v", got, want)
	}
}

func TestSearchWorklogsNeedsWorker(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, "[]") })
	for _, q := range []client.WorklogQuery{
		{From: "2026-01-01", To: "2026-01-02"},
		{From: "2026-01-01", To: "2026-01-02", Workers: []string{}, Issues: []string{"ACM-1"}},
	} {
		if _, err := c.SearchWorklogs(q); err == nil || !strings.Contains(err.Error(), "worker") {
			t.Errorf("%+v: err %v", q, err)
		}
	}
	if len(*reqs) != 0 {
		t.Errorf("sent %d requests", len(*reqs))
	}
}

func TestSearchWorklogsSortsAndNeverNil(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		io.WriteString(w, `[{"tempoWorklogId":9,"started":"2026-10-02 09:00:00.000"},
			{"tempoWorklogId":7,"started":"2026-10-01 09:00:00.000"},
			{"tempoWorklogId":3,"started":"2026-10-02 09:00:00.000"}]`)
	})
	ws, err := c.SearchWorklogs(client.WorklogQuery{From: "a", To: "b", Workers: []string{"u"}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, w := range ws {
		ids = append(ids, w.ID)
	}
	if !reflect.DeepEqual(ids, []int{7, 3, 9}) {
		t.Errorf("order %v", ids)
	}
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, "[]") })
	ws, err = c.SearchWorklogs(client.WorklogQuery{From: "a", To: "b", Workers: []string{"u"}})
	if err != nil || ws == nil || len(ws) != 0 {
		t.Errorf("empty: %#v %v", ws, err)
	}
}

func TestSchedule(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, scheduleResp) })
	days, err := c.Schedule("alice.example", "2026-12-21", "2026-12-27")
	if err != nil {
		t.Fatal(err)
	}
	r := (*reqs)[0]
	q, _ := url.ParseQuery(r.RawQuery)
	if r.Method != "GET" || r.Path != "/rest/tempo-core/1/user/schedule" ||
		q.Get("user") != "alice.example" || q.Get("from") != "2026-12-21" || q.Get("to") != "2026-12-27" {
		t.Errorf("request %s %s?%s", r.Method, r.Path, r.RawQuery)
	}
	want := []client.ScheduleDay{
		{Date: "2026-12-21", Type: "WORKING_DAY", RequiredSeconds: 28800},
		{Date: "2026-12-22", Type: "WORKING_DAY", RequiredSeconds: 28800},
		{Date: "2026-12-23", Type: "WORKING_DAY", RequiredSeconds: 28800},
		{Date: "2026-12-24", Type: "HOLIDAY", Holiday: "Company Christmas Eve"},
		{Date: "2026-12-25", Type: "HOLIDAY", Holiday: "1. Weihnachtstag"},
		{Date: "2026-12-26", Type: "HOLIDAY_AND_NON_WORKING_DAY", Holiday: "2. Weihnachtstag"},
		{Date: "2026-12-27", Type: "NON_WORKING_DAY"},
	}
	if !reflect.DeepEqual(days, want) {
		t.Errorf("days %+v\nwant %+v", days, want)
	}
}

func TestPeriodQueries(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) {
		if strings.Contains(r.RawQuery, "periodStartDate") {
			io.WriteString(w, periodApprovedResp)
			return
		}
		io.WriteString(w, periodOpenResp)
	})
	cur, err := c.Period("alice.example", "")
	if err != nil {
		t.Fatal(err)
	}
	r := (*reqs)[0]
	if r.Method != "GET" || r.Path != "/rest/tempo-timesheets/4/timesheet-approval/current" || r.RawQuery != "userKey=alice.example" {
		t.Errorf("current: %s %s?%s", r.Method, r.Path, r.RawQuery)
	}
	if cur["status"] != "ready_to_submit" {
		t.Errorf("current: %v", cur["status"])
	}
	past, err := c.Period("JIRAUSER1", "2026-09-24")
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery((*reqs)[1].RawQuery)
	if q.Get("userKey") != "JIRAUSER1" || q.Get("periodStartDate") != "2026-09-24" || len(q) != 2 {
		t.Errorf("past query %v", q)
	}
	if past["status"] != "approved" {
		t.Errorf("past: %v", past["status"])
	}
}

func accountsServer(t *testing.T) (*client.Client, *[]rec) {
	return newServer(t, func(r rec, w http.ResponseWriter) {
		switch {
		case r.Path == "/rest/api/2/field":
			io.WriteString(w, fieldsResp)
		case strings.HasPrefix(r.Path, "/rest/api/2/issue/"):
			io.WriteString(w, issueAccountResp)
		case r.Path == "/rest/tempo-accounts/1/account/project/10200":
			io.WriteString(w, accountsResp)
		default:
			w.WriteHeader(404)
		}
	})
}

func TestAccountsAppendsIssueAccount(t *testing.T) {
	c, reqs := accountsServer(t)
	got, err := c.Accounts("HR-10001")
	if err != nil {
		t.Fatal(err)
	}
	// OPEN project accounts sorted by key (CLOSED 1000000002 dropped), then the
	// issue's own account, which isn't a project account, appended as selected.
	want := []client.Account{
		{Key: "1000000005", Name: "Example Bench Account"},
		{Key: "HR", Name: "Leave"},
		{Key: "Sick", Name: "Absence"},
		{Key: "1000000003", Name: "Example_Project_Account", Selected: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("accounts %+v\nwant %+v", got, want)
	}
	var paths []string
	for _, r := range *reqs {
		paths = append(paths, r.Method+" "+r.Path+"?"+r.RawQuery)
	}
	wantPaths := []string{
		"GET /rest/api/2/field?",
		"GET /rest/api/2/issue/HR-10001?fields=project%2Ccustomfield_10801",
		"GET /rest/tempo-accounts/1/account/project/10200?",
	}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Errorf("requests %q\nwant %q", paths, wantPaths)
	}
}

func TestAccountsMarksSelectedInList(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		switch {
		case r.Path == "/rest/api/2/field":
			io.WriteString(w, fieldsResp)
		case strings.HasPrefix(r.Path, "/rest/api/2/issue/"):
			io.WriteString(w, `{"id":"1","key":"HR-1","fields":{"project":{"id":"10200"},"customfield_10801":{"key":"Sick","name":"Absence"}}}`)
		default:
			io.WriteString(w, accountsResp)
		}
	})
	got, err := c.Accounts("HR-1")
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	if !got[2].Selected || got[2].Key != "Sick" || got[0].Selected || got[1].Selected {
		t.Errorf("selection: %+v", got)
	}
}

func TestAccountsWithoutIssueAccountOrField(t *testing.T) {
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) {
		switch {
		case r.Path == "/rest/api/2/field":
			io.WriteString(w, fieldsResp)
		case strings.HasPrefix(r.Path, "/rest/api/2/issue/"):
			io.WriteString(w, `{"fields":{"project":{"id":"10200"},"customfield_10801":null}}`)
		default:
			io.WriteString(w, accountsResp)
		}
	})
	got, err := c.Accounts("HR-2")
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, a := range got {
		if a.Selected {
			t.Errorf("unexpected selection %+v", a)
		}
	}
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `[{"id":"summary","schema":{"type":"string"}}]`) })
	if _, err := c.Accounts("HR-2"); err == nil || !strings.Contains(err.Error(), "Account field") || len(*reqs) != 1 {
		t.Errorf("no field: %v (%d requests)", err, len(*reqs))
	}
}

func TestUserEncodesUsername(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `{"name":"j&doe","key":"JIRAUSER1"}`) })
	u, err := c.User("j&doe x")
	if err != nil || u["key"] != "JIRAUSER1" {
		t.Fatalf("%v %v", u, err)
	}
	r := (*reqs)[0]
	if r.Method != "GET" || r.Path != "/rest/api/2/user" || r.RawQuery != "username=j%26doe+x" {
		t.Errorf("request %s %s?%s", r.Method, r.Path, r.RawQuery)
	}
}

func TestTempoErrorBodies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"missing worklog: Jira shape but empty", 400, errMissingResp,
			`jira: HTTP 400: {"errors":{},"errorMessages":[],"reasons":[]}`},
		{"bad date: Tempo message field", 500, errBadDateResp,
			`jira: HTTP 500: Cannot parse "2026-13-02": Value 13 for monthOfYear must be in the range [1,12]`},
	} {
		c, _ := newServer(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(tc.status); io.WriteString(w, tc.body) })
		_, err := c.SearchWorklogs(client.WorklogQuery{From: "a", To: "b", Workers: []string{"u"}})
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %v\nwant %s", tc.name, err, tc.want)
		}
	}
}

func TestCreateWorklogBody(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `[]`) })
	b := 5400
	full := client.NewWorklog{Worker: "alice.example", OriginTaskID: "ACM-10003", Started: "2026-10-20 09:00:00.000",
		TimeSpentSeconds: 7200, BillableSeconds: &b, Comment: "**ACM-1** <done> & more",
		Attributes: client.NewContract(1, "1000000004")}
	if _, err := c.CreateWorklog(full); err != nil {
		t.Fatal(err)
	}
	r := (*reqs)[0]
	if r.Method != "POST" || r.Path != "/rest/tempo-timesheets/4/worklogs" {
		t.Errorf("request %s %s", r.Method, r.Path)
	}
	want := map[string]any{"worker": "alice.example", "originTaskId": "ACM-10003", "started": "2026-10-20 09:00:00.000",
		"timeSpentSeconds": 7200.0, "billableSeconds": 5400.0, "comment": "**ACM-1** <done> & more",
		"attributes": map[string]any{"_Contract_": map[string]any{"name": "Contract", "workAttributeId": 1.0, "value": "1000000004"}}}
	if got := r.json(t); !reflect.DeepEqual(got, want) {
		t.Errorf("full body %v\nwant %v", got, want)
	}

	min := client.NewWorklog{Worker: "w", OriginTaskID: "A-1", Started: "2026-10-20 09:30:00.000", TimeSpentSeconds: 60,
		Attributes: client.NewContract(1, "X")}
	if _, err := c.CreateWorklog(min); err != nil {
		t.Fatal(err)
	}
	body := string((*reqs)[1].Body)
	if strings.Contains(body, "billableSeconds") {
		t.Errorf("minimal body has billableSeconds: %s", body)
	}
	if !strings.Contains(body, `"comment":""`) {
		t.Errorf("minimal body: %s", body)
	}
}

func TestToWriteFromSearchFixture(t *testing.T) {
	var ws []client.Worklog
	if err := json.Unmarshal([]byte(searchResp), &ws); err != nil {
		t.Fatal(err)
	}
	n := client.ToWrite(ws[1], 7)
	b, _ := json.Marshal(n)
	var got map[string]any
	json.Unmarshal(b, &got)
	attrs := got["attributes"].(map[string]any)["_Contract_"].(map[string]any)
	if attrs["workAttributeId"] != 7.0 || attrs["value"] != "1000000004" || attrs["name"] != "Contract" {
		t.Errorf("attributes %v", attrs)
	}
	if got["worker"] != "alice.example" || got["started"] != "2026-09-28 09:00:00.000" || got["timeSpentSeconds"] != 28800.0 ||
		got["billableSeconds"] != 28800.0 || got["comment"] != ws[1].Comment {
		t.Errorf("body %s", b)
	}
	// originTaskId is the issue id, as a string.
	id, ok := got["originTaskId"].(string)
	if !ok || id == "" || id == "0" || strings.Contains(id, "ACM") {
		t.Errorf("originTaskId %v", got["originTaskId"])
	}
}

func TestWorkAttributeID(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, workAttributeResp) })
	id, err := c.WorkAttributeID()
	if err != nil || id != 1 {
		t.Fatalf("%d %v", id, err)
	}
	if r := (*reqs)[0]; r.Method != "GET" || r.Path != "/rest/tempo-core/1/work-attribute" {
		t.Errorf("request %s %s", r.Method, r.Path)
	}
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, `[{"id":2,"key":"Other"}]`) })
	if _, err := c.WorkAttributeID(); err == nil || err.Error() != "work attribute id unknown" {
		t.Errorf("not found: %v", err)
	}
}

func TestCreateWorklogDecodesArrayAndObject(t *testing.T) {
	for name, resp := range map[string]string{
		"array":  `[{"tempoWorklogId":11}]`,
		"object": `{"tempoWorklogId":11}`,
	} {
		c, _ := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, resp) })
		ws, err := c.CreateWorklog(client.NewWorklog{})
		if err != nil || len(ws) != 1 || ws[0].ID != 11 {
			t.Errorf("%s: %v %v", name, ws, err)
		}
	}
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) { w.WriteHeader(204) })
	if ws, err := c.CreateWorklog(client.NewWorklog{}); err != nil || len(ws) != 0 {
		t.Errorf("empty: %v %v", ws, err)
	}
}

func TestGetWorklog(t *testing.T) {
	c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, worklogResp) })
	w, err := c.GetWorklog(9100001)
	if err != nil {
		t.Fatal(err)
	}
	if r := (*reqs)[0]; r.Method != "GET" || r.Path != "/rest/tempo-timesheets/4/worklogs/9100001" || len(r.Body) != 0 {
		t.Errorf("request %+v", r)
	}
	if w.ID != 9100001 || w.Seconds != 28800 || w.Account != "1000000004" {
		t.Errorf("decoded %+v", w)
	}
	// a missing worklog is a 400 with an empty Jira-shaped body
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(400)
		io.WriteString(w, errMissingResp)
	})
	if _, err := c.GetWorklog(1); err == nil || err.Error() != "tempo: worklog 1 not found" {
		t.Errorf("missing worklog: %v", err)
	}
	// a 400 that says something keeps Tempo's message
	c, _ = newServer(t, func(r rec, w http.ResponseWriter) {
		w.WriteHeader(400)
		io.WriteString(w, `{"errorMessages":["bad id"]}`)
	})
	if _, err := c.GetWorklog(1); err == nil || !strings.Contains(err.Error(), "bad id") {
		t.Errorf("400 with message: %v", err)
	}
}

func TestUpdateAndDeleteWorklog(t *testing.T) {
	var one client.Worklog
	if err := json.Unmarshal([]byte(worklogResp), &one); err != nil {
		t.Fatal(err)
	}
	body := client.ToWrite(one, 1)
	for name, resp := range map[string]func(w http.ResponseWriter){
		"204":  func(w http.ResponseWriter) { w.WriteHeader(204) },
		"json": func(w http.ResponseWriter) { io.WriteString(w, `{"tempoWorklogId":9100001}`) },
	} {
		c, reqs := newServer(t, func(r rec, w http.ResponseWriter) { resp(w) })
		if err := c.UpdateWorklog(9100001, body); err != nil {
			t.Fatalf("%s update: %v", name, err)
		}
		if err := c.DeleteWorklog(9100001); err != nil {
			t.Fatalf("%s delete: %v", name, err)
		}
		put, del := (*reqs)[0], (*reqs)[1]
		if put.Method != "PUT" || put.Path != "/rest/tempo-timesheets/4/worklogs/9100001" {
			t.Errorf("%s put %s %s", name, put.Method, put.Path)
		}
		want, _ := json.Marshal(body)
		var wantM map[string]any
		json.Unmarshal(want, &wantM)
		if got := put.json(t); !reflect.DeepEqual(got, wantM) || got["timeSpentSeconds"] != 28800.0 {
			t.Errorf("%s put body %v\nwant %v", name, got, wantM)
		}
		if del.Method != "DELETE" || del.Path != "/rest/tempo-timesheets/4/worklogs/9100001" || len(del.Body) != 0 {
			t.Errorf("%s delete %+v", name, del)
		}
	}
	// a non-JSON 2xx is still an error
	c, _ := newServer(t, func(r rec, w http.ResponseWriter) { io.WriteString(w, "<html>login</html>") })
	if c.UpdateWorklog(1, body) == nil || c.DeleteWorklog(1) == nil {
		t.Error("non-JSON 2xx accepted")
	}
}
