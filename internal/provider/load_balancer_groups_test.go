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

type lbGroupsOpts struct {
	kibHost      string // rule host for the kib group
	kibName      string // name of the kib group
	kibPort      int64
	httpsGroup   bool // the https listener sends its traffic to the es group (else: the default group)
	sticky       bool
	withRMQGroup bool // the rmq group, its targets and the amqps listener's group
	extra        string
}

func defaultLBGroupsOpts() lbGroupsOpts {
	return lbGroupsOpts{kibHost: "kib.example.com", kibName: "kib", kibPort: 5601, httpsGroup: true, withRMQGroup: true}
}

// lbGroupsConfig - the setup of the customer case: one load balancer for Elasticsearch and Kibana on 443
// (two domains, two certificates, different backend ports) plus a RabbitMQ port whose listener goes only
// to the RabbitMQ servers, on three servers that are in several groups (lb-1 allows 3 distinct targets).
func lbGroupsConfig(f *fakeAPI, o lbGroupsOpts) string {
	httpsGroup := ""
	if o.httpsGroup {
		httpsGroup = "  target_group_id  = tres_load_balancer_target_group.es.target_group_id\n"
	}
	rmq, amqpsGroup := "", ""
	if o.withRMQGroup {
		amqpsGroup = "  target_group_id  = tres_load_balancer_target_group.rmq.target_group_id\n"
		rmq = `
resource "tres_load_balancer_target_group" "rmq" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "rmq"

  # Removed together with the listener's reference: change the listener first, then delete the group.
  lifecycle {
    create_before_destroy = true
  }
}

resource "tres_load_balancer_target" "rmq" {
  count            = 3
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.node[count.index].id
  target_group_id  = tres_load_balancer_target_group.rmq.target_group_id
}
`
	}
	return f.providerConfig() + fmt.Sprintf(`
locals {
  cert_pem = %q
  key_pem  = %q
}

resource "tres_server" "node" {
  count       = 3
  name        = "node-${count.index}"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

resource "tres_load_balancer" "web" {
  name               = "search"
  load_balancer_type = "lb-1"
  location           = "tr-ist-1"
}

resource "tres_load_balancer_certificate" "es" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "es"
  certificate_pem  = local.cert_pem
  private_key_pem  = local.key_pem
}

resource "tres_load_balancer_certificate" "kib" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "kib"
  certificate_pem  = local.cert_pem
  private_key_pem  = local.key_pem
}

resource "tres_load_balancer_target_group" "es" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "es"
  port             = 9200
  health_mode      = "http"
  health_path      = "/_cluster/health"
  health_expect    = "200"
}

resource "tres_load_balancer_target_group" "kib" {
  load_balancer_id = tres_load_balancer.web.id
  name             = %q
  port             = %d
}

resource "tres_load_balancer_listener" "https" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "https"
  port             = 443
  certificate_id   = tres_load_balancer_certificate.es.certificate_id
  sticky           = %t
%s}

resource "tres_load_balancer_listener" "amqps" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "tcp"
  port             = 5671
%s}

resource "tres_load_balancer_rule" "kib" {
  load_balancer_id = tres_load_balancer.web.id
  listener_id      = tres_load_balancer_listener.https.listener_id
  host             = %q
  target_group_id  = tres_load_balancer_target_group.kib.target_group_id
}

# A path rule that sends es.example.com/_plain to the default group.
resource "tres_load_balancer_rule" "plain" {
  load_balancer_id = tres_load_balancer.web.id
  listener_id      = tres_load_balancer_listener.https.listener_id
  host             = "es.example.com"
  path             = "/_plain"
  priority         = 5
}

resource "tres_load_balancer_target" "es" {
  count            = 3
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.node[count.index].id
  target_group_id  = tres_load_balancer_target_group.es.target_group_id
}

resource "tres_load_balancer_target" "kib" {
  count            = 3
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.node[count.index].id
  target_group_id  = tres_load_balancer_target_group.kib.target_group_id
}

# In the default group (no target_group_id).
resource "tres_load_balancer_target" "plain" {
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.node[0].id
  port             = 8080
}
%s
%s
`, testCertPEM, testKeyPEM, o.kibName, o.kibPort, o.sticky, httpsGroup, amqpsGroup, o.kibHost, rmq, o.extra)
}

func TestLoadBalancerTargetGroupsAndRules(t *testing.T) {
	f := newFakeAPI(t)
	const lb = "tres_load_balancer.web"
	var outsideRule string

	dataSource := `
data "tres_load_balancer" "web" {
  id         = tres_load_balancer.web.id
  depends_on = [tres_load_balancer_rule.kib, tres_load_balancer_rule.plain, tres_load_balancer_target.es, tres_load_balancer_target.kib, tres_load_balancer_target.rmq, tres_load_balancer_target.plain]
}

data "tres_load_balancer_type" "small" { name = "lb-1" }
`
	updated := defaultLBGroupsOpts()
	updated.kibHost, updated.kibName, updated.kibPort, updated.httpsGroup, updated.sticky = "kibana.example.com", "kibana", 5602, false, true

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: lbGroupsConfig(f, lbGroupsOpts{kibHost: "kib.example.com", kibName: "kib", kibPort: 5601, httpsGroup: true, withRMQGroup: true, extra: dataSource}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(lb, "default_target_group_id"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.es", "port", "9200"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.es", "health_mode", "http"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.es", "health_path", "/_cluster/health"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.es", "health_expect", "200"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.es", "is_default", "false"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.kib", "health_mode", "inherit"),
					resource.TestCheckNoResourceAttr("tres_load_balancer_target_group.kib", "health_path"),
					resource.TestCheckNoResourceAttr("tres_load_balancer_target_group.rmq", "port"),
					resource.TestCheckResourceAttrPair("tres_load_balancer_listener.https", "target_group_id", "tres_load_balancer_target_group.es", "target_group_id"),
					resource.TestCheckResourceAttrPair("tres_load_balancer_listener.amqps", "target_group_id", "tres_load_balancer_target_group.rmq", "target_group_id"),
					resource.TestCheckResourceAttrSet("tres_load_balancer_listener.https", "listener_id"),
					resource.TestCheckResourceAttrPair("tres_load_balancer_rule.kib", "listener_id", "tres_load_balancer_listener.https", "listener_id"),
					resource.TestCheckResourceAttrPair("tres_load_balancer_rule.kib", "target_group_id", "tres_load_balancer_target_group.kib", "target_group_id"),
					resource.TestCheckResourceAttr("tres_load_balancer_rule.kib", "host", "kib.example.com"),
					resource.TestCheckResourceAttr("tres_load_balancer_rule.plain", "priority", "5"),
					resource.TestCheckResourceAttr("tres_load_balancer_rule.plain", "path", "/_plain"),
					resource.TestCheckNoResourceAttr("tres_load_balancer_rule.plain", "target_group_id"),
					resource.TestCheckResourceAttrPair("tres_load_balancer_target.kib.2", "target_group_id", "tres_load_balancer_target_group.kib", "target_group_id"),
					resource.TestCheckNoResourceAttr("tres_load_balancer_target.plain", "target_group_id"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.web", "target_groups.#", "4"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.web", "rules.#", "2"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.web", "targets.#", "10"),
					resource.TestCheckResourceAttrPair("data.tres_load_balancer.web", "default_target_group_id", lb, "default_target_group_id"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.web", "rules.0.priority", "5"), // in priority order
					resource.TestCheckResourceAttr("data.tres_load_balancer_type.small", "max_targets", "3"),
					func(s *terraform.State) error {
						api := f.loadBalancer()
						def := api.defaultTargetGroupID()
						// The rule without a priority comes after the listener's highest one at that time
						// (Terraform creates the two rules in either order).
						want := "10"
						if bs := f.bodies["POST /load-balancers/"+api.ID+"/rules"]; len(bs) == 2 && bs[0]["priority"] == float64(5) {
							want = "15"
						}
						if got := stateAttr(s, "tres_load_balancer_rule.kib", "priority"); got != want {
							return fmt.Errorf("kib rule priority = %s, want %s", got, want)
						}
						for _, tg := range api.Targets {
							if tg.Port != nil && *tg.Port == 8080 && tg.TargetGroupID != def {
								return fmt.Errorf("plain target is in %s, want the default group %s", tg.TargetGroupID, def)
							}
						}
						// Requests: no target_group_id where none is configured.
						if b := f.lastBody(http.MethodPost, "/load-balancers/"+api.ID+"/rules"); b == nil {
							return fmt.Errorf("no rule was created")
						}
						for _, b := range f.bodies["POST /load-balancers/"+api.ID+"/targets"] {
							if b["port"] == float64(8080) {
								if _, ok := b["target_group_id"]; ok {
									return fmt.Errorf("the default-group target was sent with target_group_id: %v", b)
								}
							}
						}
						return nil
					},
				),
			},
			{
				// Rule host, group name and port, the listener's group and stickiness change in place.
				Config: lbGroupsConfig(f, updated),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer_rule.kib", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("tres_load_balancer_target_group.kib", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("tres_load_balancer_listener.https", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("tres_load_balancer_target.kib[0]", plancheck.ResourceActionNoop),
					plancheck.ExpectResourceAction("tres_load_balancer_rule.plain", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_load_balancer_rule.kib", "host", "kibana.example.com"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.kib", "name", "kibana"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.kib", "port", "5602"),
					resource.TestCheckNoResourceAttr("tres_load_balancer_listener.https", "target_group_id"),
					resource.TestCheckResourceAttr("tres_load_balancer_listener.https", "sticky", "true"),
					func(s *terraform.State) error {
						api := f.loadBalancer()
						lid := stateAttr(s, "tres_load_balancer_listener.https", "listener_id")
						b := f.lastBody(http.MethodPut, "/load-balancers/"+api.ID+"/listeners/"+lid)
						if v, ok := b["target_group_id"]; !ok || v != nil || b["sticky"] != true || len(b) != 2 {
							return fmt.Errorf("listener update body = %v, want only target_group_id: null and sticky: true", b)
						}
						rid := stateAttr(s, "tres_load_balancer_rule.kib", "rule_id")
						if rb := f.lastBody(http.MethodPut, "/load-balancers/"+api.ID+"/rules/"+rid); rb["host"] != "kibana.example.com" || len(rb) != 1 {
							return fmt.Errorf("rule update body = %v, want only the host", rb)
						}
						for _, l := range api.Listeners {
							if l.Port == 443 && l.TargetGroupID != api.defaultTargetGroupID() {
								return fmt.Errorf("https listener group = %s, want the default group", l.TargetGroupID)
							}
						}
						if n := f.count(http.MethodPost, "/load-balancers/"+api.ID+"/listeners"); n != 2 {
							return fmt.Errorf("listeners created = %d, want 2 (no replacement)", n)
						}
						return nil
					},
				),
			},
			{
				// The amqps listener is moved to the default group in the panel: Terraform moves it back.
				PreConfig: func() { f.lbMoveListenerOutside(5671, f.loadBalancer().defaultTargetGroupID()) },
				Config:    lbGroupsConfig(f, updated),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer_listener.amqps", plancheck.ResourceActionUpdate),
				}},
				Check: func(s *terraform.State) error {
					for _, l := range f.loadBalancer().Listeners {
						if l.Port == 5671 && l.TargetGroupID != f.lbGroupID("rmq") {
							return fmt.Errorf("amqps listener group = %s, want rmq", l.TargetGroupID)
						}
					}
					return nil
				},
			},
			{ResourceName: "tres_load_balancer_target_group.es", ImportState: true, ImportStateVerify: true},
			{ResourceName: "tres_load_balancer_rule.kib", ImportState: true, ImportStateVerify: true},
			{ResourceName: "tres_load_balancer_rule.plain", ImportState: true, ImportStateVerify: true},
			{ResourceName: "tres_load_balancer_target.plain", ImportState: true, ImportStateVerify: true},
			{ResourceName: "tres_load_balancer_listener.amqps", ImportState: true, ImportStateVerify: true},
			{
				// A rule created in the panel still sends traffic to rmq: the group cannot be deleted yet.
				PreConfig: func() { outsideRule = f.lbAddRuleOutside(443, "mq.example.com", f.lbGroupID("rmq")) },
				Config: func() string {
					o := updated
					o.withRMQGroup = false
					return lbGroupsConfig(f, o)
				}(),
				ExpectError: regexp.MustCompile(`(?s)Target group could not be deleted.*target_group_in_use.*created\s+outside\s+Terraform`),
			},
			{
				PreConfig: func() { f.lbRemoveRuleOutside(outsideRule) },
				Config: func() string {
					o := updated
					o.withRMQGroup = false
					return lbGroupsConfig(f, o)
				}(),
				Check: func(s *terraform.State) error {
					api := f.loadBalancer()
					if n := len(api.TargetGroups); n != 3 {
						return fmt.Errorf("target groups = %d, want 3", n)
					}
					for _, l := range api.Listeners {
						if l.Port == 5671 && l.TargetGroupID != api.defaultTargetGroupID() {
							return fmt.Errorf("amqps listener group = %s, want the default group", l.TargetGroupID)
						}
					}
					if n := len(api.Targets); n != 7 {
						return fmt.Errorf("targets = %d, want 7", n)
					}
					return nil
				},
			},
		},
	})
	if _, _, _, lbs := f.resourceCounts(); lbs != 0 {
		t.Fatalf("load balancers left = %d, want 0", lbs)
	}
}

func TestLoadBalancerRuleAPIErrors(t *testing.T) {
	f := newFakeAPI(t)
	base := lbGroupsConfig(f, defaultLBGroupsOpts())
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: base},
			{
				// A path on a tcp listener: the API refuses it, the message says why.
				Config: base + `
resource "tres_load_balancer_rule" "bad" {
  load_balancer_id = tres_load_balancer.web.id
  listener_id      = tres_load_balancer_listener.amqps.listener_id
  host             = "mq.example.com"
  path             = "/x"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Rule could not be created.*path_not_supported.*TLS\s+SNI`),
			},
			{
				// The same host and path twice on a listener.
				Config: base + `
resource "tres_load_balancer_rule" "dup" {
  load_balancer_id = tres_load_balancer.web.id
  listener_id      = tres_load_balancer_listener.https.listener_id
  host             = "kib.example.com"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Rule could not be created.*duplicate_rule.*same\s+host\s+and\s+path`),
			},
			{
				// A group name that is taken (letter case is ignored).
				Config: base + `
resource "tres_load_balancer_target_group" "dup" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "ES"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Target group could not be created.*target_group_name_taken`),
			},
			{
				// The same server twice in a group on the same port.
				Config: base + `
resource "tres_load_balancer_target" "dup" {
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.node[1].id
  target_group_id  = tres_load_balancer_target_group.es.target_group_id
}
`,
				ExpectError: regexp.MustCompile(`(?s)Target could not be added.*duplicate_target.*same\s+port\s+in\s+this\s+target\s+group`),
			},
			{
				// A fourth distinct target on lb-1 (3 targets): over the limit.
				Config: base + `
resource "tres_load_balancer_target" "more" {
  load_balancer_id = tres_load_balancer.web.id
  ip               = "203.0.113.9"
  target_group_id  = tres_load_balancer_target_group.kib.target_group_id
}
`,
				ExpectError: regexp.MustCompile(`(?s)Target could not be added.*target_limit_reached.*distinct\s+servers`),
			},
		},
	})
}

func TestLoadBalancerGroupsValidation(t *testing.T) {
	f := newFakeAPI(t)
	rule := f.providerConfig() + `
resource "tres_load_balancer_rule" "x" {
  load_balancer_id = "lb"
  listener_id      = 1
%s
}
`
	group := f.providerConfig() + `
resource "tres_load_balancer_target_group" "x" {
  load_balancer_id = "lb"
%s
}
`
	steps := []resource.TestStep{}
	for _, c := range []struct{ cfg, err string }{
		{fmt.Sprintf(rule, `  host = "Kib.Example.com"`), `(?s)Invalid domain.*Use\s+lower\s+case:\s+kib\.example\.com`},
		{fmt.Sprintf(rule, `  host = "kib.example.com."`), `(?s)Invalid domain.*trailing\s+dot`},
		{fmt.Sprintf(rule, `  host = "https://kib.example.com"`), `(?s)Invalid domain.*no\s+scheme,\s+port\s+or\s+path`},
		{fmt.Sprintf(rule, `  host = "localhost"`), `Invalid domain`},
		{fmt.Sprintf(rule, `  host = "10.0.0.1"`), `Invalid domain`},
		{fmt.Sprintf(rule, `  path = "/"`), `(?s)Invalid Attribute Value Match.*match\s+everything`},
		{fmt.Sprintf(rule, `  path = "api"`), `Invalid Attribute Value Match`},
		{fmt.Sprintf(rule, `  priority = 10001
  host     = "a.example.com"`), `Invalid Attribute Value`},
		{fmt.Sprintf(rule, ``), `(?s)Missing Attribute Configuration.*\[host,path\]`},
		{fmt.Sprintf(group, `  name        = "x"
  health_mode = "tcp"
  health_path = "/health"`), `(?s)HTTP health check setting not used.*health_path`},
		{fmt.Sprintf(group, `  name          = "x"
  health_expect = "200"`), `(?s)HTTP health check setting not used.*health_expect`},
		{fmt.Sprintf(group, `  name          = "x"
  health_mode   = "http"
  health_expect = "ok"`), `Invalid Attribute Value Match`},
		{fmt.Sprintf(group, `  name        = "x"
  health_mode = "http"
  health_path = "/a b"`), `Invalid Attribute Value Match`},
		{fmt.Sprintf(group, `  name        = " es"`), `(?s)Invalid Attribute Value Match.*start\s+or\s+end\s+with\s+a\s+space`},
		{fmt.Sprintf(group, `  name        = "x"
  health_mode = "udp"`), `Invalid Attribute Value Match`},
		{fmt.Sprintf(group, `  name = "x"
  port = 0`), `Invalid Attribute Value`},
	} {
		steps = append(steps, resource.TestStep{Config: c.cfg, PlanOnly: true, ExpectError: regexp.MustCompile(c.err)})
	}
	// Valid forms pass validation (the plan then needs the load balancer, which does not exist here).
	for _, ok := range []string{`  host = "*.example.com"`, `  host = "xn--bcher-kva.example"`, `  path = "/api/v1"`} {
		steps = append(steps, resource.TestStep{Config: fmt.Sprintf(rule, ok), PlanOnly: true, ExpectNonEmptyPlan: true})
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: testProviderFactories, Steps: steps})
}

// The default target group, imported to manage its settings: kept on destroy (it cannot be deleted).
func TestLoadBalancerDefaultTargetGroupImport(t *testing.T) {
	f := newFakeAPI(t)
	price, traffic := 2.0, 20.0
	f.mu.Lock()
	id, def := f.newID(), f.newID()
	f.lbs[id] = &fakeLB{maxTargets: 3, api: loadBalancerAPI{ID: id, Label: "panel-lb", Status: "active", Algorithm: "round_robin",
		Plan: "LB-1", Region: "tr-ist-1", IPv4: "198.51.100.8", MonthlyPrice: &price, Currency: "USD", TrafficTb: &traffic,
		ProjectID: int64Ptr(1), Created: "2026-12-01T09:00:00+03:00",
		Listeners:    []lbListenerAPI{{ID: 601, Protocol: "tcp", Port: 6432, HealthCheck: "TCP · 5s · rise 2/fall 3", TargetGroupID: def}},
		Targets:      []lbTargetAPI{},
		Certificates: []lbCertificateAPI{},
		TargetGroups: []lbTargetGroupAPI{{ID: def, Name: "default", IsDefault: true, HealthMode: "inherit"}}}}
	f.mu.Unlock()

	cfg := f.providerConfig() + `
import {
  to = tres_load_balancer_target_group.default
  id = "` + id + `/` + def + `"
}

resource "tres_load_balancer_target_group" "default" {
  load_balancer_id = "` + id + `"
  name             = "default"
  health_mode      = "tcp"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer_target_group.default", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.default", "is_default", "true"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.default", "health_mode", "tcp"),
					resource.TestCheckResourceAttr("tres_load_balancer_target_group.default", "target_group_id", def),
				),
			},
			{
				Config:  cfg,
				Destroy: true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			g := f.loadBalancer().TargetGroups
			if len(g) != 1 || g[0].ID != def || g[0].HealthMode != "tcp" {
				return fmt.Errorf("default group after destroy = %+v, want it kept", g)
			}
			if n := f.count(http.MethodDelete, "/load-balancers/"+id+"/target-groups/"+def); n < 1 {
				return fmt.Errorf("the provider did not try to delete the default group")
			}
			return nil
		},
	})
}

// A load balancer of an older API (no target groups) keeps working; target_group_id stays null.
func TestLoadBalancerOlderAPIWithoutGroups(t *testing.T) {
	f := newFakeAPI(t)
	price, traffic := 2.0, 20.0
	f.mu.Lock()
	id := f.newID()
	f.lbs[id] = &fakeLB{maxTargets: 3, api: loadBalancerAPI{ID: id, Label: "old", Status: "active", Algorithm: "round_robin",
		Plan: "LB-1", Region: "tr-ist-1", IPv4: "198.51.100.9", MonthlyPrice: &price, Currency: "USD", TrafficTb: &traffic,
		ProjectID: int64Ptr(1), Created: "2026-12-01T09:00:00+03:00",
		Listeners: []lbListenerAPI{}, Targets: []lbTargetAPI{}, Certificates: []lbCertificateAPI{}}}
	f.mu.Unlock()
	cfg := f.providerConfig() + `
resource "tres_load_balancer_listener" "pg" {
  load_balancer_id = "` + id + `"
  protocol         = "tcp"
  port             = 5432
}

resource "tres_load_balancer_target" "db" {
  load_balancer_id = "` + id + `"
  ip               = "192.0.2.10"
}

data "tres_load_balancer" "old" {
  id         = "` + id + `"
  depends_on = [tres_load_balancer_listener.pg, tres_load_balancer_target.db]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: cfg,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("tres_load_balancer_listener.pg", "target_group_id"),
				resource.TestCheckNoResourceAttr("tres_load_balancer_target.db", "target_group_id"),
				resource.TestCheckResourceAttr("data.tres_load_balancer.old", "target_groups.#", "0"),
				resource.TestCheckNoResourceAttr("data.tres_load_balancer.old", "default_target_group_id"),
				func(*terraform.State) error {
					for _, k := range []string{"POST /load-balancers/" + id + "/listeners", "POST /load-balancers/" + id + "/targets"} {
						for _, b := range f.bodies[k] {
							if _, ok := b["target_group_id"]; ok {
								return fmt.Errorf("%s sent target_group_id: %v", k, b)
							}
						}
					}
					if strings.Contains(fmt.Sprint(f.calls), "target-groups") {
						return fmt.Errorf("unexpected target group request: %v", f.calls)
					}
					return nil
				},
			),
		}},
	})
}

// Without create_before_destroy, Terraform deletes a removed group before it updates the listener that
// used it: the API refuses (the group is still in use) and the error explains the two ways out.
func TestLoadBalancerGroupRemovalOrder(t *testing.T) {
	f := newFakeAPI(t)
	cfg := func(group, ref bool) string {
		out := f.providerConfig() + `
resource "tres_load_balancer" "web" {
  name               = "web"
  load_balancer_type = "lb-1"
  location           = "tr-ist-1"
}

resource "tres_load_balancer_listener" "pg" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "tcp"
  port             = 6432
`
		if ref {
			out += "  target_group_id  = tres_load_balancer_target_group.pg.target_group_id\n"
		}
		out += "}\n"
		if group {
			out += `
resource "tres_load_balancer_target_group" "pg" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "pg"
}
`
		}
		return out
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg(true, true)},
			{
				Config:      cfg(false, false),
				ExpectError: regexp.MustCompile(`(?s)Target group could not be deleted.*target_group_in_use.*create_before_destroy.*two\s+steps`),
			},
			{
				// Two steps: first the listener...
				Config: cfg(true, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer_listener.pg", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("tres_load_balancer_target_group.pg", plancheck.ResourceActionNoop),
				}},
			},
			{
				// ...then the group.
				Config: cfg(false, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_load_balancer_target_group.pg", plancheck.ResourceActionDestroy),
				}},
				Check: func(*terraform.State) error {
					if n := len(f.loadBalancer().TargetGroups); n != 1 {
						return fmt.Errorf("target groups = %d, want only the default group", n)
					}
					return nil
				},
			},
		},
	})
}
