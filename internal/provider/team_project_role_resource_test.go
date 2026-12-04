package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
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
