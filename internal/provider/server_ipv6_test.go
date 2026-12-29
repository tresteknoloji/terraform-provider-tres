package provider

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// IPv6 is off unless configured (the panel turns it on; Terraform and the API do not). Turning it on
// forces a new server; lifecycle { ignore_changes = [ipv6] } keeps the existing one, as the docs say.
func TestServerIPv6DefaultAndIgnoreChanges(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	var firstID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Left out: no IPv6 is requested.
				Config: serverConfig(f, `  server_type = "TRS-1"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ipv6", "false"),
					resource.TestCheckResourceAttr(addr, "ipv6_address", ""),
					func(s *terraform.State) error {
						firstID = stateAttr(s, addr, "id")
						if b := f.lastBody(http.MethodPost, "/servers"); b["ipv6"] != false {
							return fmt.Errorf("create body ipv6 = %v, want false", b["ipv6"])
						}
						return nil
					},
				),
			},
			{
				// Turned on with ignore_changes: the existing server is kept (nothing planned).
				Config: serverConfig(f, `  server_type = "TRS-1"
  ipv6        = true
  lifecycle {
    ignore_changes = [ipv6]
  }`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
			{
				// Turned on without it: the server is replaced, and the new one asks for IPv6.
				Config: serverConfig(f, `  server_type = "TRS-1"
  ipv6        = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ipv6", "true"),
					resource.TestCheckResourceAttrSet(addr, "ipv6_address"),
					func(s *terraform.State) error {
						if id := stateAttr(s, addr, "id"); id == firstID {
							return fmt.Errorf("server %s was not replaced", id)
						}
						if b := f.lastBody(http.MethodPost, "/servers"); b["ipv6"] != true {
							return fmt.Errorf("create body ipv6 = %v, want true", b["ipv6"])
						}
						return nil
					},
				),
			},
		},
	})
}
