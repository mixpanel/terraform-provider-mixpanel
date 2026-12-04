package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

func TestTeamDataViewWritesTargetOnly(t *testing.T) {
	const base = "/api/app/projects/11/workspaces/22"
	const teamID int64 = 9007199254740993
	var teamPresent atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			if req.URL.Path != base {
				t.Errorf("unexpected GET path: %s", req.URL.Path)
			}
			target := ""
			if teamPresent.Load() {
				target = fmt.Sprintf(",{\"id\":%d}", teamID)
			}
			fmt.Fprintf(w, `{"status":"ok","results":{"id":22,"project_id":11,"team_list":[{"id":44}%s]}}`, target)
		case http.MethodPost:
			var body teamDataViewMembershipRequest
			err := json.NewDecoder(req.Body).Decode(&body)
			if err != nil || body.ID != 22 || !slices.Equal(body.TeamIDs, []int64{teamID}) || body.UserEmails == nil || len(body.UserEmails) != 0 {
				t.Errorf("expected only the requested team, got %+v, err %v", body, err)
				http.Error(w, "invalid membership payload", http.StatusBadRequest)
				return
			}
			switch req.URL.Path {
			case base + "/upsert-members":
				teamPresent.Store(true)
			case base + "/delete-members":
				teamPresent.Store(false)
			default:
				t.Errorf("unexpected POST path: %s", req.URL.Path)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method: %s", req.Method)
		}
	}))
	defer server.Close()

	api := TeamDataViewResource{client: client.New(client.Config{BaseURL: server.URL})}
	model := teamDataViewModel{
		ProjectID: types.Int64Value(11), WorkspaceID: types.Int64Value(22), TeamID: types.Int64Value(teamID),
	}
	ctx := context.Background()
	if err := api.writeGrant(ctx, model, "upsert-members", true); err != nil {
		t.Fatal(err)
	}
	if err := api.writeGrant(ctx, model, "delete-members", false); err != nil {
		t.Fatal(err)
	}
	model.TeamID = types.Int64Value(44)
	if present, err := api.readGrant(ctx, model); err != nil || !present {
		t.Fatalf("existing grant missing: present=%v, err=%v", present, err)
	}
}

func TestTeamDataViewReadRejectsIncompleteMembership(t *testing.T) {
	for _, result := range []string{
		`{"id":22,"project_id":11}`,
		`{"id":22,"project_id":11,"team_list":[{"id":44},{"id":44}]}`,
		`{"id":23,"project_id":11,"team_list":[]}`,
	} {
		t.Run(result, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"status":"ok","results":%s}`, result)
			}))
			defer server.Close()
			api := TeamDataViewResource{client: client.New(client.Config{BaseURL: server.URL})}
			model := teamDataViewModel{
				ProjectID: types.Int64Value(11), WorkspaceID: types.Int64Value(22), TeamID: types.Int64Value(33),
			}
			if _, err := api.readGrant(context.Background(), model); err == nil {
				t.Fatal("expected a workspace membership read error")
			}
		})
	}
}
