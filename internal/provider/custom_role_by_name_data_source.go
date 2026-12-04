package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

var (
	_ datasource.DataSource              = (*CustomRoleByNameDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*CustomRoleByNameDataSource)(nil)
)

// CustomRoleByNameDataSource resolves one custom role by exact name within a project.
type CustomRoleByNameDataSource struct {
	client *client.Client
}

type customRoleByNameModel struct {
	ProjectID types.Int64  `tfsdk:"project_id"`
	Name      types.String `tfsdk:"name"`
	RoleID    types.String `tfsdk:"role_id"`
}

func NewCustomRoleByNameDataSource() datasource.DataSource {
	return &CustomRoleByNameDataSource{}
}

func (d *CustomRoleByNameDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_custom_role_by_name"
}

func (d *CustomRoleByNameDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Looks up a custom role by exact, case-sensitive name within a project. Errors if the name is missing or matches more than one role.",
		Attributes: map[string]dschema.Attribute{
			"project_id": dschema.Int64Attribute{Required: true, MarkdownDescription: "Project containing the custom role."},
			"name":       dschema.StringAttribute{Required: true, MarkdownDescription: "Exact, case-sensitive custom role name."},
			"role_id":    dschema.StringAttribute{Computed: true, MarkdownDescription: "Mixpanel identifier of the matching custom role."},
		},
	}
}

func (d *CustomRoleByNameDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Data Source Configure Type", fmt.Sprintf("Expected *client.Client, got %T.", req.ProviderData))
		return
	}
	d.client = c
}

func (d *CustomRoleByNameDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg customRoleByNameModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.ProjectID.ValueInt64() <= 0 {
		resp.Diagnostics.AddError("Invalid project_id", "project_id must be a positive integer")
		return
	}
	if cfg.Name.ValueString() == "" {
		resp.Diagnostics.AddError("Invalid custom role name", "name must not be empty")
		return
	}
	projectID := d.client.ProjectID(strconv.FormatInt(cfg.ProjectID.ValueInt64(), 10))
	roleID, found, err := lookupCustomRoleByName(ctx, d.client, projectID, cfg.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Looking up custom role", err.Error())
		return
	}
	if !found {
		resp.Diagnostics.AddError("Custom role not found", fmt.Sprintf("no custom role named %q exists in project %s", cfg.Name.ValueString(), projectID))
		return
	}

	state := customRoleByNameModel{
		ProjectID: cfg.ProjectID,
		Name:      cfg.Name,
		RoleID:    types.StringValue(roleID),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func lookupCustomRoleByName(ctx context.Context, api *client.Client, projectID, name string) (string, bool, error) {
	path := strings.NewReplacer("{project_id}", projectID).Replace("/api/app/projects/{project_id}/custom-roles")
	body, err := api.Do(ctx, "GET", path, nil)
	if err != nil {
		return "", false, fmt.Errorf("listing custom roles failed: %s", safeCustomRoleReadError(err))
	}
	roles, err := decodeCustomRoleInventory(body)
	if err != nil {
		return "", false, err
	}
	var roleID string
	matches := 0
	for _, role := range roles {
		if role["name"] != name {
			continue
		}
		id, _ := nestedID(role, "role_id")
		matches++
		roleID = id
	}
	if matches > 1 {
		return "", false, fmt.Errorf("found %d custom roles named %q in project %s", matches, name, projectID)
	}
	return roleID, matches == 1, nil
}

// decodeCustomRoleInventory accepts the same envelope and array list shape as
// collectIDsFromList, while retaining names and failing closed if any role row
// is incomplete or the response advertises pagination that this endpoint caller
// cannot follow.
func decodeCustomRoleInventory(respBody []byte) ([]map[string]any, error) {
	var outer map[string]json.RawMessage
	trimmed := strings.TrimSpace(string(respBody))
	if trimmed != "" && trimmed[0] == '{' {
		if err := json.Unmarshal(respBody, &outer); err == nil && outer["results"] != nil {
			for _, key := range []string{"next", "next_cursor", "nextCursor", "has_more", "hasMore", "cursor", "page", "page_size", "pageSize", "limit", "offset", "total", "total_count", "totalCount", "pagination"} {
				if _, exists := outer[key]; exists {
					return nil, fmt.Errorf("custom role list includes pagination metadata (%s); refusing an incomplete lookup", key)
				}
			}
		}
	}
	inner, err := client.UnwrapEnvelope(respBody)
	if err != nil {
		return nil, fmt.Errorf("Mixpanel returned an error envelope")
	}
	var rows []any
	decoder := json.NewDecoder(strings.NewReader(string(inner)))
	decoder.UseNumber()
	if err := decoder.Decode(&rows); err != nil {
		return nil, fmt.Errorf("expected a complete JSON array of custom roles: %w", err)
	}
	if rows == nil {
		return nil, fmt.Errorf("expected a complete JSON array of custom roles")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("custom role list contains trailing data")
	}
	roles := make([]map[string]any, 0, len(rows))
	for i, row := range rows {
		role, ok := row.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("custom role list item %d is not an object", i)
		}
		role = normalizeNumbers(role).(map[string]any)
		name, nameOK := role["name"].(string)
		id, idOK := nestedID(role, "role_id")
		if !nameOK || name == "" || !idOK || id == "" {
			return nil, fmt.Errorf("custom role list item %d is missing a name or role_id; refusing an incomplete lookup", i)
		}
		roles = append(roles, role)
	}
	return roles, nil
}

func safeCustomRoleReadError(err error) string {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return fmt.Sprintf("Mixpanel returned HTTP %d", apiErr.StatusCode)
	}
	return "request to Mixpanel failed; response details were omitted"
}
