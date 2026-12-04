package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

func TestReadOrganizationTeamPermissions(t *testing.T) {
	const secret = "do-not-retain-this-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/organizations/7/teams" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "bad request", 400)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","results":[{"id":9007199254740993,"name":"Analysts","orgRole":"member","projects":[{"id":9007199254740995,"role":"admin","token":"` + secret + `","large":{"secret":"` + secret + `"}}],"projectsWithSensitiveAccess":[9007199254740995]}]}`))
	}))
	defer server.Close()
	api := client.New(client.Config{BaseURL: server.URL})
	got, err := readOrganizationTeamPermissions(context.Background(), api, 7)
	if err != nil {
		t.Fatal(err)
	}
	team := got[9007199254740993]
	if team.ID != 9007199254740993 || team.ProjectRoles[9007199254740995] != "admin" {
		t.Fatalf("unexpected snapshot: %#v", team)
	}
	if _, ok := team.ClassifiedProjectIDs[9007199254740995]; !ok {
		t.Fatal("classified project missing")
	}
	if strings.Contains(strings.ToLower(strings.Join([]string{team.Name, team.OrganizationRole}, " ")), secret) {
		t.Fatal("secret retained")
	}
}

func TestReadOrganizationTeamPermissionsRejectsMalformed(t *testing.T) {
	cases := []string{
		`{"status":"ok","results":null}`,
		`{"status":"ok","results":[{"id":1,"name":"x","orgRole":"member","projects":null,"projectsWithSensitiveAccess":[]}]}`,
		`{"status":"ok","results":[{"id":1,"name":"x","orgRole":"member","projects":[],"projectsWithSensitiveAccess":[1,1]}]}`,
		`{"status":"ok","results":[{"id":1,"name":"x","orgRole":"member","projects":[{"id":1,"role":"admin"},{"id":1,"role":"viewer"}],"projectsWithSensitiveAccess":[]}]}`,
		`{"status":"ok","results":[{"id":1,"name":"x","orgRole":"member","projects":[],"projectsWithSensitiveAccess":[]},{"id":1,"name":"y","orgRole":"member","projects":[],"projectsWithSensitiveAccess":[]}]}`,
		`{"status":"ok","results":[],"next_page":2}`,
		`{"status":"ok","results":[],"next_cursor":"another-page"}`,
		`{"status":"ok","results":[],"total_count":1}`,
	}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
			defer s.Close()
			_, err := readOrganizationTeamPermissions(context.Background(), client.New(client.Config{BaseURL: s.URL}), 1)
			if err == nil {
				t.Fatal("expected malformed response error")
			}
		})
	}
}

func TestReadOrganizationTeamPermissionsAllowsEmpty(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","results":[],"next_page":null,"has_more":false,"total_count":0}`))
	}))
	defer s.Close()
	got, err := readOrganizationTeamPermissions(context.Background(), client.New(client.Config{BaseURL: s.URL}), 1)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, err %v", got, err)
	}
}

func TestPositiveJSONIDRequiresExactUnquotedInteger(t *testing.T) {
	for _, raw := range []string{`"12"`, `12junk`, `12.0`, `12e0`, `-12`, `0`, `9223372036854775808`} {
		t.Run(raw, func(t *testing.T) {
			if _, err := positiveJSONID([]byte(raw)); err == nil {
				t.Fatalf("accepted invalid identity %s", raw)
			}
		})
	}
	if id, err := positiveJSONID([]byte(`9007199254740993`)); err != nil || id != 9007199254740993 {
		t.Fatalf("exact large ID got %d, err %v", id, err)
	}
}

func TestReadOrganizationTeamPermissionsRedactsAPIBody(t *testing.T) {
	const private = `classified-secret-body`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, private, http.StatusForbidden)
	}))
	defer s.Close()
	_, err := readOrganizationTeamPermissions(context.Background(), client.New(client.Config{BaseURL: s.URL}), 1)
	if err == nil || strings.Contains(err.Error(), private) {
		t.Fatalf("expected redacted error, got %v", err)
	}
}
