// Hand-written service-account resource. gen/crudgen.py preserves this file.
//
// `expires` is user-settable (Optional+Computed with
// RequiresReplace — the API has no update verb) and validated at plan time
// against the exact server format %Y-%m-%dT%H:%M:%SZ (see
// validateServiceAccountExpires in analytics_validate.go and the paired
// OutputOnlyAttrs change in service_account_spec.go). Re-apply if regenerating.

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
	rsc "github.com/mixpanel/terraform-provider-mixpanel/internal/provider/resource_service_account"
)

var (
	_ resource.Resource                   = (*ServiceAccountResource)(nil)
	_ resource.ResourceWithConfigure      = (*ServiceAccountResource)(nil)
	_ resource.ResourceWithImportState    = (*ServiceAccountResource)(nil)
	_ resource.ResourceWithValidateConfig = (*ServiceAccountResource)(nil)
)

// keep the generated schema package and schema builder imported.
var _ = schema.StringAttribute{}

// keep the types package imported (used by nested schema overrides).
var _ = types.NumberType

// NewServiceAccountResource constructs the service_account resource.
func NewServiceAccountResource() resource.Resource {
	return &ServiceAccountResource{}
}

type ServiceAccountResource struct {
	client *client.Client
}

func (r *ServiceAccountResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_account"
}

func (r *ServiceAccountResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	s := rsc.ServiceAccountResourceSchema(ctx)
	// `expires` is writable on create (webapp create_service_account accepts an
	// optional expiration); the generated schema marked it Computed-only. Make
	// it settable and replace-on-change like every other attribute (the API has
	// no update verb).
	s.Attributes["expires"] = schema.StringAttribute{
		Optional: true,
		Computed: true,
		MarkdownDescription: "Expiration timestamp in the exact format `2006-01-02T15:04:05Z` " +
			"(UTC, trailing `Z`, no sub-seconds, no timezone offset). Leave unset for a non-expiring account.",
	}
	requireReplace(s.Attributes, "expires", "organization_id", "projects", "role", "serviceaccount_id", "username")
	stabilizeComputed(s.Attributes)
	resp.Schema = s
}

// ValidateConfig checks the `expires` format at plan time: the API rejects
// anything but %Y-%m-%dT%H:%M:%SZ exactly (no milliseconds, no offsets —
// webapp/app_api/organizations/service_accounts/views.py).
func (r *ServiceAccountResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var expires types.String
	d := req.Config.GetAttribute(ctx, path.Root("expires"), &expires)
	resp.Diagnostics.Append(d...)
	if d.HasError() || expires.IsNull() || expires.IsUnknown() {
		return
	}
	for _, problem := range validateServiceAccountExpires(expires.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("expires"), "Invalid service account expiration", problem)
	}
}

func (r *ServiceAccountResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T.", req.ProviderData),
		)
		return
	}
	r.client = c
}

// projectID resolves the project from the service_account project_id attribute (if any)
// falling back to the provider default.
func (r *ServiceAccountResource) projectID(ctx context.Context, raw tftypes.Value) (string, error) {
	oid, err := stringAttrFromRaw(raw, "organization_id")
	if err == nil && oid != "" {
		return r.client.OrganizationID(oid), nil
	}
	return r.client.OrganizationID(""), nil
}

func (r *ServiceAccountResource) collectionPath(projectID string) string {
	return strings.NewReplacer("{organization_id}", projectID).Replace("/api/app/organizations/{organization_id}/service-accounts")
}

func (r *ServiceAccountResource) instancePath(projectID, id string) string {
	return strings.NewReplacer("{organization_id}", projectID, "{serviceaccount_id}", id).Replace("/api/app/organizations/{organization_id}/service-accounts/{serviceaccount_id}")
}

func (r *ServiceAccountResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	spec := ServiceAccountAttrSpec()
	projectID, err := r.projectID(ctx, req.Plan.Raw)
	if err != nil {
		resp.Diagnostics.AddError("Resolving project_id", err.Error())
		return
	}
	body, err := client.WireFromRawForCreate(req.Plan.Raw, spec)
	if err != nil {
		resp.Diagnostics.AddError("Encoding service_account request", err.Error())
		return
	}
	respBody, err := r.client.Do(ctx, "POST", r.collectionPath(projectID), body)
	if err != nil {
		resp.Diagnostics.AddError("Creating service_account", err.Error())
		return
	}
	wire, err := unwrapServiceAccount(respBody)
	if err != nil {
		resp.Diagnostics.AddError("Decoding service_account response", err.Error())
		return
	}
	id := idForServiceAccount(wire)
	r.writeServiceAccountState(ctx, &resp.State, &resp.Diagnostics, client.MergeApply, req.Plan.Raw, wire, projectID, id)
}

func (r *ServiceAccountResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	projectID, err := r.projectID(ctx, req.State.Raw)
	if err != nil {
		resp.Diagnostics.AddError("Resolving project_id", err.Error())
		return
	}
	id, err := stringAttrFromRaw(req.State.Raw, "id")
	if err != nil {
		resp.Diagnostics.AddError("Reading service_account id", err.Error())
		return
	}
	respBody, err := r.client.Do(ctx, "GET", r.instancePath(projectID, id), nil)
	if err != nil {
		if apiErr, ok := err.(*client.APIError); ok && apiErr.StatusCode == 404 {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Reading service_account", err.Error())
		return
	}
	wire, err := unwrapServiceAccount(respBody)
	if err != nil {
		resp.Diagnostics.AddError("Decoding service_account response", err.Error())
		return
	}
	if err := enrichServiceAccountPermissions(ctx, r.client, projectID, id, wire); err != nil {
		resp.Diagnostics.AddError("Reading service_account permissions", err.Error())
		return
	}
	orderedProjects, err := preserveServiceAccountProjectOrder(req.State.Raw, wire["projects"])
	if err != nil {
		resp.Diagnostics.AddError("Reading service_account project order", err.Error())
		return
	}
	wire["projects"] = orderedProjects
	// Wire-preferred refresh (client.MergeRead): the API response wins for every
	// attribute it carries, so out-of-band edits become visible to `terraform
	// plan` as drift. The prior state is the merge base only for attributes the
	// GET omits (fields the API never echoes back, write-only secrets, spread
	// attributes) — those are preserved instead of being clobbered to null.
	r.writeServiceAccountState(ctx, &resp.State, &resp.Diagnostics, client.MergeRead, req.State.Raw, wire, projectID, id)
}

func (r *ServiceAccountResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// service_account has no update operation in the API (create/read/delete only). Every
	// user-settable attribute is marked RequiresReplace in Schema (via the
	// requireReplace helper), so a changed attribute is planned as a replacement
	// and this method is never reached for a real diff. It remains as a defensive
	// backstop: fail loudly rather than silently copy the plan into state (which
	// would report success while leaving the server unchanged).
	resp.Diagnostics.AddError(
		"service_account does not support in-place update",
		"This resource's API has no update operation; changing an attribute replaces the resource. "+
			"Reaching this error is unexpected (attributes are marked RequiresReplace) — please report it.",
	)
}

func (r *ServiceAccountResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	projectID, err := r.projectID(ctx, req.State.Raw)
	if err != nil {
		resp.Diagnostics.AddError("Resolving project_id", err.Error())
		return
	}
	id, err := stringAttrFromRaw(req.State.Raw, "id")
	if err != nil {
		resp.Diagnostics.AddError("Reading service_account id", err.Error())
		return
	}
	// DELETE may return a JSON body (Mixpanel convention); Do tolerates it.
	if _, err := r.client.Do(ctx, "DELETE", r.instancePath(projectID, id), nil); err != nil {
		if apiErr, ok := err.(*client.APIError); ok && apiErr.StatusCode == 404 {
			return
		}
		resp.Diagnostics.AddError("Deleting service_account", err.Error())
		return
	}
}

func (r *ServiceAccountResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf("expected import ID in the form \"organization_id:<id>\", got %q", req.ID),
		)
		return
	}
	setImportID(ctx, &resp.State, &resp.Diagnostics, "organization_id", parts[0], "int64")
	setImportID(ctx, &resp.State, &resp.Diagnostics, "id", parts[1], "int64")
}

// writeServiceAccountState turns an unwrapped API body into resource state. On
// create/update (client.MergeApply, base = req.Plan.Raw) config-supplied values
// are preserved verbatim; on read (client.MergeRead, base = req.State.Raw) the
// API response wins wherever it carries a field, so drift is refreshed into
// state. See client.RawFromWireMerged for the exact merge semantics.
func (r *ServiceAccountResource) writeServiceAccountState(ctx context.Context, state *tfsdk.State, diags *diagAppender, mode client.MergeMode, base tftypes.Value, wire map[string]any, projectID, id string) {
	extras := map[string]any{
		"id": id,
	}
	if projectID != "" {
		extras["organization_id"] = projectID
	}
	extras["serviceaccount_id"] = id
	schemaType := state.Schema.Type().TerraformType(ctx)
	val, err := client.RawFromWireMerged(schemaType, mode, base, wire, extras, ServiceAccountAttrSpec())
	if err != nil {
		diags.AddError("Building service_account state", err.Error())
		return
	}
	state.Raw = val
}

// idForServiceAccount extracts the identity value from an unwrapped response body.
func idForServiceAccount(wire map[string]any) string {
	if v, ok := client.IDFromWire(wire, "id"); ok {
		return v
	}
	if v, ok := nestedID(wire, "id"); ok {
		return v
	}
	return ""
}

// unwrapServiceAccount unwraps the API envelope (when enveloped) and returns the body map.
func unwrapServiceAccount(respBody []byte) (map[string]any, error) {
	value, err := serviceAccountResponse(respBody)
	if err != nil {
		return nil, err
	}
	wire, ok := value.(map[string]any)
	if !ok || wire == nil {
		return nil, fmt.Errorf("expected a service-account detail object")
	}
	return wire, nil
}
