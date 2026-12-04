package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccTeamPermissionsAdoption(t *testing.T) {
	const team = `{"id":9007199254740993,"name":"Analysts","orgRole":"no role","projects":[{"id":20,"role":"consumer","api_secret":"must-not-enter-state"}],"projectsWithSensitiveAccess":[20]}`
	const teamWithLegacy = `{"id":9007199254740993,"name":"Analysts","orgRole":"no role","projects":[{"id":20,"role":"consumer"},{"id":30,"role":"admin"}],"projectsWithSensitiveAccess":[20,30]}`
	const expected = `teams = {
  Analysts = {
    organization_role = "no role"
    project_roles = {"20" = "consumer"}
    classified_project_ids = [20]
  }
}`
	cases := []struct {
		name  string
		rows  string
		teams string
		scope string
		err   string
	}{
		{name: "verified", rows: team, teams: expected},
		{name: "legacy permissions outside project scope", rows: teamWithLegacy, teams: expected, scope: "project_scope_ids = [20]"},
		{name: "unexpected role inside project scope", rows: teamWithLegacy, teams: expected, scope: "project_scope_ids = [20, 30]", err: "Mixpanel project role drift"},
		{name: "unexpected classified access inside scope", rows: teamWithLegacy, teams: `teams = { Analysts = { classified_project_ids = [20] } }`, scope: "project_scope_ids = [20, 30]", err: "Mixpanel classified-data access drift"},
		{name: "expected role outside scope", rows: teamWithLegacy, teams: expected, scope: "project_scope_ids = [30]", err: "Expected role outside project scope"},
		{name: "empty explicit scope", rows: team, teams: expected, scope: "project_scope_ids = []", err: "Empty project scope"},
		{name: "identity only omits comparisons", rows: team, teams: `teams = { Analysts = {} }`},
		{name: "classified comparison with managed roles omitted", rows: team, teams: `teams = { Analysts = { classified_project_ids = [20] } }`},
		{name: "missing team", teams: expected, err: "found 0"},
		{name: "ambiguous team", rows: team + `,{"id":3,"name":"Analysts","orgRole":"no role","projects":[],"projectsWithSensitiveAccess":[]}`, teams: expected, err: "found 2"},
		{name: "unexpected project role", rows: team, teams: `teams = { Analysts = { project_roles = {}, classified_project_ids = [20] } }`, err: "Mixpanel project role drift"},
		{name: "unexpected classified access", rows: team, teams: `teams = { Analysts = { project_roles = {"20" = "consumer"}, classified_project_ids = [] } }`, err: "Mixpanel classified-data access drift"},
		{name: "protected role drift", rows: team, teams: `teams = { Analysts = { protected_project_roles = {"20" = "admin"} } }`, err: "Mixpanel protected project role drift"},
		{name: "org role drift", rows: team, teams: `teams = { Analysts = { organization_role = "admin", project_roles = {"20" = "consumer"}, classified_project_ids = [20] } }`, err: "Mixpanel organization role drift"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/organizations/1/teams" {
					t.Errorf("unexpected request method/path: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"status":"ok","results":[%s]}`, test.rows)
			}))
			defer server.Close()
			step := resource.TestStep{Config: providerConfig(server.URL, `
data "mixpanel_team_permissions" "check" {
  organization_id = 1
  `+test.scope+`
  `+test.teams+`
}
output "verified_teams" { value = data.mixpanel_team_permissions.check.team_ids }
`)}
			if test.err != "" {
				step.ExpectError = regexp.MustCompile(test.err)
			} else {
				step.Check = resource.TestCheckResourceAttr("data.mixpanel_team_permissions.check", "team_ids.Analysts", "9007199254740993")
			}
			resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testProtoV6, Steps: []resource.TestStep{step}})
		})
	}
}
