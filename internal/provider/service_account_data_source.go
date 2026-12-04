// Hand-written service-account data source. gen/crudgen.py preserves this file.

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
	dsc "github.com/mixpanel/terraform-provider-mixpanel/internal/provider/datasource_service_account"
)

var (
	_ datasource.DataSource              = (*ServiceAccountDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*ServiceAccountDataSource)(nil)
)

// keep the generated data-source schema package and schema builder imported.
var _ = dschema.StringAttribute{}

// NewServiceAccountDataSource constructs the service_account data source.
func NewServiceAccountDataSource() datasource.DataSource {
	return &ServiceAccountDataSource{}
}

type ServiceAccountDataSource struct {
	client *client.Client
}

func (d *ServiceAccountDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_account"
}

func (d *ServiceAccountDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	s := dsc.ServiceAccountDataSourceSchema(ctx)
	s.Attributes["role"] = dschema.StringAttribute{Computed: true}
	s.Attributes["projects"] = dschema.ListNestedAttribute{
		Computed: true,
		NestedObject: dschema.NestedAttributeObject{Attributes: map[string]dschema.Attribute{
			"id":   dschema.Int64Attribute{Computed: true},
			"role": dschema.StringAttribute{Computed: true},
		}},
	}

	resp.Schema = s
}

func (d *ServiceAccountDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T.", req.ProviderData),
		)
		return
	}
	d.client = c
}

func (d *ServiceAccountDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	spec := ServiceAccountAttrSpec()
	projectID := d.client.OrganizationID("")
	if oid, oerr := stringAttrFromRaw(req.Config.Raw, "organization_id"); oerr == nil && oid != "" {
		projectID = d.client.OrganizationID(oid)
	}
	id, err := stringAttrFromRaw(req.Config.Raw, "serviceaccount_id")
	if err != nil {
		resp.Diagnostics.AddError("Reading service_account id", err.Error())
		return
	}
	path := strings.NewReplacer("{organization_id}", projectID, "{serviceaccount_id}", id).Replace("/api/app/organizations/{organization_id}/service-accounts/{serviceaccount_id}")
	respBody, err := d.client.Do(ctx, "GET", path, nil)
	if err != nil {
		resp.Diagnostics.AddError("Reading service_account", err.Error())
		return
	}
	wire, err := unwrapServiceAccount(respBody)
	if err != nil {
		resp.Diagnostics.AddError("Decoding service_account response", err.Error())
		return
	}
	if err := enrichServiceAccountPermissions(ctx, d.client, projectID, id, wire); err != nil {
		resp.Diagnostics.AddError("Reading service_account permissions", err.Error())
		return
	}
	extras := map[string]any{
		"serviceaccount_id": id,
	}
	if projectID != "" {
		extras["organization_id"] = projectID
	}
	schemaType := schemaTypeOfDataSource(ctx, resp.State)
	val, err := client.RawFromWire(schemaType, wire, extras, spec)
	if err != nil {
		resp.Diagnostics.AddError("Building service_account state", err.Error())
		return
	}
	resp.State.Raw = val
	_ = tftypes.Value{}
	_ = tfsdk.State{}
}
