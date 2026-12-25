package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// ipSourceLine — `ip_source = "<v>"` inside the resource block of userDataServer.
func ipSourceLine(v string) string {
	return "  ip_source = " + strconv.Quote(v) + "\n"
}

// checkCreateIPSource — the last create request sent ip_source = want ("" = not sent at all).
func checkCreateIPSource(f *fakeAPI, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, sent := f.lastBody(http.MethodPost, "/servers")["ip_source"]
		if want == "" {
			if sent {
				return fmt.Errorf("create body ip_source = %v, want it left out", got)
			}
			return nil
		}
		if !sent || got != want {
			return fmt.Errorf("create body ip_source = %v (sent: %v), want %q", got, sent, want)
		}
		return nil
	}
}

// Created with ip_source = "shared" → no diff on refresh (the API never returns it) → "byoip": replaced (a
// new server takes its addresses from the other source) → removed: in place → added back to the existing
// server: in place (recorded only). No change is ever sent with PUT /servers/{id}.
func TestServerIPSource(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: userDataServer(f, "ubuntu-24.04", ipSourceLine("shared")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ip_source", "shared"),
					checkCreateIPSource(f, "shared"),
				),
			},
			{
				Config: userDataServer(f, "ubuntu-24.04", ipSourceLine("shared")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
			{
				Config: userDataServer(f, "ubuntu-24.04", ipSourceLine("byoip")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ip_source", "byoip"),
					checkCreateIPSource(f, "byoip"),
				),
			},
			{
				// Removed: the server keeps its addresses — in place.
				Config: userDataServer(f, "ubuntu-24.04", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckNoResourceAttr(addr, "ip_source"),
			},
			{
				// Added to the existing server: recorded only (a warning says so) — in place.
				Config: userDataServer(f, "ubuntu-24.04", ipSourceLine("shared")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "ip_source", "shared"),
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 2 {
		t.Fatalf("servers created = %d, want 2 (the first one + the replacement for the new ip_source)", n)
	}
	if n := f.count(http.MethodDelete, "/servers/*"); n != 2 {
		t.Fatalf("servers deleted = %d, want 2 (the replaced one + the destroy at the end)", n)
	}
	if n := f.count(http.MethodPut, "/servers/*"); n != 0 {
		t.Fatalf("server updates = %d, want 0 (ip_source is never sent with PUT)", n)
	}
}

// Left out, the create request has no ip_source: the API's default (byoip) applies.
func TestServerIPSourceLeftOut(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: userDataServer(f, "ubuntu-24.04", ""),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("tres_server.web", "ip_source"),
				checkCreateIPSource(f, ""),
			),
		}},
	})
}

func TestServerIPSourceValidation(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      userDataServer(f, "ubuntu-24.04", ipSourceLine("own-block")),
				ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Value Match.*ip_source`),
			},
			{
				Config:      userDataServer(f, "ubuntu-24.04", ipSourceLine("")),
				ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Value Match.*ip_source`),
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 0 {
		t.Fatalf("servers created = %d, want 0", n)
	}
}

// An imported server has no ip_source in the state: the configured value is adopted without a replacement.
func TestServerIPSourceImportAdoption(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	id := f.addServer(serverAPI{Name: "web-1", Status: "running", Region: "tr-ist-1", VCPU: 1, RAMGb: 2, DiskGb: 40,
		ServerType: strPtr("TRS-1"), ProjectID: int64Ptr(1), PrimaryIP: "192.0.2.10", MonthlyPrice: 1.5})
	cfg := f.providerConfig() + `
import {
  to = tres_server.web
  id = "` + id + `"
}
` + strings.TrimPrefix(userDataServer(f, "ubuntu-24.04", ipSourceLine("shared")), f.providerConfig())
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
					resource.TestCheckResourceAttr(addr, "ip_source", "shared"),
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
	if n := f.count(http.MethodPut, "/servers/*") + f.count(http.MethodPost, "/servers/*"); n != 0 {
		t.Fatalf("server changes = %d, want 0", n)
	}
}

// The warning for ip_source added to an existing server — driven through the provider protocol, since the
// test framework does not expose warnings.
func TestServerIPSourceAddedToExistingServerWarns(t *testing.T) {
	f := newFakeAPI(t)
	id := f.addServer(serverAPI{Name: "web-1", Status: "running", Region: "tr-ist-1", VCPU: 1, RAMGb: 2, DiskGb: 40,
		ServerType: strPtr("TRS-1"), ProjectID: int64Ptr(1), PrimaryIP: "192.0.2.10", MonthlyPrice: 1.5})
	ctx := context.Background()

	srv, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	var ps fwprovider.SchemaResponse
	New("test")().Schema(ctx, fwprovider.SchemaRequest{}, &ps)
	pType := ps.Schema.Type().TerraformType(ctx)
	pVals := map[string]tftypes.Value{}
	for name, a := range ps.Schema.Attributes {
		pVals[name] = tftypes.NewValue(a.GetType().TerraformType(ctx), nil)
	}
	pVals["endpoint"] = tftypes.NewValue(tftypes.String, f.endpoint())
	pVals["token"] = tftypes.NewValue(tftypes.String, fakeToken)
	pCfg, err := tfprotov6.NewDynamicValue(pType, tftypes.NewValue(pType, pVals))
	if err != nil {
		t.Fatal(err)
	}
	cr, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{TerraformVersion: "1.15.0", Config: &pCfg})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range cr.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("configure: %s: %s", d.Summary, d.Detail)
		}
	}

	var rs fwresource.SchemaResponse
	NewServerResource().Schema(ctx, fwresource.SchemaRequest{}, &rs)
	rType := rs.Schema.Type().TerraformType(ctx)
	dyn := func(m serverModel) *tfprotov6.DynamicValue {
		t.Helper()
		st := tfsdk.State{Schema: rs.Schema}
		if d := st.Set(ctx, &m); d.HasError() {
			t.Fatalf("state: %v", d)
		}
		v, err := tfprotov6.NewDynamicValue(rType, st.Raw)
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	server := func(ipSource types.String) serverModel {
		return serverModel{
			ID: types.StringValue(id), Name: types.StringValue("web-1"), Location: types.StringValue("tr-ist-1"),
			Image: types.StringValue("ubuntu-24.04"), ServerType: types.StringValue("TRS-1"),
			SSHKeys: types.ListNull(types.StringType), IPv4: types.BoolValue(true), IPv6: types.BoolValue(false),
			Password: types.StringNull(), UserData: types.StringNull(), IPSource: ipSource, ProjectID: types.Int64Value(1), FirewallID: types.StringValue(""),
			Status: types.StringValue("running"), Region: types.StringValue("tr-ist-1"),
			VCPU: types.Int64Value(1), RAMGb: types.Float64Value(2), DiskGb: types.Int64Value(40),
			IPv4Address: types.StringValue("192.0.2.10"), IPv6Address: types.StringValue(""), MonthlyPrice: types.Float64Value(1.5),
			RootPassword: types.StringNull(), Networks: types.ListValueMust(serverNetworkObjType, []attr.Value{}),
			BackupAuto: types.BoolValue(false), BackupFrequency: types.StringValue("daily"), BackupRetention: types.Int64Value(7),
		}
	}
	config := func(ipSource types.String) serverModel {
		return serverModel{
			Name: types.StringValue("web-1"), Location: types.StringValue("tr-ist-1"), Image: types.StringValue("ubuntu-24.04"),
			ServerType: types.StringValue("TRS-1"), UserData: types.StringNull(), IPSource: ipSource,
			SSHKeys: types.ListNull(types.StringType), Networks: types.ListNull(serverNetworkObjType),
		}
	}

	for _, tc := range []struct {
		name           string
		prior, planned types.String
		warn           bool
	}{
		{"shared added", types.StringNull(), types.StringValue("shared"), true},
		{"byoip added", types.StringNull(), types.StringValue("byoip"), true},
		{"removed", types.StringValue("shared"), types.StringNull(), false},
		{"unchanged", types.StringValue("shared"), types.StringValue("shared"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ar, err := srv.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
				TypeName:     "tres_server",
				PriorState:   dyn(server(tc.prior)),
				PlannedState: dyn(server(tc.planned)),
				Config:       dyn(config(tc.planned)),
			})
			if err != nil {
				t.Fatal(err)
			}
			warned := false
			for _, d := range ar.Diagnostics {
				switch d.Severity {
				case tfprotov6.DiagnosticSeverityError:
					t.Fatalf("error: %s: %s", d.Summary, d.Detail)
				case tfprotov6.DiagnosticSeverityWarning:
					if d.Summary == "ip_source was not applied to the existing server" &&
						strings.Contains(d.Detail, `server "web-1"`) && strings.Contains(d.Detail, "terraform apply -replace=") {
						warned = true
					}
				}
			}
			if warned != tc.warn {
				t.Fatalf("warning = %v, want %v (diagnostics: %v)", warned, tc.warn, ar.Diagnostics)
			}
			raw, err := ar.NewState.Unmarshal(rType)
			if err != nil {
				t.Fatal(err)
			}
			var got types.String
			if d := (tfsdk.State{Schema: rs.Schema, Raw: raw}).GetAttribute(ctx, path.Root("ip_source"), &got); d.HasError() {
				t.Fatalf("new state: %v", d)
			}
			if !got.Equal(tc.planned) {
				t.Fatalf("ip_source in the new state = %v, want %v", got, tc.planned)
			}
		})
	}
	if n := f.count(http.MethodPut, "/servers/*") + f.count(http.MethodPost, "/servers") + f.count(http.MethodPost, "/servers/*"); n != 0 {
		t.Fatalf("server changes sent = %d, want 0 (ip_source changes are never sent to an existing server)", n)
	}
}

func TestIPSourceReplaces(t *testing.T) {
	v := types.StringValue
	null, unknown := types.StringNull(), types.StringUnknown()
	for _, tc := range []struct {
		name           string
		prior, planned types.String
		want           bool
	}{
		{"null → shared (import / older provider / added later)", null, v("shared"), false},
		{"null → byoip", null, v("byoip"), false},
		{"null → unknown", null, unknown, false},
		{"empty → shared", v(""), v("shared"), false},
		{"shared → null (removed)", v("shared"), null, false},
		{"unchanged", v("shared"), v("shared"), false},
		{"shared → byoip", v("shared"), v("byoip"), true},
		{"byoip → shared", v("byoip"), v("shared"), true},
		{"shared → unknown", v("shared"), unknown, true},
	} {
		if got := ipSourceReplaces(tc.prior, tc.planned); got != tc.want {
			t.Errorf("%s: replaces = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestIPSourcePlanModifierCreateAndDestroy(t *testing.T) {
	ctx := context.Background()
	obj := tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}
	present := tftypes.NewValue(obj, map[string]tftypes.Value{})
	absent := tftypes.NewValue(obj, nil)
	for _, tc := range []struct {
		name          string
		state, plan   tftypes.Value
		prior, change types.String
		want          bool
	}{
		{"create", absent, present, types.StringNull(), types.StringValue("shared"), false},
		{"destroy", present, absent, types.StringValue("shared"), types.StringNull(), false},
		{"update with another value", present, present, types.StringValue("byoip"), types.StringValue("shared"), true},
	} {
		req := planmodifier.StringRequest{
			Path:       path.Root("ip_source"),
			State:      tfsdk.State{Raw: tc.state},
			Plan:       tfsdk.Plan{Raw: tc.plan},
			StateValue: tc.prior,
			PlanValue:  tc.change,
		}
		resp := &planmodifier.StringResponse{PlanValue: tc.change}
		ipSourceReplace{}.PlanModifyString(ctx, req, resp)
		if resp.RequiresReplace != tc.want {
			t.Errorf("%s: RequiresReplace = %v, want %v", tc.name, resp.RequiresReplace, tc.want)
		}
	}
}
