package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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
	_                        resource.ResourceWithConfigure   = (*TeamProjectRoleResource)(nil)
	_                        resource.ResourceWithImportState = (*TeamProjectRoleResource)(nil)
	ordinaryTeamProjectRoles                                  = []string{"admin", "analyst", "consumer"}
)

type TeamProjectRoleResource struct {
	client *client.Client
}

type teamProjectRoleModel struct {
	ID             types.String `tfsdk:"id"`
	OrganizationID types.Int64  `tfsdk:"organization_id"`
	TeamID         types.Int64  `tfsdk:"team_id"`
	ProjectID      types.Int64  `tfsdk:"project_id"`
	Role           types.String `tfsdk:"role"`
}

type teamProjectGrant struct {
	ID   int64  `json:"id"`
	Role string `json:"role"`
}

type teamProjectGrantTeam struct {
	ID       int64              `json:"id"`
	Projects []teamProjectGrant `json:"projects"`
}

type teamProjectGrantRequest struct {
	Teams              []teamProjectGrantTeam `json:"teams"`
	AddDefaultProjects bool                   `json:"add_default_projects"`
}

func NewTeamProjectRoleResource() resource.Resource {
	return &TeamProjectRoleResource{}
}

func (r *TeamProjectRoleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_project_role"
}

func (r *TeamProjectRoleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	identity := []planmodifier.Int64{int64planmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "Manages one built-in or custom project role for an existing Mixpanel team. Custom roles are identified by their exact display name. The separate legacy classified-access flag remains outside this resource's scope.",
		Attributes: map[string]schema.Attribute{
			"id":              schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"organization_id": schema.Int64Attribute{Required: true, PlanModifiers: identity},
			"team_id":         schema.Int64Attribute{Required: true, PlanModifiers: identity},
			"project_id":      schema.Int64Attribute{Required: true, PlanModifiers: identity},
			"role": schema.StringAttribute{
				Required: true,
				Validators: []validator.String{stringvalidator.RegexMatches(
					regexp.MustCompile(`^\S(?:.*\S)?$`),
					"must not be empty or have leading or trailing whitespace",
				)},
			},
		},
	}
}

func (r *TeamProjectRoleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *TeamProjectRoleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state teamProjectRoleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	role, _, err := r.readGrant(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Could not read Mixpanel team project role", err.Error())
		return
	}
	if role == "" {
		resp.State.RemoveResource(ctx)
		return
	}
	state.Role = types.StringValue(role)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *TeamProjectRoleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan teamProjectRoleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	role, exists, err := r.readGrant(ctx, plan)
	if err == nil && !exists {
		err = fmt.Errorf("the Mixpanel team must exist before managing a project role")
	}
	if err == nil && role != "" {
		err = fmt.Errorf("project grant already exists; import it using %s", plan.compositeID())
	}
	if err == nil {
		err = r.setRole(ctx, plan)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not create Mixpanel team project role", err.Error())
		return
	}
	plan.ID = types.StringValue(plan.compositeID())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *TeamProjectRoleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan teamProjectRoleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, exists, err := r.readGrant(ctx, plan)
	if err == nil && !exists {
		err = fmt.Errorf("the Mixpanel team must exist before managing a project role")
	}
	if err == nil && current != plan.Role.ValueString() {
		err = r.setRole(ctx, plan)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not update Mixpanel team project role", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *TeamProjectRoleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state teamProjectRoleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	role, _, err := r.readGrant(ctx, state)
	if err == nil && role != "" {
		endpoint := fmt.Sprintf("/organizations/%d/teams/%d/delete-projects/", state.OrganizationID.ValueInt64(), state.TeamID.ValueInt64())
		body := struct {
			ProjectIDs []int64 `json:"projectIds"`
		}{ProjectIDs: []int64{state.ProjectID.ValueInt64()}}
		err = r.writeAndVerify(ctx, state, endpoint, body, "")
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not revoke Mixpanel team project role", err.Error())
	}
}

func (r *TeamProjectRoleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, ":")
	if len(parts) != 3 {
		resp.Diagnostics.AddError("Invalid team project role import ID", "Use organization_id:team_id:project_id.")
		return
	}
	ids := make([]int64, 3)
	for i, part := range parts {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != part {
			resp.Diagnostics.AddError("Invalid team project role import ID", "All three IDs must be positive decimal integers.")
			return
		}
		ids[i] = id
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	for i, field := range []string{"organization_id", "team_id", "project_id"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(field), ids[i])...)
	}
}

func (m teamProjectRoleModel) compositeID() string {
	return fmt.Sprintf("%d:%d:%d", m.OrganizationID.ValueInt64(), m.TeamID.ValueInt64(), m.ProjectID.ValueInt64())
}

func (r *TeamProjectRoleResource) readGrant(ctx context.Context, model teamProjectRoleModel) (role string, teamFound bool, err error) {
	role, teamFound, err = r.readGrantSnapshot(ctx, model)
	if err != nil || role == "" || slices.Contains(ordinaryTeamProjectRoles, role) {
		return role, teamFound, err
	}
	_, found, err := lookupCustomRoleByName(ctx, r.client, strconv.FormatInt(model.ProjectID.ValueInt64(), 10), role)
	if err != nil {
		return "", teamFound, fmt.Errorf("validating observed custom project role: %w", err)
	}
	if !found {
		return "", teamFound, fmt.Errorf("the existing project role is outside this resource's scope")
	}
	return role, teamFound, nil
}

func (r *TeamProjectRoleResource) readGrantSnapshot(ctx context.Context, model teamProjectRoleModel) (role string, teamFound bool, err error) {
	teamID := model.TeamID.ValueInt64()
	projectID := model.ProjectID.ValueInt64()
	if teamID <= 0 || projectID <= 0 {
		return "", false, fmt.Errorf("team and project IDs must be positive")
	}
	teams, err := readOrganizationTeamPermissions(ctx, r.client, model.OrganizationID.ValueInt64())
	if err != nil {
		return "", false, err
	}
	team, exists := teams[teamID]
	if !exists {
		return "", false, nil
	}
	if _, classified := team.ClassifiedProjectIDs[projectID]; classified {
		return "", true, fmt.Errorf("the team has classified-data access on this project; leave the grant outside this resource")
	}
	role = team.ProjectRoles[projectID]
	return role, true, nil
}

func (r *TeamProjectRoleResource) setRole(ctx context.Context, model teamProjectRoleModel) error {
	endpoint := fmt.Sprintf("/organizations/%d/add-projects-to-teams/", model.OrganizationID.ValueInt64())
	role := model.Role.ValueString()
	if role == "" || strings.TrimSpace(role) != role {
		return fmt.Errorf("role must not be empty or have leading or trailing whitespace")
	}
	if !slices.Contains(ordinaryTeamProjectRoles, role) {
		_, found, err := lookupCustomRoleByName(ctx, r.client, strconv.FormatInt(model.ProjectID.ValueInt64(), 10), role)
		if err != nil {
			return fmt.Errorf("validating custom project role: %w", err)
		}
		if !found {
			return fmt.Errorf("role %q is neither a supported built-in role nor an existing custom role in project %d", role, model.ProjectID.ValueInt64())
		}
	}
	body := teamProjectGrantRequest{Teams: []teamProjectGrantTeam{{
		ID:       model.TeamID.ValueInt64(),
		Projects: []teamProjectGrant{{ID: model.ProjectID.ValueInt64(), Role: role}},
	}}}
	return r.writeAndVerify(ctx, model, endpoint, body, role)
}

func (r *TeamProjectRoleResource) writeAndVerify(ctx context.Context, model teamProjectRoleModel, endpoint string, body any, want string) error {
	_, writeErr := r.client.Do(ctx, "POST", endpoint, body)
	// A slow Mixpanel response can time out after the grant is committed. Verify
	// the observed role before reporting a failure or allowing a later retry.
	for attempt := 0; attempt < 5; attempt++ {
		actual, teamFound, err := r.readGrant(ctx, model)
		if err != nil {
			return err
		}
		if actual == want && (want == "" || teamFound) {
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
		return fmt.Errorf("Mixpanel returned HTTP %d and the expected project role was not observed", apiErr.StatusCode)
	}
	return fmt.Errorf("the expected project role %q was not observed after the write", want)
}
