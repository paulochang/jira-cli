package client_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulochang/jira-cli/internal/client"
	"github.com/paulochang/jira-cli/internal/config"
)

func sourceClient(t *testing.T, status int, body string, cfg config.Config) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	cfg.URL, cfg.APIURL, cfg.TempoURL = srv.URL, srv.URL, srv.URL
	if cfg.Email == "" {
		cfg.Email = "me@example.com"
	}
	if cfg.Token == "" {
		cfg.Token = "tok"
	}
	c, err := client.New(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const jiraHint = "jira: HTTP 401: unauthorized (check token/credentials)"

func TestAuthErrorsCarryTheCredentialSource(t *testing.T) {
	cases := map[string]struct {
		cfg  config.Config
		want string
	}{
		"env over keychain": {config.Config{TokenSource: config.SourceEnv, TokenShadows: config.SourceKeychain, EmailSource: config.SourceEnv},
			jiraHint + " (token from JIRA_TOKEN in the environment, which overrides the keychain login saved by jira login)"},
		"email differs": {config.Config{TokenSource: config.SourceKeychain, EmailSource: config.SourceEnv},
			jiraHint + " (email from JIRA_EMAIL in the environment, token from the keychain)"},
		"file":  {config.Config{TokenSource: config.SourceFile, EmailSource: config.SourceFile}, jiraHint + " (token from the config file)"},
		"stdin": {config.Config{TokenSource: config.SourceStdin, EmailSource: config.SourceFlag}, jiraHint + " (email from --email, token from stdin)"},
		"empty": {config.Config{}, jiraHint},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := sourceClient(t, 401, "", tc.cfg)
			if _, err := c.Myself(); err == nil || err.Error() != tc.want {
				t.Errorf("got %v\nwant %s", err, tc.want)
			}
		})
	}
}

func TestJira403CarriesTheSourceWithoutTheHint(t *testing.T) {
	c := sourceClient(t, 403, `{"errorMessages":["Forbidden"]}`, config.Config{TokenSource: config.SourceKeychain, EmailSource: config.SourceKeychain})
	_, err := c.Myself()
	if err == nil || err.Error() != "jira: HTTP 403: Forbidden (token from the keychain)" {
		t.Errorf("got %v", err)
	}
}

func TestTempoAuthErrorsCarryOnlyTheTempoSource(t *testing.T) {
	cfg := config.Config{TempoToken: "tt", TempoTokenSource: config.SourceKeychain, TokenSource: config.SourceEnv, EmailSource: config.SourceEnv}
	c := sourceClient(t, 401, `{"errors":[{"message":"Token is invalid"}]}`, cfg)
	err := c.DoTempo("GET", "/work-attributes", nil, nil, nil)
	want := "tempo: HTTP 401: unauthorized (check token/credentials): Token is invalid (token from the keychain, saved by jira login)"
	if err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %s", err, want)
	}
	if strings.Contains(err.Error(), "JIRA_") {
		t.Errorf("Jira source leaked into a Tempo error: %v", err)
	}
	c = sourceClient(t, 403, `{"errors":[{"message":"No"}]}`, cfg)
	err = c.DoTempo("GET", "/work-attributes", nil, nil, nil)
	if err == nil || err.Error() != "tempo: HTTP 403: No (token from the keychain, saved by jira login)" {
		t.Errorf("403: %v", err)
	}
	// and the reverse: a Jira error never names Tempo's source
	cfg.TempoTokenSource, cfg.TempoTokenShadows = config.SourceEnv, config.SourceKeychain
	c = sourceClient(t, 401, `{}`, cfg)
	if _, err := c.Myself(); err == nil || strings.Contains(err.Error(), "TEMPO") {
		t.Errorf("Tempo source leaked into a Jira error: %v", err)
	}
}

func TestOtherStatusesCarryNoSource(t *testing.T) {
	c := sourceClient(t, 500, `{"errorMessages":["boom"]}`, config.Config{TokenSource: config.SourceEnv})
	if _, err := c.Myself(); err == nil || strings.Contains(err.Error(), "token from") {
		t.Errorf("got %v", err)
	}
}
