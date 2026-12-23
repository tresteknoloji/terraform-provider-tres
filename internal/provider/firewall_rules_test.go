package provider

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func firewallOrderConfig(f *fakeAPI, rules string) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "tres_firewall" "order" {
  name = "order"
%s
}

resource "tres_firewall" "empty" {
  name = "empty"
}
`, rules)
}

// apiRulePorts — the ports of the firewall's rules in the order the API returns them.
func apiRulePorts(f *fakeAPI, name string) []string {
	var ports []string
	for _, rl := range f.firewallByName(name).RuleSet {
		ports = append(ports, rl.Port)
	}
	return ports
}

func checkRules(address string, rules ...[3]string) resource.TestCheckFunc {
	checks := []resource.TestCheckFunc{resource.TestCheckResourceAttr(address, "rule.#", fmt.Sprint(len(rules)))}
	for i, rl := range rules {
		for j, attr := range []string{"action", "port", "priority"} {
			key := fmt.Sprintf("rule.%d.%s", i, attr)
			if rl[j] == "" {
				checks = append(checks, resource.TestCheckNoResourceAttr(address, key))
			} else {
				checks = append(checks, resource.TestCheckResourceAttr(address, key, rl[j]))
			}
		}
	}
	return resource.ComposeAggregateTestCheckFunc(checks...)
}

// The API returns the rules sorted by priority; a configuration that lists them in another order keeps
// its order (no "inconsistent result after apply", no permanent diff). A firewall without rules keeps a
// null rule list.
func TestFirewallRuleOrder(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_firewall.order"
	outOfOrder := `  rule = [
    { protocol = "tcp", port = "443", priority = 20 },
    { protocol = "tcp", port = "80", priority = 10 },
    { protocol = "tcp", port = "22", source = "203.0.113.0/24" },
  ]`
	changed := `  rule = [
    { action = "deny", protocol = "any", priority = 9999 },
    { protocol = "tcp", port = "8443", priority = 20 },
    { protocol = "tcp", port = "80", priority = 10 },
    { protocol = "tcp", port = "22", source = "203.0.113.0/24" },
  ]`
	changedRules := checkRules(addr,
		[3]string{"deny", "", "9999"}, [3]string{"allow", "8443", "20"}, [3]string{"allow", "80", "10"}, [3]string{"allow", "22", "40"})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: firewallOrderConfig(f, outOfOrder),
				Check: resource.ComposeAggregateTestCheckFunc(
					// The configured order, with the priority the API assigned to the third rule.
					checkRules(addr, [3]string{"allow", "443", "20"}, [3]string{"allow", "80", "10"}, [3]string{"allow", "22", "30"}),
					resource.TestCheckNoResourceAttr("tres_firewall.empty", "rule.#"),
					func(*terraform.State) error {
						if got := fmt.Sprint(apiRulePorts(f, "order")); got != "[80 443 22]" {
							return fmt.Errorf("API rule order = %s, want [80 443 22] (sorted by priority)", got)
						}
						return nil
					},
				),
			},
			{
				// Refreshed: still the same rules → no diff.
				Config: firewallOrderConfig(f, outOfOrder),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
			{
				// A rule change (the list still out of priority order) is applied and keeps the order.
				Config: firewallOrderConfig(f, changed),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					changedRules,
					func(*terraform.State) error {
						if got := fmt.Sprint(apiRulePorts(f, "order")); got != "[80 8443 22 ]" {
							return fmt.Errorf("API rule order = %s, want [80 8443 22 ]", got)
						}
						return nil
					},
				),
			},
			{
				// Rules changed outside Terraform → drift (the API's rules are not the planned ones), put back.
				PreConfig: func() {
					f.setFirewallRulesOutside("order",
						firewallRuleAPI{Action: "allow", Protocol: "tcp", Port: "80", Source: "0.0.0.0/0", Priority: 10},
						firewallRuleAPI{Action: "allow", Protocol: "tcp", Port: "3306", Source: "10.0.0.0/8", Priority: 15})
				},
				Config: firewallOrderConfig(f, changed),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					changedRules,
					func(*terraform.State) error {
						if got := fmt.Sprint(apiRulePorts(f, "order")); got != "[80 8443 22 ]" {
							return fmt.Errorf("API rule order = %s, want [80 8443 22 ]", got)
						}
						return nil
					},
				),
			},
			{
				// A priority changed outside Terraform is drift too.
				PreConfig: func() {
					f.setFirewallRulesOutside("order",
						firewallRuleAPI{Action: "allow", Protocol: "tcp", Port: "80", Source: "0.0.0.0/0", Priority: 11},
						firewallRuleAPI{Action: "allow", Protocol: "tcp", Port: "8443", Source: "0.0.0.0/0", Priority: 20},
						firewallRuleAPI{Action: "allow", Protocol: "tcp", Port: "22", Source: "203.0.113.0/24", Priority: 40},
						firewallRuleAPI{Action: "deny", Protocol: "any", Source: "0.0.0.0/0", Priority: 9999})
				},
				Config: firewallOrderConfig(f, changed),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: changedRules,
			},
			{
				// All rules removed (no rule argument): an empty rule set, and the state stays null.
				Config: firewallOrderConfig(f, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "rule.#"),
					func(s *terraform.State) error {
						b := f.lastBody(http.MethodPut, "/firewalls/"+stateAttr(s, addr, "id"))
						if rules, ok := b["rules"].([]any); !ok || len(rules) != 0 {
							return fmt.Errorf("PUT body = %v, want rules = []", b)
						}
						if n := len(f.firewallByName("order").RuleSet); n != 0 {
							return fmt.Errorf("%d rules left, want none", n)
						}
						return nil
					},
				),
			},
			{
				// An explicitly empty list stays an empty list.
				Config: firewallOrderConfig(f, `  rule = []`),
				Check:  resource.TestCheckResourceAttr(addr, "rule.#", "0"),
			},
			{ResourceName: "tres_firewall.empty", ImportState: true, ImportStateVerify: true},
		},
	})
}

func TestKeepRuleOrder(t *testing.T) {
	rule := func(port string, prio int64) firewallRuleModel {
		return firewallRuleModel{
			Action: types.StringValue("allow"), Protocol: types.StringValue("tcp"), Port: stringOrNull(port),
			Source: types.StringValue("0.0.0.0/0"), Priority: types.Int64Value(prio),
		}
	}
	auto := func(port string) firewallRuleModel { // priority assigned by the API: unknown in the plan
		r := rule(port, 0)
		r.Priority = types.Int64Unknown()
		return r
	}
	r := rule
	for _, tc := range []struct {
		name            string
		want, got, keep []firewallRuleModel
	}{
		{"same order", []firewallRuleModel{r("80", 10), r("443", 20)}, []firewallRuleModel{r("80", 10), r("443", 20)}, []firewallRuleModel{r("80", 10), r("443", 20)}},
		{"other order", []firewallRuleModel{r("443", 20), r("80", 10)}, []firewallRuleModel{r("80", 10), r("443", 20)}, []firewallRuleModel{r("443", 20), r("80", 10)}},
		{"assigned priority", []firewallRuleModel{auto("22"), r("80", 5)}, []firewallRuleModel{r("80", 5), r("22", 10)}, []firewallRuleModel{r("22", 10), r("80", 5)}},
		{"known priorities match first", []firewallRuleModel{auto("80"), r("80", 10)}, []firewallRuleModel{r("80", 10), r("80", 20)}, []firewallRuleModel{r("80", 20), r("80", 10)}},
		{"identical rules", []firewallRuleModel{auto("80"), auto("80")}, []firewallRuleModel{r("80", 10), r("80", 20)}, []firewallRuleModel{r("80", 10), r("80", 20)}},
		{"other rules", []firewallRuleModel{r("443", 20), r("80", 10)}, []firewallRuleModel{r("80", 10), r("3306", 15)}, []firewallRuleModel{r("80", 10), r("3306", 15)}},
		{"other priority", []firewallRuleModel{r("443", 20), r("80", 10)}, []firewallRuleModel{r("80", 11), r("443", 20)}, []firewallRuleModel{r("80", 11), r("443", 20)}},
		{"other length", []firewallRuleModel{r("80", 10)}, []firewallRuleModel{r("80", 10), r("443", 20)}, []firewallRuleModel{r("80", 10), r("443", 20)}},
		{"imported (no prior rules)", nil, []firewallRuleModel{r("80", 10)}, []firewallRuleModel{r("80", 10)}},
		{"null stays null", nil, []firewallRuleModel{}, nil},
		{"empty stays empty", []firewallRuleModel{}, []firewallRuleModel{}, []firewallRuleModel{}},
	} {
		got := keepRuleOrder(tc.want, tc.got)
		ok := len(got) == len(tc.keep) && (got == nil) == (tc.keep == nil)
		for i := 0; ok && i < len(got); i++ {
			ok = got[i] == tc.keep[i]
		}
		if !ok {
			t.Errorf("%s: keepRuleOrder = %v, want %v", tc.name, got, tc.keep)
		}
	}
}
