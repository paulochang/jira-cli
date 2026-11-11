package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// checkServer fakes the three reads `check` makes. Every permission is
// granted except those in denied; tempoOK=false makes Tempo answer 404.
func checkServer(denied map[string]bool, tempoOK bool) func(c call, w http.ResponseWriter) {
	return func(c call, w http.ResponseWriter) {
		switch c.Path {
		case "/rest/api/2/myself":
			json.NewEncoder(w).Encode(map[string]any{"name": "jdoe", "displayName": "J Doe"})
		case "/rest/api/2/mypermissions":
			perms := map[string]any{}
			for _, cp := range capabilities() {
				if cp.perm != "" {
					perms[cp.perm] = map[string]any{"havePermission": !denied[cp.perm]}
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"permissions": perms})
		case "/rest/tempo-core/1/work-attribute":
			if !tempoOK {
				w.WriteHeader(404)
				w.Write([]byte(`{"errorMessages":["not found"]}`))
				return
			}
			w.Write([]byte(`[{"id":7,"key":"_Contract_"}]`))
		default:
			w.WriteHeader(500)
		}
	}
}

func TestCheckOutput(t *testing.T) {
	out, calls, err := runCLI(t, checkServer(map[string]bool{"CREATE_ISSUES": true}, true), "check", "--project", "ACM")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"user: jdoe (J Doe)\n", "project: ACM\n", "yes\tread issues", "no\tcreate issues\tissue create\n", "yes\tTempo: log work\ttempo log\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	for _, c := range calls {
		if c.Method != "GET" {
			t.Errorf("check sent %s %s; it must only read", c.Method, c.Path)
		}
		if c.Path == "/rest/api/2/mypermissions" && !strings.Contains(c.RawQuery, "projectKey=ACM") {
			t.Errorf("mypermissions query = %q", c.RawQuery)
		}
	}
}

func TestCheckTempoUnavailable(t *testing.T) {
	out, _, err := runCLI(t, checkServer(nil, false), "check")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no\tTempo: log work") || !strings.Contains(out, "yes\tcomment") || !strings.Contains(out, "tempo: ") {
		t.Errorf("stdout:\n%s", out)
	}
	if !strings.Contains(out, "project: none given") {
		t.Errorf("stdout:\n%s", out)
	}
}

func TestCheckJSONKeepsDenied(t *testing.T) {
	out, _, err := runCLI(t, checkServer(map[string]bool{"ASSIGN_ISSUES": true}, true), "check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	// macos/JiraSetup.swift decodes these fields; keep them stable.
	for _, want := range []string{`{"name":"assign","commands":"issue assign","allowed":false}`, `"user":"jdoe"`, `"displayName":"J Doe"`, `"capabilities":[`} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %s: %s", want, out)
		}
	}
}

func TestCheckTokenStdinUsesThatToken(t *testing.T) {
	withStdin(t, "candidate\n")
	_, calls, err := runCLI(t, checkServer(nil, true), "check", "--token-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) == 0 || calls[0].Header.Get("Authorization") != "Bearer candidate" {
		t.Errorf("calls = %+v", calls)
	}
}
