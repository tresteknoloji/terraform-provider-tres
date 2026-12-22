package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func serverConfig(f *fakeAPI, body string) string {
	return f.providerConfig() + `
data "tres_project" "web" { name = "Web" }

resource "tres_server" "web" {
  name       = "web-1"
  location   = "tr-ist-1"
  image      = "ubuntu-24.04"
  project_id = data.tres_project.web.id
` + body + `
}
`
}

// Custom size → in-place resize → disk shrink rejected at plan time → plan → smaller plan rejected →
// import.
func TestServerCustomSizeAndResize(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: serverConfig(f, `
  vcpu    = 2
  ram_gb  = 4
  disk_gb = 40
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "vcpu", "2"),
					resource.TestCheckResourceAttr(addr, "ram_gb", "4"),
					resource.TestCheckResourceAttr(addr, "disk_gb", "40"),
					resource.TestCheckNoResourceAttr(addr, "server_type"),
					resource.TestCheckResourceAttr(addr, "project_id", "2"),
					resource.TestCheckResourceAttr(addr, "region", "tr-ist-1"),
					resource.TestCheckResourceAttr(addr, "root_password", "generated-root-password"),
					resource.TestCheckResourceAttrSet(addr, "ipv4_address"),
					func(*terraform.State) error {
						b := f.lastBody(http.MethodPost, "/servers")
						if b["cpu"] != float64(2) || b["ram_gb"] != float64(4) || b["disk_gb"] != float64(40) || b["project_id"] != float64(2) {
							return fmt.Errorf("create body = %v", b)
						}
						if _, ok := b["server_type"]; ok {
							return fmt.Errorf("a custom size must not send server_type: %v", b)
						}
						return nil
					},
				),
			},
			{
				// Bigger custom size: resized in place.
				Config: serverConfig(f, `
  vcpu    = 4
  ram_gb  = 8
  disk_gb = 80
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "vcpu", "4"),
					resource.TestCheckResourceAttr(addr, "disk_gb", "80"),
					func(s *terraform.State) error {
						b := f.lastBody(http.MethodPost, "/servers/"+stateAttr(s, addr, "id")+"/actions/resize")
						if b["cpu"] != float64(4) || b["ram_gb"] != float64(8) || b["disk_gb"] != float64(80) {
							return fmt.Errorf("resize body = %v", b)
						}
						return nil
					},
				),
			},
			{
				// A smaller disk is rejected before anything is changed.
				Config: serverConfig(f, `
  vcpu    = 4
  ram_gb  = 8
  disk_gb = 40
`),
				ExpectError: regexp.MustCompile(`Disk cannot shrink`),
			},
			{
				// Switching to a plan with the same disk: in place.
				Config: serverConfig(f, `
  server_type = "trs-2"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "server_type", "trs-2"),
					resource.TestCheckResourceAttr(addr, "vcpu", "2"),
					resource.TestCheckResourceAttr(addr, "ram_gb", "4"),
					resource.TestCheckResourceAttr(addr, "disk_gb", "80"),
				),
			},
			{
				// A plan with a smaller disk is rejected at plan time.
				Config:      serverConfig(f, `  server_type = "TRS-1"`),
				ExpectError: regexp.MustCompile(`(?s)Disk cannot shrink.*TRS-1`),
			},
			{
				// An unknown plan is rejected at plan time.
				Config:      serverConfig(f, `  server_type = "TRS-99"`),
				ExpectError: regexp.MustCompile(`Unknown server type`),
			},
			{
				// Another spelling of the same region: no replacement, nothing to do but record it.
				Config: f.providerConfig() + `
data "tres_project" "web" { name = "Web" }

resource "tres_server" "web" {
  name        = "web-1"
  location    = "istanbul"
  image       = "ubuntu-24.04"
  project_id  = data.tres_project.web.id
  server_type = "trs-2"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				// Inputs the API does not return (or returns in another spelling) are adopted from the
				// configuration on the next apply.
				ImportStateVerifyIgnore: []string{"image", "location", "ipv4", "ipv6", "password", "root_password", "ssh_keys", "server_type"},
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 1 {
		t.Fatalf("servers created = %d, want 1 (every change was in place)", n)
	}
}

// A server created outside Terraform (e.g. in the panel) is imported with an import block: the
// configured plan, location spelling and creation-time inputs are adopted in place — no new server, no
// resize.
func TestServerImportAdoption(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	id := f.addServer(serverAPI{Name: "web-1", Status: "running", Region: "tr-ist-1", VCPU: 2, RAMGb: 4, DiskGb: 80,
		ServerType: strPtr("TRS-2"), ProjectID: int64Ptr(1), PrimaryIP: "192.0.2.10", IPv6: "2001:db8::10", MonthlyPrice: 3,
		Backup: &serverBackupAPI{Auto: true, Frequency: "weekly", Retention: 4}})
	cfg := f.providerConfig() + `
import {
  to = tres_server.web
  id = "` + id + `"
}

resource "tres_server" "web" {
  name             = "web-1"
  location         = "İstanbul"
  image            = "ubuntu-24.04"
  server_type      = "TRS-2"
  password         = "a-Strong-password-1"
  ipv6             = true
  backup_auto      = true
  backup_frequency = "weekly"
  backup_retention = 4
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", id),
					resource.TestCheckResourceAttr(addr, "server_type", "TRS-2"),
					resource.TestCheckResourceAttr(addr, "location", "İstanbul"),
					resource.TestCheckResourceAttr(addr, "project_id", "1"),
					resource.TestCheckResourceAttr(addr, "backup_frequency", "weekly"),
				),
			},
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 0 {
		t.Fatalf("servers created = %d, want 0 (the import must not force a new server)", n)
	}
	if n := f.count(http.MethodPost, "/servers/*"); n != 0 {
		t.Fatalf("server actions = %d, want 0 (nothing to resize or reschedule)", n)
	}
	if n := f.count(http.MethodPut, "/servers/*"); n != 0 {
		t.Fatalf("server updates = %d, want 0", n)
	}
}

// An admin-suspended server answers 403 server_suspended: the error is shown as is and not retried.
func TestServerSuspended(t *testing.T) {
	f := newFakeAPI(t)
	cfg := func(name string) string {
		return f.providerConfig() + `
resource "tres_server" "web" {
  name        = "` + name + `"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}
`
	}
	var puts int
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("web-1")},
			{
				PreConfig:   func() { f.setSuspended("web-1", true) },
				Config:      cfg("web-renamed"),
				ExpectError: regexp.MustCompile(`(?s)Server could not be renamed.*server_suspended`),
			},
			{
				PreConfig: func() {
					puts = f.count(http.MethodPut, "/servers/*")
					f.setSuspended("web-1", false)
				},
				Config: cfg("web-renamed"),
				Check:  resource.TestCheckResourceAttr("tres_server.web", "name", "web-renamed"),
			},
		},
	})
	if puts != 1 {
		t.Fatalf("PUT requests while suspended = %d, want exactly 1 (403 is not retried)", puts)
	}
}

// Read drops a resource only when the API says 404 — any other error fails the refresh and keeps it.
func TestServerReadKeepsStateOnErrors(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	cfg := f.providerConfig() + `
resource "tres_server" "web" {
  name        = "web-1"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					f.fail(http.MethodGet, "/servers/"+f.serverByName("web-1").api.ID, http.StatusInternalServerError, "server_error", 1)
				},
				Config:      cfg,
				ExpectError: regexp.MustCompile(`Server could not be read`),
			},
			{
				// Still in the state: nothing to do.
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionNoop),
				}},
			},
			{
				// Rate limited refreshes are retried transparently.
				PreConfig: func() { f.throttle(http.MethodGet, "/servers/"+f.serverByName("web-1").api.ID, 2) },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionNoop),
				}},
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 1 {
		t.Fatalf("servers created = %d, want 1", n)
	}
}

func TestServerConfigValidation(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: f.providerConfig() + `
resource "tres_server" "x" {
  name        = "x"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
  vcpu        = 2
  ram_gb      = 4
  disk_gb     = 40
}
`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: f.providerConfig() + `
resource "tres_server" "x" {
  name     = "x"
  location = "tr-ist-1"
  image    = "ubuntu-24.04"
  vcpu     = 2
}
`,
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: f.providerConfig() + `
resource "tres_server" "x" {
  name     = "x"
  location = "tr-ist-1"
  image    = "ubuntu-24.04"
  vcpu     = 2
  ram_gb   = 2.5
  disk_gb  = 40
}
`,
				ExpectError: regexp.MustCompile(`whole number`),
			},
		},
	})
}
