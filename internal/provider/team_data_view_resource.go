package provider

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*TeamDataViewResource)(nil)
	_ resource.ResourceWithImportState = (*TeamDataViewResource)(nil)
)

type TeamDataViewResource struct {
	client *client.Client
}

type teamDataViewModel struct {
	ID          types.String `tfsdk:"id"`
	ProjectID   types.Int64  `tfsdk:"project_id"`
	WorkspaceID types.Int64  `tfsdk:"workspace_id"`
	TeamID      types.Int64  `tfsdk:"team_id"`
}

type teamDataViewMembershipRequest struct {
	ID         int64    `json:"id"`
	TeamIDs    []int64  `json:"team_ids"`
	UserEmails []string `json:"user_emails"`
}

func NewTeamDataViewResource() resource.Resource {
	return &TeamDataViewResource{}
}

func (*TeamDataViewResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_data_view"
}

func (*TeamDataViewResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	identity := schema.Int64Attribute{
		Required:      true,
		Validators:    []validator.Int64{int64validator.AtLeast(1)},
		PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		Description: "Manages access to one Mixpanel Data View for an existing team with project access.",
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"project_id":   identity,
			"workspace_id": identity,
			"team_id":      identity,
		},
	}
}

func (r *TeamDataViewResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	api, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected resource configuration", fmt.Sprintf("Expected a Mixpanel client, got %T.", req.ProviderData))
		return
	}
	r.client = api
}

func (r *TeamDataViewResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan teamDataViewModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	present, err := r.readGrant(ctx, plan)
	if err == nil && present {
		err = fmt.Errorf("the team already has access to this Data View; import it using %s", plan.compositeID())
	}
	if err == nil {
		err = r.writeGrant(ctx, plan, "upsert-members", true)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not grant Mixpanel Data View access", err.Error())
		return
	}
	plan.ID = types.StringValue(plan.compositeID())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *TeamDataViewResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state teamDataViewModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	present, err := r.readGrant(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Could not read Mixpanel Data View access", err.Error())
		return
	}
	if !present {
		resp.State.RemoveResource(ctx)
	}
}

func (*TeamDataViewResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// All configurable attributes require replacement.
	resp.Diagnostics.Append(resp.State.Set(ctx, req.Plan.Raw)...)
}

func (r *TeamDataViewResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state teamDataViewModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	present, err := r.readGrant(ctx, state)
	if err == nil && present {
		err = r.writeGrant(ctx, state, "delete-members", false)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not revoke Mixpanel Data View access", err.Error())
	}
}

func (*TeamDataViewResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, ":")
	fields := []string{"project_id", "workspace_id", "team_id"}
	if len(parts) != len(fields) {
		resp.Diagnostics.AddError("Invalid Data View access import ID", "Use project_id:workspace_id:team_id.")
		return
	}
	var ids [3]int64
	for i, part := range parts {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != part {
			resp.Diagnostics.AddError("Invalid Data View access import ID", "All three IDs must be positive decimal integers.")
			return
		}
		ids[i] = id
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	for i, field := range fields {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(field), ids[i])...)
	}
}

func (m teamDataViewModel) compositeID() string {
	return fmt.Sprintf("%d:%d:%d", m.ProjectID.ValueInt64(), m.WorkspaceID.ValueInt64(), m.TeamID.ValueInt64())
}

func (m teamDataViewModel) workspacePath() string {
	return fmt.Sprintf("/api/app/projects/%d/workspaces/%d", m.ProjectID.ValueInt64(), m.WorkspaceID.ValueInt64())
}

func (r *TeamDataViewResource) readGrant(ctx context.Context, m teamDataViewModel) (bool, error) {
	var view struct {
		ID        int64 `json:"id"`
		ProjectID int64 `json:"project_id"`
		Teams     []struct {
			ID int64 `json:"id"`
		} `json:"team_list"`
	}
	if err := r.client.DoUnwrap(ctx, "GET", m.workspacePath(), nil, &view); err != nil {
		// Mixpanel can return 404 for an inaccessible workspace.
		return false, err
	}
	if view.ID != m.WorkspaceID.ValueInt64() || view.ProjectID != m.ProjectID.ValueInt64() || view.Teams == nil {
		return false, fmt.Errorf("Mixpanel did not return the expected workspace and team membership list")
	}
	present := false
	seen := make(map[int64]bool, len(view.Teams))
	for _, team := range view.Teams {
		if team.ID <= 0 || seen[team.ID] {
			return false, fmt.Errorf("Mixpanel returned an invalid or duplicate team ID in the workspace")
		}
		seen[team.ID] = true
		present = present || team.ID == m.TeamID.ValueInt64()
	}
	return present, nil
}

func (r *TeamDataViewResource) writeGrant(ctx context.Context, m teamDataViewModel, action string, want bool) error {
	body := teamDataViewMembershipRequest{
		ID:         m.WorkspaceID.ValueInt64(),
		TeamIDs:    []int64{m.TeamID.ValueInt64()},
		UserEmails: []string{},
	}
	writeErr := r.client.DoUnwrap(ctx, "POST", m.workspacePath()+"/"+action, body, nil)
	// Verify even if the write timed out, since the server might have applied it.
	for attempt := 0; attempt < 5; attempt++ {
		present, err := r.readGrant(ctx, m)
		if err != nil {
			return err
		}
		if present == want {
			return nil
		}
		if attempt < 4 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	var apiErr *client.APIError
	if errors.As(writeErr, &apiErr) {
		return fmt.Errorf("Mixpanel returned HTTP %d and the expected team membership was not observed", apiErr.StatusCode)
	}
	if writeErr != nil {
		return fmt.Errorf("the expected team membership was not observed: %w", writeErr)
	}
	return fmt.Errorf("the expected team membership was not observed after the write")
}
