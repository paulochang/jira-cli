package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
)

const h1 = 3600

func wl(id int, date, issue, comment string, secs int) client.Worklog {
	w := client.Worklog{ID: id, StartDate: date, StartTime: "09:00:00", Seconds: secs, Comment: comment}
	w.Issue.Key = issue
	return w
}

func ent(date, issue string, secs int, comment string) planEntry {
	return planEntry{Date: date, Issue: issue, Hours: hours{Seconds: secs}, Comment: comment}
}

func fillEnt(date, issue, comment string) planEntry {
	return planEntry{Date: date, Issue: issue, Hours: hours{Fill: true}, Comment: comment}
}

const day = "2026-10-20"

func in(existing ...client.Worklog) dayInput {
	return dayInput{Date: day, Required: 8 * h1, Existing: existing}
}

func TestPlanDay(t *testing.T) {
	tests := []struct {
		name      string
		in        dayInput
		entries   []planEntry
		wantErr   string
		wantHours []int // resolved seconds
		wantSkips []string
		wantWarn  string
		logged    int
	}{
		{
			name:      "cap counts existing entries on other issues",
			in:        in(wl(1, day, "ACM-9", "x", 6*h1)),
			entries:   []planEntry{ent(day, "ACM-1", 2*h1, "a")},
			wantHours: []int{2 * h1},
			logged:    6 * h1,
		},
		{
			name:      "over required is a warning",
			in:        in(wl(1, day, "ACM-9", "x", 6*h1)),
			entries:   []planEntry{ent(day, "ACM-1", 2*h1+1800, "a")},
			wantHours: []int{2*h1 + 1800},
			wantWarn:  "over the 8h required",
			logged:    6 * h1,
		},
		{
			name:    "explicit entry over a full day leaves fill nothing",
			in:      in(wl(1, day, "ACM-9", "x", 8*h1)),
			entries: []planEntry{ent(day, "ACM-1", h1, "a"), fillEnt(day, "ACM-2", "f")},
			wantErr: "day already full",
		},
		{
			name:      "non-working day with explicit hours warns",
			in:        dayInput{Date: day, Required: 0, DayType: "NON_WORKING_DAY"},
			entries:   []planEntry{ent(day, "ACM-1", h1, "a")},
			wantHours: []int{h1},
			wantWarn:  day + ": non-working day (NON_WORKING_DAY), no hours are required",
		},
		{
			name:    "fill on a non-working day is an error",
			in:      dayInput{Date: day, Required: 0, DayType: "NON_WORKING_DAY"},
			entries: []planEntry{fillEnt(day, "ACM-1", "f")},
			wantErr: "no required hours (NON_WORKING_DAY), give explicit hours instead of fill",
		},
		{
			name:      "existing on another date is not counted",
			in:        in(wl(1, "2026-10-19", "ACM-9", "x", 8*h1)),
			entries:   []planEntry{ent(day, "ACM-1", 8*h1, "a")},
			wantHours: []int{8 * h1},
		},
		{
			name:      "fill takes the remainder after other entries",
			in:        in(wl(1, day, "ACM-9", "x", 2*h1)),
			entries:   []planEntry{fillEnt(day, "ACM-1", "f"), ent(day, "ACM-2", h1, "b")},
			wantHours: []int{5 * h1, h1},
			logged:    2 * h1,
		},
		{
			name:    "two fills",
			in:      in(),
			entries: []planEntry{fillEnt(day, "ACM-1", "a"), fillEnt(day, "ACM-2", "b")},
			wantErr: "more than one fill",
		},
		{
			name:    "fill on a full day",
			in:      in(wl(1, day, "ACM-9", "x", 8*h1)),
			entries: []planEntry{fillEnt(day, "ACM-1", "f")},
			wantErr: "day already full",
		},
		{
			name:      "duplicate of existing is skipped and reported",
			in:        in(wl(7, day, "ACM-1", "did it", h1)),
			entries:   []planEntry{ent(day, "ACM-1", h1, "did it"), ent(day, "ACM-1", h1, "other")},
			wantHours: []int{h1},
			wantSkips: []string{"skip: already logged as ID 7"},
			logged:    h1,
		},
		{
			name:      "same comment with different hours is not a duplicate",
			in:        in(wl(7, day, "ACM-1", "did it", h1)),
			entries:   []planEntry{ent(day, "ACM-1", 2*h1, "did it")},
			wantHours: []int{2 * h1},
			logged:    h1,
		},
		{
			name:    "dup in plan",
			in:      in(),
			entries: []planEntry{ent(day, "ACM-1", h1, "same"), ent(day, "ACM-1", h1, "same  ")},
			wantErr: "dup-in-plan",
		},
		{
			name:      "same comment different hours in plan is fine",
			in:        in(),
			entries:   []planEntry{ent(day, "ACM-1", h1, "same"), ent(day, "ACM-1", 2*h1, "same")},
			wantHours: []int{h1, 2 * h1},
		},
		{
			name:      "empty comment matches Tempo default",
			in:        in(wl(3, day, "ACM-1", "Working on issue ACM-1", h1)),
			entries:   []planEntry{ent(day, "ACM-1", h1, "")},
			wantSkips: []string{"skip: already logged as ID 3"},
			logged:    h1,
		},
		{
			name:      "CRLF and trailing space normalise",
			in:        in(wl(4, day, "ACM-1", "line1\nline2", h1)),
			entries:   []planEntry{ent(day, "ACM-1", h1, "line1  \r\nline2 \r\n")},
			wantSkips: []string{"skip: already logged as ID 4"},
			logged:    h1,
		},
		{
			name:      "reapply: fill already applied as concrete hours is skipped",
			in:        in(wl(5, day, "ACM-2", "x", 2*h1), wl(6, day, "ACM-1", "f", 6*h1)),
			entries:   []planEntry{ent(day, "ACM-2", 2*h1, "x"), ent(day, "ACM-1", 6*h1, "f")},
			wantSkips: []string{"skip: already logged as ID 5", "skip: already logged as ID 6"},
			logged:    8 * h1,
		},
		{
			name:      "reapply: original fill form is skipped, not day already full",
			in:        in(wl(5, day, "ACM-2", "x", 2*h1), wl(6, day, "ACM-1", "f", 6*h1)),
			entries:   []planEntry{ent(day, "ACM-2", 2*h1, "x"), fillEnt(day, "ACM-1", "f")},
			wantSkips: []string{"skip: already logged as ID 5", fillSkipNote},
			logged:    8 * h1,
		},
		{
			name:      "uncommented fill skipped by existing default-comment entry",
			in:        in(wl(8, day, "ACM-1", "Working on issue ACM-1", h1)),
			entries:   []planEntry{fillEnt(day, "ACM-1", "")},
			wantSkips: []string{"fill skipped: an entry with the same issue and comment exists"},
			logged:    h1,
		},
		{
			name:      "half-hour warning",
			in:        in(),
			entries:   []planEntry{ent(day, "ACM-1", 2400, "a")},
			wantHours: []int{2400},
			wantWarn:  "not a multiple of 0.5h",
		},
		{
			name:      "empty comment warning",
			in:        in(),
			entries:   []planEntry{ent(day, "ACM-1", h1, "")},
			wantHours: []int{h1},
			wantWarn:  "empty comment",
		},
		{
			name:      "today warning",
			in:        dayInput{Date: day, Required: 8 * h1, Today: day},
			entries:   []planEntry{ent(day, "ACM-1", h1, "a")},
			wantHours: []int{h1},
			wantWarn:  "today or in the future",
		},
		{
			name:      "backfill warning",
			in:        dayInput{Date: day, Required: 8 * h1, LastBooked: "2026-10-21"},
			entries:   []planEntry{ent(day, "ACM-1", h1, "a")},
			wantHours: []int{h1},
			wantWarn:  "backfill",
		},
		{
			name: "account not allowed warns",
			in:   dayInput{Date: day, Required: 8 * h1, Allowed: map[string][]string{"ACM-1": {"A1"}}},
			entries: []planEntry{{Date: day, Issue: "ACM-1", Hours: hours{Seconds: h1},
				Comment: "a", Account: "B2"}},
			wantHours: []int{h1},
			wantWarn:  "account B2",
		},
		{
			name: "account not warned when issue not in Allowed",
			in:   dayInput{Date: day, Required: 8 * h1, Allowed: map[string][]string{"ACM-9": {"A1"}}},
			entries: []planEntry{{Date: day, Issue: "ACM-1", Hours: hours{Seconds: h1},
				Comment: "a", Account: "B2"}},
			wantHours: []int{h1},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := planDay(tc.in, tc.entries)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for _, e := range res.Resolved {
				if e.Hours.Fill {
					t.Errorf("resolved entry still fill: %+v", e)
				}
				got = append(got, e.Hours.Seconds)
			}
			if !reflect.DeepEqual(got, tc.wantHours) {
				t.Errorf("resolved hours = %v, want %v", got, tc.wantHours)
			}
			var notes []string
			for _, s := range res.Skipped {
				notes = append(notes, s.Note)
			}
			if !reflect.DeepEqual(notes, tc.wantSkips) {
				t.Errorf("skips = %v, want %v", notes, tc.wantSkips)
			}
			if res.Logged != tc.logged {
				t.Errorf("Logged = %d, want %d", res.Logged, tc.logged)
			}
			if tc.wantWarn == "" && len(res.Warnings) != 0 && tc.name != "empty comment warning" {
				t.Errorf("unexpected warnings %v", res.Warnings)
			}
			if tc.wantWarn != "" && !strings.Contains(strings.Join(res.Warnings, "\n"), tc.wantWarn) {
				t.Errorf("warnings %v lack %q", res.Warnings, tc.wantWarn)
			}
		})
	}
}

func TestFillResolvedValue(t *testing.T) {
	res, err := planDay(in(wl(1, day, "ACM-9", "x", 2*h1)), []planEntry{fillEnt(day, "ACM-1", "f")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Resolved) != 1 || res.Resolved[0].Hours != (hours{Seconds: 6 * h1}) || res.New != 6*h1 || res.Required != 8*h1 {
		t.Errorf("got %+v", res)
	}
}

func TestRequiredOn(t *testing.T) {
	sched := []client.ScheduleDay{
		{Date: "2026-10-16", Type: "WORKING_DAY", RequiredSeconds: 7 * h1},
		{Date: "2026-10-17", Type: "NON_WORKING_DAY"},
		{Date: "2026-10-19", Type: "HOLIDAY", Holiday: "X"},
	}
	tests := []struct {
		name     string
		date     string
		want     int
		wantType string
		missing  bool
	}{
		{"working day", "2026-10-16", 7 * h1, "WORKING_DAY", false},
		{"non-working day", "2026-10-17", 0, "NON_WORKING_DAY", false},
		{"holiday names the holiday", "2026-10-19", 0, "X", false},
		{"missing date is not an error", "2026-11-01", 0, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, typ, missing := requiredOn(sched, tc.date)
			if missing != tc.missing || got != tc.want || typ != tc.wantType {
				t.Errorf("got %d, %q, %v; want %d, %q, %v", got, typ, missing, tc.want, tc.wantType, tc.missing)
			}
		})
	}
}

func TestHoursJSON(t *testing.T) {
	good := []struct {
		in   string
		want hours
	}{
		{`8`, hours{Seconds: 8 * h1}},
		{`0.5`, hours{Seconds: 1800}},
		{`"fill"`, hours{Fill: true}},
	}
	for _, tc := range good {
		var h hours
		if err := json.Unmarshal([]byte(tc.in), &h); err != nil || h != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", tc.in, h, err, tc.want)
		}
	}
	for _, in := range []string{`"8"`, `true`, `0`, `-1`, `null`, `"Fill"`, `[]`} {
		var h hours
		if err := json.Unmarshal([]byte(in), &h); err == nil {
			t.Errorf("%s: want error, got %+v", in, h)
		}
	}
}

func TestHoursMarshal(t *testing.T) {
	tests := []struct {
		h    hours
		want string
	}{
		{hours{Fill: true}, `"fill"`},
		{hours{Seconds: 8 * h1}, `8`},
		{hours{Seconds: 1800}, `0.5`},
		{hours{Seconds: 1200}, `0.3333333333333333`},
	}
	for _, tc := range tests {
		b, err := json.Marshal(tc.h)
		if err != nil || string(b) != tc.want {
			t.Errorf("%+v: got %s, %v; want %s", tc.h, b, err, tc.want)
		}
		var back hours
		if tc.h.Fill {
			continue
		}
		if err := json.Unmarshal(b, &back); err != nil || back != tc.h {
			t.Errorf("round trip %+v -> %s -> %+v, %v", tc.h, b, back, err)
		}
	}
	// A whole entry keeps "fill" rather than 0.
	b, _ := json.Marshal(fillEnt(day, "ACM-1", "c"))
	if !strings.Contains(string(b), `"hours":"fill"`) {
		t.Errorf("entry json %s", b)
	}
}

func TestSecondsOf(t *testing.T) {
	if s, err := secondsOf(1.5); err != nil || s != 5400 {
		t.Errorf("1.5 -> %d, %v", s, err)
	}
	for _, h := range []float64{0, -1, 0.0001} {
		if _, err := secondsOf(h); err == nil {
			t.Errorf("%v: want error", h)
		}
	}
}

func TestNormComment(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", "Working on issue K-1"},
		{"  \r\n ", "Working on issue K-1"},
		{"a \r\nb\t\r\n", "a\nb"},
		{"  lead kept", "  lead kept"},
	}
	for _, tc := range tests {
		if got := normComment("K-1", tc.in); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDecodePlanEntries(t *testing.T) {
	arr := `[{"date":"2026-10-20","issue":"ACM-1","hours":"fill","comment":"c","billable":1.5}]`
	got, err := decodePlanEntries(strings.NewReader(arr))
	if err != nil || len(got) != 1 || !got[0].Hours.Fill || got[0].Billable == nil || *got[0].Billable != 1.5 {
		t.Fatalf("array: %+v, %v", got, err)
	}
	// A dry run object: only entries is read.
	obj := `{"entries":` + arr + `,"days":[{"x":1}],"warnings":[]}`
	if got, err := decodePlanEntries(strings.NewReader(obj)); err != nil || len(got) != 1 {
		t.Fatalf("object: %+v, %v", got, err)
	}
	// Marshalled entries feed back.
	b, _ := json.Marshal(map[string]any{"entries": got})
	if back, err := decodePlanEntries(strings.NewReader(string(b))); err != nil || !reflect.DeepEqual(back, got) {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
	for _, bad := range []string{
		`[{"date":"2026-10-20","issue":"K-1","hours":1,"comemnt":"typo"}]`,
		`[{"date":"2026-10-20","issue":"K-1","hours":"8"}]`,
		`{"days":[]}`,
		``,
		`[] []`,
	} {
		if _, err := decodePlanEntries(strings.NewReader(bad)); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
	if _, err := decodePlanEntries(strings.NewReader(`[{"date":"d","issue":"K","hours":1,"comemnt":"x"}]`)); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Errorf("unknown field error = %v", err)
	}
}

func TestPlanAll(t *testing.T) {
	sched := []client.ScheduleDay{
		{Date: "2026-10-19", Type: "WORKING_DAY", RequiredSeconds: 8 * h1},
		{Date: "2026-10-20", Type: "WORKING_DAY", RequiredSeconds: 8 * h1},
		{Date: "2026-10-21", Type: "WORKING_DAY", RequiredSeconds: 8 * h1},
	}
	ctx := planCtx{Schedule: sched, Existing: []client.Worklog{wl(1, "2026-10-19", "ACM-9", "x", 3*h1)}}
	entries := []planEntry{
		ent("2026-10-21", "ACM-1", h1, "c"),
		fillEnt("2026-10-19", "ACM-1", "f"),
		ent("2026-10-19", "ACM-2", h1, "b"),
	}
	res, err := planAll(entries, ctx)
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("%v %v", err, res.Errors)
	}
	if len(res.Days) != 2 || res.Days[0].Date != "2026-10-19" || res.Days[1].Date != "2026-10-21" {
		t.Fatalf("days = %+v", res.Days)
	}
	r := res.Resolved()
	if len(r) != 3 || r[0].Issue != "ACM-1" || r[0].Hours.Seconds != 4*h1 || r[1].Issue != "ACM-2" {
		t.Errorf("resolved = %+v", r)
	}

	// One bad day (fill on a full day) and one missing from the schedule: errors collected.
	bad := []planEntry{
		ent("2026-10-19", "ACM-1", 5*h1, "c"),
		fillEnt("2026-10-19", "ACM-2", "f"),
		ent("2026-10-22", "ACM-1", h1, "c"),
		ent("2026-10-21", "ACM-1", h1, "c"),
	}
	res, err = planAll(bad, ctx)
	if err != nil || len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "day already full") {
		t.Fatalf("errors = %v, %v", res.Errors, err)
	}
	// a date missing from the schedule warns for explicit hours and is an error for fill
	found := false
	for _, d := range res.Days {
		for _, w := range d.Warnings {
			found = found || w == "2026-10-22: no schedule in Tempo"
		}
	}
	if !found {
		t.Errorf("no 'no schedule' warning in %+v", res.Days)
	}
	res, err = planAll([]planEntry{fillEnt("2026-10-22", "ACM-1", "f")}, ctx)
	if err != nil || len(res.Errors) != 1 || res.Errors[0] != "2026-10-22: no schedule in Tempo, give explicit hours instead of fill" {
		t.Errorf("fill errors = %v, %v", res.Errors, err)
	}
	if _, err := planAll(nil, ctx); err == nil {
		t.Error("empty plan should error")
	}
}
