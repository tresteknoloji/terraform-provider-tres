package provider

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func TestProjectDataSource(t *testing.T) {
	f := newFakeAPI(t)
	// The failing lookups come first: the post-test destroy runs with the last configuration.
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      f.providerConfig() + `data "tres_project" "x" { id = 99 }`,
				ExpectError: regexp.MustCompile(`Project not found`),
			},
			{
				Config:      f.providerConfig() + `data "tres_project" "x" { name = "nope" }`,
				ExpectError: regexp.MustCompile(`Project not found`),
			},
			{
				Config: f.providerConfig() + `
data "tres_project" "x" {
  id   = 1
  name = "Default"
}
`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: f.providerConfig() + `
data "tres_project" "default" { default = true }
data "tres_project" "by_name" { name = "web" }
data "tres_project" "by_id"   { id = 3 }
data "tres_project" "by_uuid" { uuid = "9d1f0c2a-0000-4000-8000-000000000002" }
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.tres_project.default", "id", "1"),
					resource.TestCheckResourceAttr("data.tres_project.default", "name", "Default"),
					resource.TestCheckResourceAttr("data.tres_project.default", "is_default", "true"),
					resource.TestCheckResourceAttr("data.tres_project.by_name", "id", "2"),
					resource.TestCheckResourceAttr("data.tres_project.by_name", "name", "Web"),
					resource.TestCheckResourceAttr("data.tres_project.by_name", "description", "Public sites"),
					resource.TestCheckResourceAttr("data.tres_project.by_id", "name", "Staging"),
					resource.TestCheckResourceAttr("data.tres_project.by_id", "uuid", "9d1f0c2a-0000-4000-8000-000000000003"),
					resource.TestCheckResourceAttr("data.tres_project.by_uuid", "id", "2"),
					resource.TestCheckResourceAttr("data.tres_project.by_uuid", "is_default", "false"),
				),
			},
		},
	})
}

func networkConfig(f *fakeAPI, project string) string {
	return f.providerConfig() + `
data "tres_project" "web"     { name = "Web" }
data "tres_project" "staging" { name = "Staging" }

resource "tres_network" "app" {
  name = "app"
  cidr = "10.20.0.0/16"
` + project + `
}
`
}

func TestNetworkProjectID(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_network.app"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Without project_id: the default project, reported back.
				Config: networkConfig(f, ``),
				Check:  resource.TestCheckResourceAttr(addr, "project_id", "1"),
			},
			{
				// Configuring the project it already is in: nothing to do.
				Config: networkConfig(f, `project_id = 1`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionNoop),
				}},
			},
			{
				// Another project: resources cannot move, so a new network.
				Config: networkConfig(f, `project_id = data.tres_project.web.id`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "project_id", "2"),
			},
			{
				// Removing project_id from the configuration keeps the network where it is.
				Config: networkConfig(f, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Deleted outside Terraform (404) → planned again.
				PreConfig: func() { f.deleteNetworkOutside("app") },
				Config:    networkConfig(f, `project_id = data.tres_project.web.id`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
			},
			{
				// A project of another account / an unknown one: 422 invalid_project.
				Config:      networkConfig(f, `project_id = 42`),
				ExpectError: regexp.MustCompile(`invalid_project`),
			},
		},
	})
	if n := f.count(http.MethodPost, "/networks"); n != 4 {
		// create, replace (project change), re-create (deleted outside), failed create (invalid project)
		t.Fatalf("network creates = %d, want 4", n)
	}
	if b := f.lastBody(http.MethodPost, "/networks"); b["project_id"] != float64(42) {
		t.Fatalf("last create body = %v, want project_id 42", b)
	}
}
