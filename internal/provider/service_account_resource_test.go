// Hand-written service-account lifecycle fixture. gen/crudgen.py preserves this file.

package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func TestAccServiceAccount_lifecycle(t *testing.T) {
	srv := newMockServer(t, mockOpts{enveloped: true, idField: "id", stringID: false, resultsMap: false, upsert: false, listCreate: false, createDefaults: map[string]any{"role": "no role", "projects": []any{}, "user": 100}})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6,
		Steps: []resource.TestStep{
			{
				// Create; the implicit post-apply refresh+plan asserts idempotency.
				Config: providerConfig(srv.URL, `
resource "mixpanel_service_account" "test" {
  username = "tf-acc-test"
}`),
			},
			{
				// A changed attribute must plan as the expected action.
				Config: providerConfig(srv.URL, `
resource "mixpanel_service_account" "test" {
  username = "tf-acc-renamed"
}`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("mixpanel_service_account.test", plancheck.ResourceActionReplace),
					},
				},
			},
			{
				// Import the resource and assert state round-trips through Read.
				ResourceName:                         "mixpanel_service_account.test",
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "id",
				ImportStateIdFunc:                    importIDFunc("mixpanel_service_account.test", "id", "organization_id"),
				ImportStateVerifyIgnore:              []string{"created", "creator", "creator_email", "creator_name", "expires", "last_used", "token", "user"},
			},
		},
	})
}
