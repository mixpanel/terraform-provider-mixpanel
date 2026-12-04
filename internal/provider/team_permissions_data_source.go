package provider

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

var _ datasource.DataSourceWithConfigure = (*TeamPermissionsDataSource)(nil)

type TeamPermissionsDataSource struct {
	client *client.Client
}

type teamPermissionsDataModel struct {
	OrganizationID  types.Int64 `tfsdk:"organization_id"`
	ProjectScopeIDs types.Set   `tfsdk:"project_scope_ids"`
	Teams           types.Map   `tfsdk:"teams"`
	TeamIDs         types.Map   `tfsdk:"team_ids"`
}

type teamPermissionExpectation struct {
	OrganizationRole      types.String `tfsdk:"organization_role"`
	ProjectRoles          types.Map    `tfsdk:"project_roles"`
	ProtectedProjectRoles types.Map    `tfsdk:"protected_project_roles"`
	ClassifiedProjectIDs  types.Set    `tfsdk:"classified_project_ids"`
}

func NewTeamPermissionsDataSource() datasource.DataSource {
	return &TeamPermissionsDataSource{}
}

func (d *TeamPermissionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_permissions"
}

func (d *TeamPermissionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Verifies the declared permissions of existing Mixpanel teams without changing them.",
		Attributes: map[string]schema.Attribute{
			"organization_id": schema.Int64Attribute{Required: true, Description: "Mixpanel organization ID."},
			"project_scope_ids": schema.SetAttribute{
				Optional: true, ElementType: types.Int64Type,
				Description: "Project IDs covered by permission comparisons. Omit for organization-wide comparisons.",
			},
			"teams": schema.MapNestedAttribute{
				Required:    true,
				Description: "Existing team lookup keyed by exact team name, with optional permission assertions.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"organization_role": schema.StringAttribute{Optional: true, Description: "Expected organization role. Omit to leave the organization role outside the comparison."},
					"project_roles": schema.MapAttribute{
						Optional: true, ElementType: types.StringType,
						Description: "Complete role inventory keyed by decimal project ID. Omit to skip comparison, or supply an empty map to assert no project roles.",
					},
					"protected_project_roles": schema.MapAttribute{
						Optional: true, ElementType: types.StringType,
						Description: "Optional roles to verify on selected project IDs while managing other project roles separately.",
					},
					"classified_project_ids": schema.SetAttribute{
						Optional: true, ElementType: types.Int64Type,
						Description: "Exact set of classified-access project IDs. Omit to skip comparison, or supply an empty set to assert no classified-data access.",
					},
				}},
			},
			"team_ids": schema.MapAttribute{
				Computed: true, ElementType: types.Int64Type,
				Description: "Verified Mixpanel team IDs keyed by team name.",
			},
		},
	}
}

func (d *TeamPermissionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	api, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected data source configuration", fmt.Sprintf("Expected a Mixpanel client, got %T.", req.ProviderData))
		return
	}
	d.client = api
}

func (d *TeamPermissionsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data teamPermissionsDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var expected map[string]teamPermissionExpectation
	resp.Diagnostics.Append(data.Teams.ElementsAs(ctx, &expected, false)...)
	var scope map[int64]struct{}
	if !data.ProjectScopeIDs.IsNull() {
		var ids []int64
		resp.Diagnostics.Append(data.ProjectScopeIDs.ElementsAs(ctx, &ids, false)...)
		scope = make(map[int64]struct{}, len(ids))
		for _, id := range ids {
			if id <= 0 {
				resp.Diagnostics.AddAttributeError(path.Root("project_scope_ids"), "Invalid project scope", "Each project ID must be positive.")
			}
			scope[id] = struct{}{}
		}
		if len(scope) == 0 {
			resp.Diagnostics.AddAttributeError(path.Root("project_scope_ids"), "Empty project scope", "Specify at least one project ID, or omit the scope.")
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	live, err := readOrganizationTeamPermissions(ctx, d.client, data.OrganizationID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Could not read Mixpanel team permissions", err.Error())
		return
	}
	byName := make(map[string][]teamPermissionSnapshot, len(live))
	for _, team := range live {
		byName[team.Name] = append(byName[team.Name], team)
	}

	verified := make(map[string]int64, len(expected))
	for name, want := range expected {
		teamPath := path.Root("teams").AtMapKey(name)
		if len(byName[name]) != 1 {
			resp.Diagnostics.AddAttributeError(teamPath, "Could not identify Mixpanel team", fmt.Sprintf("Expected one team named %q, found %d.", name, len(byName[name])))
			continue
		}
		team := byName[name][0]
		actualRoles := permissionsInProjectScope(team.ProjectRoles, scope)
		actualClassified := permissionsInProjectScope(team.ClassifiedProjectIDs, scope)
		if !want.OrganizationRole.IsNull() && want.OrganizationRole.ValueString() != team.OrganizationRole {
			resp.Diagnostics.AddAttributeError(teamPath.AtName("organization_role"), "Mixpanel organization role drift", fmt.Sprintf("Expected role %q, found %q.", want.OrganizationRole.ValueString(), team.OrganizationRole))
		}

		checkRoles := func(field string, input types.Map, exact bool) {
			if input.IsNull() {
				return
			}
			rolePath := teamPath.AtName(field)
			var expectedRoles map[string]string
			resp.Diagnostics.Append(input.ElementsAs(ctx, &expectedRoles, false)...)
			roles := make(map[int64]string, len(expectedRoles))
			for key, role := range expectedRoles {
				id, err := strconv.ParseInt(key, 10, 64)
				if err != nil || id <= 0 || strconv.FormatInt(id, 10) != key || strings.TrimSpace(role) == "" {
					resp.Diagnostics.AddAttributeError(rolePath.AtMapKey(key), "Invalid expected project role", "Use a positive decimal project ID and a non-empty role label.")
					continue
				}
				if !projectInScope(id, scope) {
					resp.Diagnostics.AddAttributeError(rolePath.AtMapKey(key), "Expected role outside project scope", "Expected project roles must belong to the configured project scope.")
					continue
				}
				roles[id] = role
				if !exact && role != actualRoles[id] {
					resp.Diagnostics.AddAttributeError(rolePath.AtMapKey(key), "Mixpanel protected project role drift", fmt.Sprintf("Expected role %q, found %q.", role, actualRoles[id]))
				}
			}
			if exact && !maps.Equal(roles, actualRoles) {
				resp.Diagnostics.AddAttributeError(rolePath, "Mixpanel project role drift", fmt.Sprintf("Expected project roles %v, found %v.", roles, actualRoles))
			}
		}
		checkRoles("project_roles", want.ProjectRoles, true)
		checkRoles("protected_project_roles", want.ProtectedProjectRoles, false)

		var inputClassified []int64
		if !want.ClassifiedProjectIDs.IsNull() {
			resp.Diagnostics.Append(want.ClassifiedProjectIDs.ElementsAs(ctx, &inputClassified, false)...)
		}
		classified := make(map[int64]struct{}, len(inputClassified))
		for _, id := range inputClassified {
			if id <= 0 {
				resp.Diagnostics.AddAttributeError(teamPath.AtName("classified_project_ids"), "Invalid classified project ID", "Every classified project ID must be positive.")
				continue
			}
			if !projectInScope(id, scope) {
				resp.Diagnostics.AddAttributeError(teamPath.AtName("classified_project_ids"), "Expected classified access outside project scope", "Expected classified access must belong to the configured project scope.")
				continue
			}
			classified[id] = struct{}{}
		}
		if !want.ClassifiedProjectIDs.IsNull() && !maps.Equal(classified, actualClassified) {
			resp.Diagnostics.AddAttributeError(teamPath.AtName("classified_project_ids"), "Mixpanel classified-data access drift", fmt.Sprintf("Expected classified project IDs %v, found %v.", classified, actualClassified))
		}
		verified[name] = team.ID
	}
	if resp.Diagnostics.HasError() {
		return
	}
	ids, diagnostics := types.MapValueFrom(ctx, types.Int64Type, verified)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.TeamIDs = ids
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func projectInScope(id int64, scope map[int64]struct{}) bool {
	_, included := scope[id]
	return scope == nil || included
}

func permissionsInProjectScope[T any](permissions map[int64]T, scope map[int64]struct{}) map[int64]T {
	if scope == nil {
		return permissions
	}
	filtered := make(map[int64]T, len(scope))
	for id := range scope {
		if permission, exists := permissions[id]; exists {
			filtered[id] = permission
		}
	}
	return filtered
}
