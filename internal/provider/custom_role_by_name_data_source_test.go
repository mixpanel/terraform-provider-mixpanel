package provider

import (
	"strings"
	"testing"

	"github.com/mixpanel/terraform-provider-mixpanel/internal/client"
)

func TestDecodeCustomRoleInventory(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    int
		wantErr string
	}{
		{name: "valid enveloped list", body: `{"status":"ok","results":[{"name":"Analyst","role_id":"role-1"}]}`, want: 1},
		{name: "valid raw list", body: `[{"name":"Analyst","role_id":"role-1"}]`, want: 1},
		{name: "empty list", body: `{"status":"ok","results":[]}`, want: 0},
		{name: "null list", body: `{"status":"ok","results":null}`, wantErr: "expected a complete JSON array"},
		{name: "pagination metadata", body: `{"status":"ok","results":[{"name":"Analyst","role_id":"role-1"}],"has_more":false}`, wantErr: "pagination metadata"},
		{name: "incomplete row", body: `{"status":"ok","results":[{"name":"Analyst"}]}`, wantErr: "missing a name or role_id"},
		{name: "non-object row", body: `{"status":"ok","results":[null]}`, wantErr: "is not an object"},
		{name: "unexpected envelope error", body: `{"status":"error","error":"private response detail"}`, wantErr: "Mixpanel returned an error envelope"},
		{name: "trailing data", body: `[{"name":"Analyst","role_id":"role-1"}] {}`, wantErr: "trailing data"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeCustomRoleInventory([]byte(tt.body))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("decodeCustomRoleInventory() error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeCustomRoleInventory() error = %v", err)
			}
			if len(got) != tt.want {
				t.Fatalf("decodeCustomRoleInventory() returned %d roles, want %d", len(got), tt.want)
			}
		})
	}
}

func TestSafeCustomRoleReadErrorDoesNotExposeAPIResponse(t *testing.T) {
	err := &client.APIError{StatusCode: 403, Body: "secret response detail"}
	got := safeCustomRoleReadError(err)
	if got != "Mixpanel returned HTTP 403" {
		t.Fatalf("safeCustomRoleReadError() = %q", got)
	}
}
