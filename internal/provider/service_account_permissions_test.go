package provider

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

func permissionTestServer(t *testing.T, detail, accounts, projects string, projectStatus int) (*client.Client, *[]string) {
	t.Helper()
	calls := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		calls = append(calls, r.URL.Path)
		body := ""
		switch r.URL.Path {
		case "/api/app/organizations/1/service-accounts/10":
			body = detail
		case "/api/app/organizations/1/service-accounts":
			body = accounts
		case "/organizations/1/projects/":
			body = projects
			if projectStatus != 0 {
				w.WriteHeader(projectStatus)
			}
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return client.New(client.Config{BaseURL: srv.URL, DefaultOrganizationID: "1"}), &calls
}

func serviceAccountNativeTestState(t *testing.T) tfsdk.State {
	t.Helper()
	ctx := context.Background()
	res := ServiceAccountResource{}
	schemaResp := resource.SchemaResponse{}
	res.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	state := tfsdk.State{Schema: schemaResp.Schema}
	wire, err := unwrapServiceAccount([]byte(`{"id":10,"user":100,"username":"synthetic-login","role":"prior","projects":[{"id":99,"role":"prior"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	state.Raw, err = client.RawFromWire(state.Schema.Type().TerraformType(ctx), wire, map[string]any{"organization_id": "1", "serviceaccount_id": "10"}, ServiceAccountAttrSpec())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestServiceAccountPermissionRefresh(t *testing.T) {
	const detail = `{"status":"ok","results":{"id":10,"user":100,"username":"synthetic-login"}}`
	const accounts = `{"status":"ok","results":[{"id":11,"user":101,"org_role":"owner"},{"id":10,"user":100,"org_role":"no role"}]}`
	const projects = `{"status":"ok","results":[{"id":30,"name":"synthetic project","users":[{"id":100,"role":"admin + Sensitive Access"}]},{"id":20,"users":[{"id":101,"role":"owner"},{"id":100,"role":"consumer"}]},{"id":40,"users":[]}]}`
	tests := []struct {
		name, detail, accounts, projects, role string
		status                                 int
		invalid                                bool
		count                                  int
		calls                                  int
	}{
		{name: "joined sorted literal roles", detail: detail, accounts: accounts, projects: projects, role: "no role", count: 2, calls: 3},
		{name: "no grants", detail: detail, accounts: accounts, projects: `{"status":"ok","results":[{"id":20,"users":[]}]}`, role: "no role", calls: 3},
		{name: "empty projects", detail: detail, accounts: accounts, projects: `{"status":"ok","results":[]}`, role: "no role", calls: 3},
		{name: "owner", detail: detail, accounts: `[{"id":10,"user":100,"org_role":"owner"}]`, projects: `[]`, role: "owner", calls: 3},
		{name: "admin", detail: detail, accounts: `[{"id":10,"user":100,"org_role":"admin"}]`, projects: `[]`, role: "admin", calls: 3},
		{name: "future echo", detail: `{"status":"ok","results":{"id":10,"username":"synthetic-login","role":"custom org role","projects":[{"id":20,"role":"new Literal Role"}]}}`, role: "custom org role", count: 1, calls: 1},
		{name: "malformed echo falls back", detail: `{"id":10,"user":100,"username":"synthetic-login","role":null,"projects":null}`, accounts: accounts, projects: projects, role: "no role", count: 2, calls: 3},
		{name: "missing organization role", detail: detail, accounts: `[{"id":10,"user":100}]`, invalid: true},
		{name: "missing list user", detail: detail, accounts: `[{"id":10,"org_role":"admin"}]`, invalid: true},
		{name: "detail mismatch", detail: `{"id":11}`, invalid: true},
		{name: "string detail ID", detail: `{"id":"10"}`, invalid: true},
		{name: "null detail", detail: `null`, invalid: true},
		{name: "detail user mismatch", detail: detail, accounts: `[{"id":10,"user":101,"org_role":"admin"}]`, invalid: true},
		{name: "duplicate accounts", detail: detail, accounts: `[{"id":10,"user":100,"org_role":"admin"},{"id":10,"user":100,"org_role":"admin"}]`, invalid: true},
		{name: "string account ID", detail: detail, accounts: `[{"id":"10","user":100,"org_role":"admin"}]`, invalid: true},
		{name: "fractional user ID", detail: detail, accounts: `[{"id":10,"user":100.5,"org_role":"admin"}]`, invalid: true},
		{name: "duplicate projects", detail: detail, accounts: accounts, projects: `[{"id":20,"users":[]},{"id":20,"users":[]}]`, invalid: true},
		{name: "duplicate users", detail: detail, accounts: accounts, projects: `[{"id":20,"users":[{"id":100,"role":"admin"},{"id":100,"role":"owner"}]}]`, invalid: true},
		{name: "malformed unrelated identity", detail: detail, accounts: accounts, projects: `[{"id":20,"users":[{"id":"101","role":"admin"}]}]`, invalid: true},
		{name: "missing users", detail: detail, accounts: accounts, projects: `[{"id":20}]`, invalid: true},
		{name: "missing role", detail: detail, accounts: accounts, projects: `[{"id":20,"users":[{"id":100}]}]`, invalid: true},
		{name: "null projects", detail: detail, accounts: accounts, projects: `{"status":"ok","results":null}`, invalid: true},
		{name: "project HTTP failure", detail: detail, accounts: accounts, projects: `{}`, status: 403, invalid: true},
		{name: "project API failure", detail: detail, accounts: accounts, projects: `{"status":"error","error":"synthetic failure"}`, invalid: true},
		{name: "unknown status", detail: detail, accounts: accounts, projects: `{"status":"pending","results":[]}`, invalid: true},
		{name: "paginated accounts", detail: detail, accounts: `{"status":"ok","results":[],"next_page":2}`, invalid: true},
		{name: "paginated projects", detail: detail, accounts: accounts, projects: `{"status":"ok","results":[],"has_more":true}`, invalid: true},
		{name: "truncated projects", detail: detail, accounts: accounts, projects: `{"status":"ok","results":[],"total":1}`, invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, calls := permissionTestServer(t, tt.detail, tt.accounts, tt.projects, tt.status)
			state := serviceAccountNativeTestState(t)
			resp := resource.ReadResponse{State: state}
			res := ServiceAccountResource{client: c}
			res.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() != tt.invalid {
				t.Fatalf("error=%v want %v: %v", resp.Diagnostics.HasError(), tt.invalid, resp.Diagnostics)
			}
			if tt.invalid {
				if !resp.State.Raw.Equal(state.Raw) {
					t.Fatal("failed read changed prior state")
				}
				return
			}
			if len(*calls) != tt.calls {
				t.Fatalf("calls=%v", *calls)
			}
			var role, username types.String
			var grants types.List
			if d := resp.State.GetAttribute(context.Background(), path.Root("role"), &role); d.HasError() {
				t.Fatal(d)
			}
			if d := resp.State.GetAttribute(context.Background(), path.Root("username"), &username); d.HasError() {
				t.Fatal(d)
			}
			if d := resp.State.GetAttribute(context.Background(), path.Root("projects"), &grants); d.HasError() {
				t.Fatal(d)
			}
			if role.ValueString() != tt.role || username.ValueString() != "synthetic-login" || len(grants.Elements()) != tt.count || grants.IsNull() {
				t.Fatalf("unexpected refreshed role=%q username=%q grants=%v", role.ValueString(), username.ValueString(), grants)
			}
			if tt.count == 2 {
				val, err := client.WireFromRaw(resp.State.Raw, client.AttrSpec{})
				if err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(val["projects"])
				if string(b) != `[{"id":20,"role":"consumer"},{"id":30,"role":"admin + Sensitive Access"}]` {
					t.Fatalf("unexpected joined grants %s", b)
				}
			}
		})
	}
}

func TestServiceAccountDataSourcePermissions(t *testing.T) {
	ctx := context.Background()
	c, _ := permissionTestServer(t, `{"id":10,"user":100,"username":"synthetic-login"}`, `[{"id":10,"user":100,"org_role":"owner"}]`, `[{"id":20,"users":[{"id":100,"role":"analyst"}]}]`, 0)
	d := ServiceAccountDataSource{client: c}
	schemaResp := datasource.SchemaResponse{}
	d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)
	state := tfsdk.State{Schema: schemaResp.Schema}
	var err error
	state.Raw, err = client.RawFromWire(state.Schema.Type().TerraformType(ctx), map[string]any{}, map[string]any{"organization_id": "1", "serviceaccount_id": "10"}, ServiceAccountAttrSpec())
	if err != nil {
		t.Fatal(err)
	}
	resp := datasource.ReadResponse{State: state}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: state.Schema, Raw: state.Raw}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	got, err := client.WireFromRaw(resp.State.Raw, client.AttrSpec{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got["projects"])
	if got["role"] != "owner" || string(b) != `[{"id":20,"role":"analyst"}]` {
		t.Fatalf("wrong permissions: role=%v projects=%s", got["role"], b)
	}
}

func TestServiceAccountDataSourceFailedPermissionRefresh(t *testing.T) {
	ctx := context.Background()
	c, _ := permissionTestServer(t, `{"id":10,"user":100,"username":"synthetic-login"}`, `[{"id":10,"user":100,"org_role":"owner"}]`, `{"status":"error","error":"synthetic failure"}`, 0)
	d := ServiceAccountDataSource{client: c}
	schemaResp := datasource.SchemaResponse{}
	d.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)
	state := tfsdk.State{Schema: schemaResp.Schema}
	var err error
	state.Raw, err = client.RawFromWire(state.Schema.Type().TerraformType(ctx), map[string]any{"role": "prior"}, map[string]any{"organization_id": "1", "serviceaccount_id": "10"}, ServiceAccountAttrSpec())
	if err != nil {
		t.Fatal(err)
	}
	resp := datasource.ReadResponse{State: state}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: state.Schema, Raw: state.Raw}}, &resp)
	if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(state.Raw) {
		t.Fatal("failed data-source permission read must retain prior state and report an error")
	}
}

func TestServiceAccountProjectJoinedRefresh(t *testing.T) {
	for _, tt := range []struct {
		name, accounts, projects, role string
		absent, invalid                bool
	}{
		{name: "joined exact account user", accounts: `[{"id":10,"user":100,"org_role":"no role"},{"id":11,"user":101,"org_role":"admin"}]`, projects: `[{"id":20,"users":[{"id":101,"role":"owner"},{"id":100,"role":"admin + Sensitive Access"}]}]`, role: "admin + Sensitive Access"},
		{name: "unrelated account", accounts: `[{"id":10,"user":100}]`, projects: `[{"id":20,"users":[{"id":101,"role":"owner"}]}]`, absent: true},
		{name: "revoked", accounts: `[{"id":10,"user":100}]`, projects: `[]`, absent: true},
		{name: "missing users retains grant", accounts: `[{"id":10,"user":100}]`, projects: `[{"id":20}]`, invalid: true},
		{name: "failed lookup retains grant", accounts: `[{"id":10,"user":100}]`, projects: `{"status":"error","error":"synthetic failure"}`, invalid: true},
		{name: "duplicate account retains grant", accounts: `[{"id":10,"user":100},{"id":10,"user":100}]`, projects: `[]`, invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := permissionTestServer(t, "", tt.accounts, tt.projects, 0)
			state := serviceAccountProjectTestState(t, "10:20", `{"serviceaccount_id":10,"project_id":20,"role":"prior"}`)
			resp := resource.ReadResponse{State: state}
			res := ServiceAccountProjectResource{client: c}
			res.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() != tt.invalid {
				t.Fatalf("unexpected diagnostics %v", resp.Diagnostics)
			}
			if tt.invalid {
				if !resp.State.Raw.Equal(state.Raw) {
					t.Fatal("failed association read changed state")
				}
				return
			}
			if resp.State.Raw.IsNull() != tt.absent {
				t.Fatalf("removed=%v", resp.State.Raw.IsNull())
			}
			if tt.absent {
				return
			}
			var model ServiceAccountProjectModel
			if diags := resp.State.Get(context.Background(), &model); diags.HasError() {
				t.Fatal(diags)
			}
			var payload map[string]any
			_ = json.Unmarshal([]byte(model.Payload.ValueString()), &payload)
			if payload["role"] != tt.role {
				t.Fatalf("role=%v", payload["role"])
			}
		})
	}
}

func TestServiceAccountResourcePreservesProjectOrder(t *testing.T) {
	for _, tt := range []struct {
		name, prior, expected string
		invalid               bool
	}{
		{name: "surviving order and role drift", prior: `[{"id":30,"role":"prior"},{"id":20,"role":"prior"}]`, expected: `[{"id":30,"role":"admin + Sensitive Access"},{"id":20,"role":"consumer"}]`},
		{name: "revoked grant replaced with new sorted grants", prior: `[{"id":99,"role":"prior"}]`, expected: `[{"id":20,"role":"consumer"},{"id":30,"role":"admin + Sensitive Access"}]`},
		{name: "survivor before new grant", prior: `[{"id":30,"role":"prior"},{"id":99,"role":"prior"}]`, expected: `[{"id":30,"role":"admin + Sensitive Access"},{"id":20,"role":"consumer"}]`},
		{name: "null imported projects", prior: `null`, expected: `[{"id":20,"role":"consumer"},{"id":30,"role":"admin + Sensitive Access"}]`},
		{name: "duplicate prior IDs", prior: `[{"id":30,"role":"prior"},{"id":30,"role":"prior"}]`, invalid: true},
		{name: "fractional prior ID", prior: `[{"id":20.5,"role":"prior"}]`, invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			c, _ := permissionTestServer(t, `{"id":10,"user":100,"username":"synthetic-login"}`, `[{"id":10,"user":100,"org_role":"admin"}]`, `[{"id":20,"users":[{"id":100,"role":"consumer"}]},{"id":30,"users":[{"id":100,"role":"admin + Sensitive Access"}]}]`, 0)
			state := serviceAccountNativeTestState(t)
			wire, err := unwrapServiceAccount([]byte(`{"id":10,"user":100,"username":"synthetic-login","role":"prior","projects":` + tt.prior + `}`))
			if err != nil {
				t.Fatal(err)
			}
			state.Raw, err = client.RawFromWire(state.Schema.Type().TerraformType(ctx), wire, map[string]any{"organization_id": "1", "serviceaccount_id": "10"}, ServiceAccountAttrSpec())
			if err != nil {
				t.Fatal(err)
			}
			resp := resource.ReadResponse{State: state}
			res := ServiceAccountResource{client: c}
			res.Read(ctx, resource.ReadRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() != tt.invalid {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			if tt.invalid {
				if !resp.State.Raw.Equal(state.Raw) {
					t.Fatal("invalid prior projects changed state")
				}
				return
			}
			got, err := client.WireFromRaw(resp.State.Raw, client.AttrSpec{})
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(got["projects"])
			if string(b) != tt.expected {
				t.Fatalf("projects=%s want %s", b, tt.expected)
			}
		})
	}
}

func TestPreserveServiceAccountProjectOrderIdentities(t *testing.T) {
	projectType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"id": tftypes.Number}}
	listType := tftypes.List{ElementType: projectType}
	rootType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"projects": listType}}
	actual, err := serviceAccountResponse([]byte(`[{"id":9007199254740993,"role":"owner"},{"id":9007199254740995,"role":"analyst"}]`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name                   string
		ids                    []string
		unknown, null, invalid bool
		expected               string
	}{
		{name: "exact large IDs retain reverse order", ids: []string{"9007199254740995", "9007199254740993"}, expected: `[{"id":9007199254740995,"role":"analyst"},{"id":9007199254740993,"role":"owner"}]`},
		{name: "unknown import projects", unknown: true, expected: `[{"id":9007199254740993,"role":"owner"},{"id":9007199254740995,"role":"analyst"}]`},
		{name: "null import projects", null: true, expected: `[{"id":9007199254740993,"role":"owner"},{"id":9007199254740995,"role":"analyst"}]`},
		{name: "fractional ID", ids: []string{"20.5"}, invalid: true},
		{name: "zero ID", ids: []string{"0"}, invalid: true},
		{name: "negative ID", ids: []string{"-1"}, invalid: true},
		{name: "int64 overflow", ids: []string{"9223372036854775808"}, invalid: true},
		{name: "duplicate ID", ids: []string{"9007199254740993", "9007199254740993"}, invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows := make([]tftypes.Value, 0, len(tt.ids))
			for _, id := range tt.ids {
				number, _, err := big.ParseFloat(id, 10, 256, big.ToNearestEven)
				if err != nil {
					t.Fatal(err)
				}
				rows = append(rows, tftypes.NewValue(projectType, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.Number, number)}))
			}
			projects := tftypes.NewValue(listType, rows)
			if tt.unknown {
				projects = tftypes.NewValue(listType, tftypes.UnknownValue)
			}
			if tt.null {
				projects = tftypes.NewValue(listType, nil)
			}
			prior := tftypes.NewValue(rootType, map[string]tftypes.Value{"projects": projects})
			got, err := preserveServiceAccountProjectOrder(prior, actual)
			if (err != nil) != tt.invalid {
				t.Fatalf("error=%v want invalid=%v", err, tt.invalid)
			}
			if tt.invalid {
				return
			}
			b, _ := json.Marshal(got)
			if string(b) != tt.expected {
				t.Fatalf("projects=%s want %s", b, tt.expected)
			}
		})
	}
}
