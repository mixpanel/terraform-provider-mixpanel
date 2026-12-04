package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

func TestAccTeamProjectRole_createUpdateAndGrantOnlyRevoke(t *testing.T) {
	var mutex sync.Mutex
	role := ""
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/organizations/1/teams":
			projects := "[]"
			if role != "" {
				projects = fmt.Sprintf(`[{"id":30,"role":%q}]`, role)
			}
			fmt.Fprintf(w, `{"status":"ok","results":[{"id":20,"name":"team","orgRole":"member","projects":%s,"projectsWithSensitiveAccess":[]}]}`, projects)
		case r.Method == http.MethodPost && r.URL.Path == "/organizations/1/add-projects-to-teams/":
			var body struct {
				Teams []struct {
					ID       int64 `json:"id"`
					Projects []struct {
						ID   int64  `json:"id"`
						Role string `json:"role"`
					} `json:"projects"`
				} `json:"teams"`
				Defaults bool `json:"add_default_projects"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Teams) != 1 || body.Teams[0].ID != 20 || len(body.Teams[0].Projects) != 1 || body.Teams[0].Projects[0].ID != 30 || body.Defaults {
				t.Errorf("bad grant payload: %#v, err=%v", body, err)
				http.Error(w, "bad payload", 400)
				return
			}
			posts++
			role = body.Teams[0].Projects[0].Role
			fmt.Fprint(w, `{"status":"ok","results":{}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/organizations/1/teams/20/delete-projects/":
			var body struct {
				IDs []int64 `json:"projectIds"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.IDs) != 1 || body.IDs[0] != 30 {
				t.Errorf("bad revoke payload: %#v, err=%v", body, err)
				http.Error(w, "bad payload", 400)
				return
			}
			role = ""
			fmt.Fprint(w, `{"status":"ok","results":{}}`)
		default:
			http.Error(w, "unexpected request", 404)
		}
	}))
	defer srv.Close()
	config := func(r string) string {
		return providerConfig(srv.URL, fmt.Sprintf(`resource "mixpanel_team_project_role" "grant" {
 organization_id = 1
 team_id = 20
 project_id = 30
 role = %q
}`, r))
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testProtoV6, Steps: []resource.TestStep{
		{Config: config("analyst"), Check: resource.TestCheckResourceAttr("mixpanel_team_project_role.grant", "id", "1:20:30")},
		{Config: config("admin"), Check: resource.TestCheckResourceAttr("mixpanel_team_project_role.grant", "role", "admin")},
		{ResourceName: "mixpanel_team_project_role.grant", ImportState: true, ImportStateId: "1:20:30", ImportStateVerify: true},
	}})
	mutex.Lock()
	defer mutex.Unlock()
	if role != "" || posts != 2 {
		t.Fatalf("expected two grant writes and grant removal on destroy; role=%q posts=%d", role, posts)
	}
}

func TestAccTeamProjectRole_customRoleUpdateImportDelete(t *testing.T) {
	var mutex sync.Mutex
	role := ""
	posts := 0
	revokes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/organizations/1/teams":
			projects := "[]"
			if role != "" {
				projects = fmt.Sprintf(`[{"id":30,"role":%q}]`, role)
			}
			fmt.Fprintf(w, `{"status":"ok","results":[{"id":20,"name":"team","orgRole":"member","projects":%s,"projectsWithSensitiveAccess":[]}]}`, projects)
		case r.Method == http.MethodGet && r.URL.Path == "/api/app/projects/30/custom-roles":
			fmt.Fprint(w, `{"status":"ok","results":[{"name":"UAT Insights Reader","role_id":"custom-role-1"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/organizations/1/add-projects-to-teams/":
			var body teamProjectGrantRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Teams) != 1 || body.Teams[0].ID != 20 || len(body.Teams[0].Projects) != 1 || body.Teams[0].Projects[0].ID != 30 || body.AddDefaultProjects {
				t.Errorf("bad grant payload: %#v, err=%v", body, err)
				http.Error(w, "bad payload", 400)
				return
			}
			posts++
			role = body.Teams[0].Projects[0].Role
			fmt.Fprint(w, `{"status":"ok","results":{}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/organizations/1/teams/20/delete-projects/":
			var body struct {
				ProjectIDs []int64 `json:"projectIds"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.ProjectIDs) != 1 || body.ProjectIDs[0] != 30 {
				t.Errorf("bad revoke payload: %#v, err=%v", body, err)
				http.Error(w, "bad payload", 400)
				return
			}
			revokes++
			role = ""
			fmt.Fprint(w, `{"status":"ok","results":{}}`)
		default:
			http.Error(w, "unexpected request", 404)
		}
	}))
	defer srv.Close()
	config := func(roleName string) string {
		return providerConfig(srv.URL, fmt.Sprintf(`resource "mixpanel_team_project_role" "grant" {
 organization_id = 1
 team_id = 20
 project_id = 30
 role = %q
}`, roleName))
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testProtoV6, Steps: []resource.TestStep{
		{Config: config("analyst"), Check: resource.TestCheckResourceAttr("mixpanel_team_project_role.grant", "id", "1:20:30")},
		{
			Config: config("UAT Insights Reader"),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("mixpanel_team_project_role.grant", plancheck.ResourceActionUpdate),
			}},
			Check: resource.TestCheckResourceAttr("mixpanel_team_project_role.grant", "role", "UAT Insights Reader"),
		},
		{ResourceName: "mixpanel_team_project_role.grant", ImportState: true, ImportStateId: "1:20:30", ImportStateVerify: true},
	}})
	mutex.Lock()
	defer mutex.Unlock()
	if role != "" || posts != 2 || revokes != 1 {
		t.Fatalf("expected two role writes and one project-only revoke; role=%q posts=%d revokes=%d", role, posts, revokes)
	}
}

func TestTeamProjectRole_CustomRoleNameMustResolveExactly(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/app/projects/30/custom-roles":
			fmt.Fprint(w, `{"status":"ok","results":[{"name":"UAT Insights Reader","role_id":"custom-role-1"}]}`)
		case r.Method == http.MethodPost:
			posts.Add(1)
			t.Errorf("unverified custom role must not POST to %s", r.URL.Path)
			http.Error(w, "unexpected", 500)
		default:
			http.Error(w, "unexpected request", 404)
		}
	}))
	defer srv.Close()
	provider := TeamProjectRoleResource{client: client.New(client.Config{BaseURL: srv.URL})}
	err := provider.setRole(context.Background(), teamProjectRoleModel{
		OrganizationID: types.Int64Value(1),
		TeamID:         types.Int64Value(20),
		ProjectID:      types.Int64Value(30),
		Role:           types.StringValue("UAT Insights Readers"),
	})
	if err == nil || !strings.Contains(err.Error(), "neither a supported built-in role nor an existing custom role") {
		t.Fatalf("expected exact custom role validation to fail, got %v", err)
	}
	if posts.Load() != 0 {
		t.Fatalf("expected zero writes, got %d", posts.Load())
	}
}

func TestAccTeamProjectRole_classifiedGrantGuardMakesNoPost(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			posts.Add(1)
			t.Errorf("classified access guard must prevent POST to %s", r.URL.Path)
			http.Error(w, "unexpected", 500)
			return
		}
		fmt.Fprint(w, `{"status":"ok","results":[{"id":20,"name":"team","orgRole":"member","projects":[],"projectsWithSensitiveAccess":[30]}]}`)
	}))
	defer srv.Close()
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testProtoV6, Steps: []resource.TestStep{{
		Config: providerConfig(srv.URL, `resource "mixpanel_team_project_role" "grant" {
 organization_id = 1
 team_id = 20
 project_id = 30
 role = "analyst"
}`),
		ExpectError: regexp.MustCompile(`classified-data access`),
	}}})
	if posts.Load() != 0 {
		t.Fatalf("expected zero writes, got %d", posts.Load())
	}
}
