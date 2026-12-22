package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Dummy PEM blocks — the fake API only looks at the armor lines (the headers are split so that secret
// scanners do not mistake the fixture for a key).
var (
	testCertPEM = "-----BEGIN " + "CERTIFICATE-----\nZmFrZSBjZXJ0aWZpY2F0ZQ==\n-----END " + "CERTIFICATE-----\n"
	testKeyPEM  = "-----BEGIN " + "PRIVATE KEY-----\nZmFrZSBrZXk=\n-----END " + "PRIVATE KEY-----\n"
)

type lbOpts struct {
	location  string
	algorithm string
	extra     string
}

func lbConfig(f *fakeAPI, o lbOpts) string {
	if o.location == "" {
		o.location = "tr-ist-1"
	}
	if o.algorithm == "" {
		o.algorithm = "leastconn"
	}
	return f.providerConfig() + fmt.Sprintf(`
locals {
  cert_pem = %q
  key_pem  = %q
}

data "tres_load_balancer_type" "small" { name = "lb-1" }

resource "tres_server" "app" {
  count       = 2
  name        = "app-${count.index}"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

resource "tres_load_balancer" "web" {
  name               = "web"
  load_balancer_type = data.tres_load_balancer_type.small.name
  location           = %q
  algorithm          = %q
}

resource "tres_load_balancer_certificate" "site" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "site"
  certificate_pem  = local.cert_pem
  private_key_pem  = local.key_pem
}

resource "tres_load_balancer_listener" "https" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "https"
  port             = 443
  target_port      = 8080
  certificate_id   = tres_load_balancer_certificate.site.certificate_id
  sticky           = true
}

resource "tres_load_balancer_listener" "http" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "http"
  port             = 80
  redirect_https   = true
}

resource "tres_load_balancer_target" "app" {
  count            = 2
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.app[count.index].id
}
%s
`, testCertPEM, testKeyPEM, o.location, o.algorithm, o.extra)
}

const lbIPTarget = `
resource "tres_load_balancer_target" "edge" {
  load_balancer_id = tres_load_balancer.web.id
  ip               = "2001:db8::50"
  port             = 9000
  weight           = 5
}
`

func TestLoadBalancerLifecycle(t *testing.T) {
	f := newFakeAPI(t)
	managed := f.addManagedServer()
	const lb = "tres_load_balancer.web"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: lbConfig(f, lbOpts{extra: lbIPTarget + `
data "tres_load_balancer" "web" {
  id         = tres_load_balancer.web.id
  depends_on = [tres_load_balancer_listener.https, tres_load_balancer_listener.http, tres_load_balancer_target.app, tres_load_balancer_target.edge]
}
`}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(lb, "status", "active"),
					resource.TestCheckResourceAttr(lb, "region", "tr-ist-1"),
					resource.TestCheckResourceAttr(lb, "load_balancer_type", "lb-1"),
					resource.TestCheckResourceAttr(lb, "project_id", "1"),
					resource.TestCheckResourceAttrSet(lb, "ipv4_address"),
					resource.TestCheckResourceAttr("data.tres_load_balancer_type.small", "max_targets", "3"),
					resource.TestCheckResourceAttr("data.tres_load_balancer_type.small", "id", "21"),
					resource.TestCheckResourceAttr("tres_load_balancer_certificate.site", "domains.#", "2"),
					resource.TestCheckResourceAttrPair("tres_load_balancer_listener.https", "certificate_id", "tres_load_balancer_certificate.site", "certificate_id"),
					resource.TestCheckResourceAttr("tres_load_balancer_listener.https", "target_port", "8080"),
					resource.TestCheckResourceAttrSet("tres_load_balancer_listener.https", "health_check"),
					resource.TestCheckResourceAttr("tres_load_balancer_listener.http", "redirect_https", "true"),
					resource.TestCheckResourceAttr("tres_load_balancer_listener.http", "sticky", "false"),
					resource.TestCheckResourceAttr("tres_load_balancer_target.app.0", "type", "server"),
					resource.TestCheckResourceAttr("tres_load_balancer_target.app.1", "weight", "1"),
					resource.TestCheckResourceAttr("tres_load_balancer_target.edge", "type", "ip"),
					resource.TestCheckResourceAttr("tres_load_balancer_target.edge", "weight", "5"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.web", "listeners.#", "2"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.web", "targets.#", "3"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.web", "certificates.#", "1"),
					func(s *terraform.State) error {
						id := stateAttr(s, lb, "id")
						for _, a := range []string{"tres_load_balancer_listener.https", "tres_load_balancer_target.edge", "tres_load_balancer_certificate.site"} {
							if got := stateAttr(s, a, "id"); !strings.HasPrefix(got, id+"/") {
								return fmt.Errorf("%s id = %q, want %s/<item>", a, got, id)
							}
						}
						// The create request: plan and region ids, no listeners or targets (otherwise the API
						// would add its default http:80 listener behind Terraform's back).
						b := f.lastBody(http.MethodPost, "/load-balancers")
						ls, lok := b["listeners"].([]any)
						ts, tok := b["targets"].([]any)
						if !lok || !tok || len(ls) != 0 || len(ts) != 0 {
							return fmt.Errorf("create body must carry empty listeners/targets lists: %v", b)
						}
						if b["plan_id"] != float64(21) || b["region_id"] != float64(1) || b["region_label"] != "tr-ist-1" || b["label"] != "web" || b["algorithm"] != "leastconn" {
							return fmt.Errorf("create body = %v", b)
						}
						if n := len(f.loadBalancer().Listeners); n != 2 {
							return fmt.Errorf("listeners on the load balancer = %d, want 2", n)
						}
						return nil
					},
				),
			},
			{
				// A second listener on a port in use → 409 listener_port_conflict, explained.
				Config: lbConfig(f, lbOpts{extra: lbIPTarget + `
resource "tres_load_balancer_listener" "dup" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "tcp"
  port             = 80
}
`}),
				ExpectError: regexp.MustCompile(`(?s)Port already in use.*listener_port_conflict`),
			},
			{
				// The plan allows 3 targets → 422 target_limit_reached.
				Config: lbConfig(f, lbOpts{extra: lbIPTarget + `
resource "tres_load_balancer_target" "more" {
  load_balancer_id = tres_load_balancer.web.id
  ip               = "203.0.113.11"
}
`}),
				ExpectError: regexp.MustCompile(`(?s)Target could not be added.*target_limit_reached`),
			},
			{
				// A server that is not a regular server of the account → 422 invalid_target.
				Config: lbConfig(f, lbOpts{extra: lbIPTarget + `
resource "tres_load_balancer_target" "bad" {
  load_balancer_id = tres_load_balancer.web.id
  server_id        = "` + managed + `"
}
`}),
				ExpectError: regexp.MustCompile(`(?s)Target could not be added.*invalid_target`),
			},
			{
				// Not an address → rejected before anything is sent.
				Config: lbConfig(f, lbOpts{extra: lbIPTarget + `
resource "tres_load_balancer_target" "bad" {
  load_balancer_id = tres_load_balancer.web.id
  ip               = "10.0.0.0/24"
}
`}),
				ExpectError: regexp.MustCompile(`Invalid IP address`),
			},
			{
				Config: lbConfig(f, lbOpts{extra: lbIPTarget}),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer_target.edge", plancheck.ResourceActionNoop),
				}},
			},
			{ResourceName: "tres_load_balancer_listener.https", ImportState: true, ImportStateVerify: true},
			{ResourceName: "tres_load_balancer_target.edge", ImportState: true, ImportStateVerify: true},
			{
				ResourceName: "tres_load_balancer_certificate.site", ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"certificate_pem", "private_key_pem"},
			},
			{
				ResourceName: lb, ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"load_balancer_type"}, // the API reports "LB-1"
			},
			{
				// Another spelling of the region: no new load balancer.
				Config: lbConfig(f, lbOpts{location: "İstanbul", extra: lbIPTarget}),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(lb, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("tres_load_balancer_listener.https", plancheck.ResourceActionNoop),
				}},
			},
			{
				// The algorithm cannot be changed in place: everything on the load balancer is recreated
				// with it (listeners before their certificate, so the certificate is never "in use").
				Config: lbConfig(f, lbOpts{location: "İstanbul", algorithm: "source", extra: lbIPTarget}),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(lb, plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectResourceAction("tres_load_balancer_listener.https", plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectResourceAction("tres_load_balancer_certificate.site", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr(lb, "algorithm", "source"),
			},
		},
	})
	if _, _, _, lbs := f.resourceCounts(); lbs != 0 {
		t.Fatalf("load balancers left = %d, want 0", lbs)
	}
	if n := f.count(http.MethodPost, "/load-balancers"); n != 2 {
		t.Fatalf("load balancers created = %d, want 2 (only the algorithm change replaces it)", n)
	}
}

func TestLoadBalancerListenerValidation(t *testing.T) {
	f := newFakeAPI(t)
	base := f.providerConfig() + `
resource "tres_load_balancer_listener" "x" {
  load_balancer_id = "lb"
%s
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: fmt.Sprintf(base, `  protocol = "https"
  port     = 443`), ExpectError: regexp.MustCompile(`Missing certificate`)},
			{Config: fmt.Sprintf(base, `  protocol       = "http"
  port           = 80
  certificate_id = "c"`), ExpectError: regexp.MustCompile(`Certificate not used`)},
			{Config: fmt.Sprintf(base, `  protocol       = "tcp"
  port           = 5432
  redirect_https = true`), ExpectError: regexp.MustCompile(`Redirect not available`)},
			{Config: fmt.Sprintf(base, `  protocol = "tcp"
  port     = 5432
  sticky   = true`), ExpectError: regexp.MustCompile(`Stickiness not available`)},
			{Config: fmt.Sprintf(base, `  protocol = "udp"
  port     = 53`), ExpectError: regexp.MustCompile(`Invalid Attribute Value Match`)},
			{Config: fmt.Sprintf(base, `  protocol = "tcp"
  port     = 70000`), ExpectError: regexp.MustCompile(`Invalid Attribute Value`)},
		},
	})
}

// A load balancer imported from the panel: type and region are read from the API; the configured
// spelling is adopted without a new load balancer.
func TestLoadBalancerImportAdoption(t *testing.T) {
	f := newFakeAPI(t)
	price, traffic := 2.0, 20.0
	f.mu.Lock()
	id := f.newID()
	f.lbs[id] = &fakeLB{maxTargets: 3, api: loadBalancerAPI{ID: id, Label: "panel-lb", Status: "active", Algorithm: "round_robin",
		Plan: "LB-1", Region: "tr-ist-1", IPv4: "198.51.100.7", MonthlyPrice: &price, Currency: "USD", TrafficTb: &traffic,
		ProjectID: int64Ptr(3), Created: "2026-12-01T09:00:00+03:00",
		Listeners: []lbListenerAPI{{ID: 501, Protocol: "tcp", Port: 5432, HealthCheck: "TCP · 5s · rise 2/fall 3"}},
		Targets:   []lbTargetAPI{}, Certificates: []lbCertificateAPI{}}}
	f.mu.Unlock()

	cfg := f.providerConfig() + `
import {
  to = tres_load_balancer.db
  id = "` + id + `"
}

import {
  to = tres_load_balancer_listener.pg
  id = "` + id + `/501"
}

resource "tres_load_balancer" "db" {
  name               = "panel-lb"
  load_balancer_type = "lb-1"
  location           = "istanbul"
}

resource "tres_load_balancer_listener" "pg" {
  load_balancer_id = tres_load_balancer.db.id
  protocol         = "tcp"
  port             = 5432
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer.db", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("tres_load_balancer_listener.pg", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_load_balancer.db", "id", id),
					resource.TestCheckResourceAttr("tres_load_balancer.db", "location", "istanbul"),
					resource.TestCheckResourceAttr("tres_load_balancer.db", "load_balancer_type", "lb-1"),
					resource.TestCheckResourceAttr("tres_load_balancer.db", "project_id", "3"),
				),
			},
			{
				Config:           cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				// Another region is a different load balancer.
				Config: strings.Replace(cfg, `location           = "istanbul"`, `location           = "tr-ank-1"`, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer.db", plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectResourceAction("tres_load_balancer_listener.pg", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr("tres_load_balancer.db", "region", "tr-ank-1"),
			},
		},
	})
	if n := f.count(http.MethodPost, "/load-balancers"); n != 1 {
		t.Fatalf("load balancers created = %d, want 1 (only the region change)", n)
	}
}
