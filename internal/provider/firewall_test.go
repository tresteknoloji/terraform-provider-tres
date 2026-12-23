package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const testFirewalls = `
resource "tres_firewall" "web" {
  name = "web"
  rule = [
    { protocol = "tcp", port = "443" },
    { action = "deny", protocol = "any", priority = 9999 },
  ]
}

resource "tres_firewall" "admin" {
  name = "admin"
  rule = [{ protocol = "tcp", port = "22", source = "203.0.113.0/24" }]
}
`

func serverFirewallConfig(f *fakeAPI, name, firewall, extra string) string {
	return f.providerConfig() + testFirewalls + fmt.Sprintf(`
resource "tres_server" "web" {
  name        = %q
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
%s
}
%s`, name, firewall, extra)
}

// putBody — the last PUT /servers/{id} (or /load-balancers/{id}) body.
func putBody(f *fakeAPI, s *terraform.State, collection, address string) map[string]any {
	return f.lastBody(http.MethodPut, "/"+collection+"/"+stateAttr(s, address, "id"))
}

// expectPut — the last PUT body is exactly want (a nil value: an explicit JSON null).
func expectPut(f *fakeAPI, collection, address string, want map[string]any) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		b := putBody(f, s, collection, address)
		if len(b) != len(want) {
			return fmt.Errorf("PUT body = %v, want %v", b, want)
		}
		for k, v := range want {
			if got, ok := b[k]; !ok || got != v {
				return fmt.Errorf("PUT body = %v, want %v", b, want)
			}
		}
		return nil
	}
}

// firewallIDKnown — the planned firewall_id is known (not "(known after apply)") and matches re.
func firewallIDKnown(address string, re string) plancheck.PlanCheck {
	return plancheck.ExpectKnownValue(address, tfjsonpath.New("firewall_id"), knownvalue.StringRegexp(regexp.MustCompile(re)))
}

const uuidRE = `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`

func TestServerFirewall(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	var puts int
	countPuts := func() { puts = f.count(http.MethodPut, "/servers/*") }
	noPut := func(*terraform.State) error {
		if n := f.count(http.MethodPut, "/servers/*"); n != puts {
			return fmt.Errorf("PUT /servers/{id} sent %d time(s), want none", n-puts)
		}
		return nil
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Applied at creation.
				Config: serverFirewallConfig(f, "web-1", `  firewall_id = tres_firewall.web.id`, ``),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.web", "id"),
					resource.TestCheckResourceAttr(addr, "networks.#", "0"),
					func(s *terraform.State) error {
						fw := stateAttr(s, "tres_firewall.web", "id")
						if b := f.lastBody(http.MethodPost, "/servers"); b["firewall_id"] != fw {
							return fmt.Errorf("create body = %v, want firewall_id %s", b, fw)
						}
						if got := f.serverFirewall("web-1"); got != fw {
							return fmt.Errorf("server firewall = %q, want %s", got, fw)
						}
						return nil
					},
				),
			},
			{
				// The firewall reports where it is applied; the data sources too. Nothing to change.
				Config: serverFirewallConfig(f, "web-1", `  firewall_id = tres_firewall.web.id`, `
data "tres_firewall" "web" {
  id         = tres_firewall.web.id
  depends_on = [tres_server.web]
}

data "tres_server" "web" {
  id = tres_server.web.id
}
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_firewall.web", "server_ids.#", "1"),
					resource.TestCheckResourceAttrPair("tres_firewall.web", "server_ids.0", addr, "id"),
					resource.TestCheckResourceAttr("tres_firewall.web", "load_balancer_ids.#", "0"),
					resource.TestCheckResourceAttr("tres_firewall.admin", "server_ids.#", "0"),
					resource.TestCheckResourceAttr("data.tres_firewall.web", "server_ids.#", "1"),
					resource.TestCheckResourceAttrPair("data.tres_firewall.web", "server_ids.0", addr, "id"),
					resource.TestCheckResourceAttrPair("data.tres_server.web", "firewall_id", "tres_firewall.web", "id"),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"image", "location", "ipv4", "ipv6", "password", "root_password", "ssh_keys", "server_type"},
			},
			{
				// (c) Another firewall: in place; only firewall_id is sent.
				Config: serverFirewallConfig(f, "web-1", `  firewall_id = tres_firewall.admin.id`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.admin", "id"),
					func(s *terraform.State) error {
						return expectPut(f, "servers", addr, map[string]any{"firewall_id": stateAttr(s, "tres_firewall.admin", "id")})(s)
					},
					func(s *terraform.State) error {
						if got, want := f.serverFirewall("web-1"), stateAttr(s, "tres_firewall.admin", "id"); got != want {
							return fmt.Errorf("server firewall = %q, want %s", got, want)
						}
						return nil
					},
				),
			},
			{
				// (a) Left out of the configuration: not managed — the firewall stays, no diff, no request.
				PreConfig: countPuts,
				Config:    serverFirewallConfig(f, "web-1", ``, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.admin", "id"),
					noPut,
					func(s *terraform.State) error {
						if got, want := f.serverFirewall("web-1"), stateAttr(s, "tres_firewall.admin", "id"); got != want {
							return fmt.Errorf("server firewall = %q, want %s (kept)", got, want)
						}
						return nil
					},
				),
			},
			{
				// (a) Assigned in the panel, argument still left out: reported, no diff — Terraform does not
				// fight the panel.
				PreConfig: func() {
					countPuts()
					f.setServerFirewallOutside("web-1", f.firewallByName("web").ID)
				},
				Config: serverFirewallConfig(f, "web-1", ``, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.web", "id"),
					noPut,
				),
			},
			{
				// A rename with the argument left out: firewall_id stays known in the plan and is not sent.
				Config: serverFirewallConfig(f, "web-2", ``, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					firewallIDKnown(addr, uuidRE),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "web-2"),
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.web", "id"),
					expectPut(f, "servers", addr, map[string]any{"name": "web-2"}),
					func(s *terraform.State) error {
						if got, want := f.serverFirewall("web-2"), stateAttr(s, "tres_firewall.web", "id"); got != want {
							return fmt.Errorf("server firewall = %q, want %s (kept)", got, want)
						}
						return nil
					},
				),
			},
			{
				// (b) firewall_id = "": removed (an explicit null); the state keeps "".
				Config: serverFirewallConfig(f, "web-2", `  firewall_id = ""`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					firewallIDKnown(addr, `^$`),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "firewall_id", ""),
					expectPut(f, "servers", addr, map[string]any{"firewall_id": nil}),
					func(*terraform.State) error {
						if got := f.serverFirewall("web-2"); got != "" {
							return fmt.Errorf("server firewall = %q, want none", got)
						}
						return nil
					},
				),
			},
			{
				// (b) …and the next plan is empty; the data source reports no firewall as null (unchanged).
				PreConfig: countPuts,
				Config: serverFirewallConfig(f, "web-2", `  firewall_id = ""`, `
data "tres_server" "web" {
  id = tres_server.web.id
}
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "firewall_id", ""),
					resource.TestCheckNoResourceAttr("data.tres_server.web", "firewall_id"),
					noPut,
				),
			},
			{
				// (b) A firewall assigned in the panel later, with firewall_id = "": a change back to none
				// (the intent is explicit).
				PreConfig: func() { f.setServerFirewallOutside("web-2", f.firewallByName("admin").ID) },
				Config:    serverFirewallConfig(f, "web-2", `  firewall_id = ""`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					firewallIDKnown(addr, `^$`),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "firewall_id", ""),
					expectPut(f, "servers", addr, map[string]any{"firewall_id": nil}),
					func(*terraform.State) error {
						if got := f.serverFirewall("web-2"); got != "" {
							return fmt.Errorf("server firewall = %q, want none", got)
						}
						return nil
					},
				),
			},
			{
				// Rename and firewall together: one request.
				Config: serverFirewallConfig(f, "web-3", `  firewall_id = tres_firewall.web.id`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "web-3"),
					func(s *terraform.State) error {
						return expectPut(f, "servers", addr, map[string]any{"name": "web-3", "firewall_id": stateAttr(s, "tres_firewall.web", "id")})(s)
					},
				),
			},
			{
				// Configured, and changed outside Terraform → drift, put back in place.
				PreConfig: func() { f.setServerFirewallOutside("web-3", f.firewallByName("admin").ID) },
				Config:    serverFirewallConfig(f, "web-3", `  firewall_id = tres_firewall.web.id`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: func(s *terraform.State) error {
					if got, want := f.serverFirewall("web-3"), stateAttr(s, "tres_firewall.web", "id"); got != want {
						return fmt.Errorf("server firewall = %q, want %s", got, want)
					}
					return nil
				},
			},
			{
				// A firewall of another account / an unknown one → 422 invalid_firewall.
				Config:      serverFirewallConfig(f, "web-3", `  firewall_id = "6f8e2b10-0000-4000-8000-999999999999"`, ``),
				ExpectError: regexp.MustCompile(`(?s)Server firewall could not be changed.*invalid_firewall`),
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 1 {
		t.Fatalf("servers created = %d, want 1 (firewall changes are in place)", n)
	}
}

// At creation, firewall_id = "" and a left-out firewall_id both mean "no firewall": nothing is sent and
// the state reports "".
func TestServerFirewallAtCreationNone(t *testing.T) {
	f := newFakeAPI(t)
	config := f.providerConfig() + `
resource "tres_server" "empty" {
  name        = "empty"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
  firewall_id = ""
}

resource "tres_server" "unset" {
  name        = "unset"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_server.empty", "firewall_id", ""),
					resource.TestCheckResourceAttr("tres_server.unset", "firewall_id", ""),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						bodies := f.bodies[http.MethodPost+" /servers"]
						if len(bodies) != 2 {
							return fmt.Errorf("%d create requests, want 2", len(bodies))
						}
						for _, b := range bodies {
							if _, ok := b["firewall_id"]; ok {
								return fmt.Errorf("create body = %v, want no firewall_id", b)
							}
						}
						return nil
					},
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
		},
	})
}

func lbFirewallConfig(f *fakeAPI, name, firewall, extra string) string {
	return f.providerConfig() + testFirewalls + fmt.Sprintf(`
resource "tres_load_balancer" "web" {
  name               = %q
  load_balancer_type = "LB-1"
  location           = "tr-ist-1"
%s
}
%s`, name, firewall, extra)
}

func TestLoadBalancerFirewallAndRename(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_load_balancer.web"
	lbFirewall := func() string {
		if lb := f.loadBalancer(); lb.FirewallID != nil {
			return *lb.FirewallID
		}
		return ""
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Created without a firewall: nothing sent, reported as "".
				Config: lbFirewallConfig(f, "web", ``, ``),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "status", "active"),
					resource.TestCheckResourceAttr(addr, "firewall_id", ""),
					func(*terraform.State) error {
						if b := f.lastBody(http.MethodPost, "/load-balancers"); b == nil {
							return fmt.Errorf("no create request")
						} else if _, ok := b["firewall_id"]; ok {
							return fmt.Errorf("create body = %v, want no firewall_id", b)
						}
						return nil
					},
				),
			},
			{
				// "" = none: the same as what is applied — no diff.
				Config: lbFirewallConfig(f, "web", `  firewall_id = ""`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
			{
				// (a) Assigned in the panel, argument left out: reported (also by the data sources), no diff.
				PreConfig: func() { f.setLoadBalancerFirewallOutside(f.firewallByName("admin").ID) },
				Config: lbFirewallConfig(f, "web", ``, `
data "tres_load_balancer" "web" {
  id = tres_load_balancer.web.id
}

data "tres_firewall" "admin" {
  id         = tres_firewall.admin.id
  depends_on = [tres_load_balancer.web]
}
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.admin", "id"),
					resource.TestCheckResourceAttrPair("data.tres_load_balancer.web", "firewall_id", "tres_firewall.admin", "id"),
					resource.TestCheckResourceAttr("tres_firewall.admin", "load_balancer_ids.#", "1"),
					resource.TestCheckResourceAttrPair("tres_firewall.admin", "load_balancer_ids.0", addr, "id"),
					resource.TestCheckResourceAttr("tres_firewall.admin", "server_ids.#", "0"),
					resource.TestCheckResourceAttr("data.tres_firewall.admin", "load_balancer_ids.#", "1"),
				),
			},
			{
				// Renamed in place with the argument left out: same load balancer; only the label is sent, the
				// panel's firewall stays.
				Config: lbFirewallConfig(f, "web-renamed", ``, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					firewallIDKnown(addr, uuidRE),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", "web-renamed"),
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.admin", "id"),
					expectPut(f, "load-balancers", addr, map[string]any{"label": "web-renamed"}),
					func(s *terraform.State) error {
						if got := f.loadBalancer().Label; got != "web-renamed" {
							return fmt.Errorf("label = %q", got)
						}
						if got, want := lbFirewall(), stateAttr(s, "tres_firewall.admin", "id"); got != want {
							return fmt.Errorf("load balancer firewall = %q, want %s (kept)", got, want)
						}
						return nil
					},
				),
			},
			{
				// (c) Another firewall: in place; only firewall_id is sent.
				Config: lbFirewallConfig(f, "web-renamed", `  firewall_id = tres_firewall.web.id`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "firewall_id", "tres_firewall.web", "id"),
					func(s *terraform.State) error {
						return expectPut(f, "load-balancers", addr, map[string]any{"firewall_id": stateAttr(s, "tres_firewall.web", "id")})(s)
					},
				),
			},
			{
				// (b) "": removed with an explicit null — the listener ports are open to everyone again.
				Config: lbFirewallConfig(f, "web-renamed", `  firewall_id = ""`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "firewall_id", ""),
					expectPut(f, "load-balancers", addr, map[string]any{"firewall_id": nil}),
					func(*terraform.State) error {
						if got := lbFirewall(); got != "" {
							return fmt.Errorf("load balancer firewall = %q, want none", got)
						}
						return nil
					},
				),
			},
			{
				// (b) Assigned in the panel later, with firewall_id = "": a change back to none.
				PreConfig: func() { f.setLoadBalancerFirewallOutside(f.firewallByName("admin").ID) },
				Config:    lbFirewallConfig(f, "web-renamed", `  firewall_id = ""`, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					firewallIDKnown(addr, `^$`),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "firewall_id", ""),
					expectPut(f, "load-balancers", addr, map[string]any{"firewall_id": nil}),
					func(*terraform.State) error {
						if got := lbFirewall(); got != "" {
							return fmt.Errorf("load balancer firewall = %q, want none", got)
						}
						return nil
					},
				),
			},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{
				Config:      lbFirewallConfig(f, "web-renamed", `  firewall_id = "6f8e2b10-0000-4000-8000-999999999999"`, ``),
				ExpectError: regexp.MustCompile(`(?s)Load balancer firewall could not be changed.*invalid_firewall`),
			},
		},
	})
	if n := f.count(http.MethodPost, "/load-balancers"); n != 1 {
		t.Fatalf("load balancers created = %d, want 1 (rename and firewall changes are in place)", n)
	}
}

func TestFirewallIDHelpers(t *testing.T) {
	const a, b = "6f8e2b10-0000-4000-8000-00000000000a", "6f8e2b10-0000-4000-8000-00000000000b"
	for _, tc := range []struct {
		name    string
		current types.String
		api     *string
		want    types.String
	}{
		{"none", types.StringValue(a), nil, types.StringValue("")},
		{"none (empty)", types.StringNull(), strPtr(""), types.StringValue("")},
		{"applied", types.StringNull(), strPtr(a), types.StringValue(a)},
		{"same uuid, other spelling", types.StringValue("6F8E2B10-0000-4000-8000-00000000000A"), strPtr(a), types.StringValue("6F8E2B10-0000-4000-8000-00000000000A")},
		{"another", types.StringValue(a), strPtr(b), types.StringValue(b)},
	} {
		if got := firewallIDValue(tc.current, tc.api); !got.Equal(tc.want) {
			t.Errorf("firewallIDValue(%s) = %s, want %s", tc.name, got, tc.want)
		}
	}

	// Left out of the configuration: the planned (prior) value is kept even if the API reports another
	// one (changed meanwhile, outside Terraform); configured or unknown: the API's value.
	for _, tc := range []struct {
		name               string
		cfg, planned, want types.String
	}{
		{"unmanaged, changed meanwhile", types.StringNull(), types.StringValue(a), types.StringValue(a)},
		{"unmanaged, unknown plan", types.StringNull(), types.StringUnknown(), types.StringValue(b)},
		{"configured", types.StringValue(b), types.StringValue(b), types.StringValue(b)},
	} {
		if got := firewallIDAfterUpdate(tc.cfg, tc.planned, types.StringValue(b)); !got.Equal(tc.want) {
			t.Errorf("firewallIDAfterUpdate(%s) = %s, want %s", tc.name, got, tc.want)
		}
	}

	if v := refIDBody(types.StringValue("")); v != nil {
		t.Errorf(`refIDBody("") = %v, want nil (an explicit null)`, v)
	}
	if v := refIDBody(types.StringNull()); v != nil {
		t.Errorf("refIDBody(null) = %v, want nil", v)
	}
	if v := refIDBody(types.StringValue(a)); v != a {
		t.Errorf("refIDBody(uuid) = %v", v)
	}
}
