package provider

import (
	"context"
	"encoding/base64"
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

const userDataNginx = "#cloud-config\npackages:\n  - nginx\nruncmd:\n  - systemctl enable --now nginx\n"

// userDataServer — one server; extra is placed inside the resource block (e.g. a user_data line).
func userDataServer(f *fakeAPI, image, extra string) string {
	return f.providerConfig() + `
resource "tres_server" "web" {
  name        = "web-1"
  location    = "tr-ist-1"
  image       = "` + image + `"
  server_type = "TRS-1"
` + extra + `
}
`
}

// userDataLine — `user_data = "<s>"` as an HCL string (escaped; the tests use no ${ or %{ sequences).
func userDataLine(s string) string {
	return "  user_data = " + strconv.Quote(s) + "\n"
}

// allBodies — the JSON bodies of every "METHOD /path" request so far.
func (f *fakeAPI) allBodies(method, path string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.bodies[method+" "+path]...)
}

func checkCreateUserData(f *fakeAPI, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		b := f.lastBody(http.MethodPost, "/servers")
		if got, ok := b["user_data"]; !ok || got != want {
			return fmt.Errorf("create body user_data = %q (sent: %v), want %q", got, ok, want)
		}
		return nil
	}
}

// Created with user_data → no diff on refresh → line endings / blank space only: in place → another value:
// replaced → removed: in place → added back to the existing server: in place (recorded only). No change is
// ever sent with PUT /servers/{id}.
func TestServerUserData(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	const caddy = "#cloud-config\npackages:\n  - caddy\n"
	crlf := "\ufeff  " + strings.ReplaceAll(userDataNginx, "\n", "\r\n") + "  \r\n"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: userDataServer(f, "ubuntu-24.04", userDataLine(userDataNginx)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "user_data", userDataNginx),
					checkCreateUserData(f, userDataNginx),
				),
			},
			{
				// The API never returns user_data: a refresh keeps the configured value — no diff.
				Config: userDataServer(f, "ubuntu-24.04", userDataLine(userDataNginx)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
			{
				// CRLF line endings, a BOM and blank space around the text: the server would receive the same
				// user data — recorded in place, the server is kept.
				Config: userDataServer(f, "ubuntu-24.04", userDataLine(crlf)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "user_data", crlf),
			},
			{
				// Another value: cloud-init only runs at creation, so the server is recreated with it.
				Config: userDataServer(f, "ubuntu-24.04", userDataLine(caddy)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "user_data", caddy),
					checkCreateUserData(f, caddy),
				),
			},
			{
				// Removed: nothing to undo on the server — in place.
				Config: userDataServer(f, "ubuntu-24.04", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckNoResourceAttr(addr, "user_data"),
			},
			{
				// Added to the existing server: recorded only (a warning says it did not run) — in place.
				Config: userDataServer(f, "ubuntu-24.04", userDataLine(userDataNginx)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "user_data", userDataNginx),
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 2 {
		t.Fatalf("servers created = %d, want 2 (the first one + the replacement for the new user_data)", n)
	}
	if n := f.count(http.MethodDelete, "/servers/*"); n != 2 {
		t.Fatalf("servers deleted = %d, want 2 (the replaced one + the destroy at the end)", n)
	}
	if n := f.count(http.MethodPut, "/servers/*"); n != 0 {
		t.Fatalf("server updates = %d, want 0 (user_data is never sent with PUT)", n)
	}
}

// Without user_data — or with only blank space — the create request has no user_data. A script may be
// indented with tabs; an image that does not report supports_user_data (older API) is left to the API.
func TestServerUserDataSentOnlyWhenSet(t *testing.T) {
	f := newFakeAPI(t)
	const script = "#!/bin/sh\nif true; then\n\techo hello > /root/hello\nfi\n"
	cfg := f.providerConfig() + `
resource "tres_server" "plain" {
  name        = "plain"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

resource "tres_server" "blank" {
  name        = "blank"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
` + userDataLine("  \n\t\n") + `
}

resource "tres_server" "script" {
  name        = "script"
  location    = "tr-ist-1"
  image       = "legacy-os-1"
  server_type = "TRS-1"
` + userDataLine(script) + `
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: func(*terraform.State) error {
					bodies := f.allBodies(http.MethodPost, "/servers")
					if len(bodies) != 3 {
						return fmt.Errorf("create requests = %d, want 3", len(bodies))
					}
					for _, b := range bodies {
						ud, sent := b["user_data"]
						switch b["name"] {
						case "plain", "blank":
							if sent {
								return fmt.Errorf("%s: user_data must not be sent, got %q", b["name"], ud)
							}
						case "script":
							if ud != script {
								return fmt.Errorf("script: user_data = %q, want %q", ud, script)
							}
						}
					}
					return nil
				},
			},
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
		},
	})
}

// Invalid user data and user data on an image that does not run cloud-init fail at plan time — nothing is
// created.
func TestServerUserDataValidation(t *testing.T) {
	f := newFakeAPI(t)
	big := "#cloud-config\n" + strings.Repeat("a", userDataMaxBytes)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      userDataServer(f, "ubuntu-24.04", userDataLine("#cloud-config\npackages:\n\t- nginx\n")),
				ExpectError: regexp.MustCompile(`(?s)Invalid user_data.*Line 3 of user_data starts with a tab`),
			},
			{
				Config:      userDataServer(f, "ubuntu-24.04", userDataLine("#include\nhttps://example.com/cloud-config.yaml\n")),
				ExpectError: regexp.MustCompile(`(?s)Invalid user_data.*format is not supported: #include`),
			},
			{
				Config:      userDataServer(f, "ubuntu-24.04", userDataLine("## template: jinja\n#cloud-config\nhostname: {{ v1.local_hostname }}\n")),
				ExpectError: regexp.MustCompile(`(?s)Invalid user_data.*Jinja template`),
			},
			{
				Config:      userDataServer(f, "ubuntu-24.04", userDataLine(big)),
				ExpectError: regexp.MustCompile(`(?s)Invalid user_data.*at most 262144 bytes \(256 KB\)`),
			},
			{
				Config:      userDataServer(f, "windows-2022", userDataLine(userDataNginx)),
				ExpectError: regexp.MustCompile(`(?s)user_data is not supported on this image.*windows-2022`),
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 0 {
		t.Fatalf("servers created = %d, want 0", n)
	}
}

// A replacement onto an image without cloud-init fails at plan time — before the current server is destroyed.
func TestServerUserDataImageCheckedBeforeReplacement(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: userDataServer(f, "ubuntu-24.04", userDataLine(userDataNginx))},
			{
				Config:      userDataServer(f, "windows-2022", userDataLine(userDataNginx)),
				ExpectError: regexp.MustCompile(`user_data is not supported on this image`),
			},
			{
				// Without user_data the image change is an ordinary replacement.
				Config: userDataServer(f, "windows-2022", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("tres_server.web", plancheck.ResourceActionReplace),
				}},
			},
		},
	})
	if n := f.count(http.MethodPost, "/servers"); n != 2 {
		t.Fatalf("servers created = %d, want 2", n)
	}
}

// When the images cannot be listed the API decides: its 422 (errors.user_data) fails the create.
func TestServerUserDataImageListUnavailable(t *testing.T) {
	f := newFakeAPI(t)
	f.fail(http.MethodGet, "/images", http.StatusInternalServerError, "server_error", 100)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      userDataServer(f, "windows-2022", userDataLine(userDataNginx)),
				ExpectError: regexp.MustCompile(`(?s)Server could not be created.*user_data.*validation_failed`),
			},
		},
	})
	if s, _, _, _ := f.resourceCounts(); s != 0 {
		t.Fatalf("servers = %d, want 0", s)
	}
}

// A server created outside Terraform is imported with user_data in the configuration: adopted in place —
// it is not recreated (the API cannot report the user data it was created with).
func TestServerUserDataImportAdoption(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_server.web"
	id := f.addServer(serverAPI{Name: "web-1", Status: "running", Region: "tr-ist-1", VCPU: 1, RAMGb: 2, DiskGb: 40,
		ServerType: strPtr("TRS-1"), ProjectID: int64Ptr(1), PrimaryIP: "192.0.2.10", MonthlyPrice: 1.5})
	cfg := f.providerConfig() + `
import {
  to = tres_server.web
  id = "` + id + `"
}
` + strings.TrimPrefix(userDataServer(f, "ubuntu-24.04", userDataLine(userDataNginx)), f.providerConfig())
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
					resource.TestCheckResourceAttr(addr, "user_data", userDataNginx),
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
	// (the DELETE at the end is the test framework destroying what it created)
	if n := f.count(http.MethodPut, "/servers/*") + f.count(http.MethodPost, "/servers/*"); n != 0 {
		t.Fatalf("server changes = %d, want 0", n)
	}
}

// The warning for user_data added to an existing server — driven through the provider protocol, since the
// test framework does not expose warnings.
func TestServerUserDataAddedToExistingServerWarns(t *testing.T) {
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
	server := func(userData types.String) serverModel {
		return serverModel{
			ID: types.StringValue(id), Name: types.StringValue("web-1"), Location: types.StringValue("tr-ist-1"),
			Image: types.StringValue("ubuntu-24.04"), ServerType: types.StringValue("TRS-1"),
			SSHKeys: types.ListNull(types.StringType), IPv4: types.BoolValue(true), IPv6: types.BoolValue(false),
			Password: types.StringNull(), UserData: userData, ProjectID: types.Int64Value(1), FirewallID: types.StringValue(""),
			Status: types.StringValue("running"), Region: types.StringValue("tr-ist-1"),
			VCPU: types.Int64Value(1), RAMGb: types.Float64Value(2), DiskGb: types.Int64Value(40),
			IPv4Address: types.StringValue("192.0.2.10"), IPv6Address: types.StringValue(""), MonthlyPrice: types.Float64Value(1.5),
			RootPassword: types.StringNull(), Networks: types.ListValueMust(serverNetworkObjType, []attr.Value{}),
			BackupAuto: types.BoolValue(false), BackupFrequency: types.StringValue("daily"), BackupRetention: types.Int64Value(7),
		}
	}
	config := func(userData types.String) serverModel {
		return serverModel{
			Name: types.StringValue("web-1"), Location: types.StringValue("tr-ist-1"), Image: types.StringValue("ubuntu-24.04"),
			ServerType: types.StringValue("TRS-1"), UserData: userData,
			SSHKeys: types.ListNull(types.StringType), Networks: types.ListNull(serverNetworkObjType),
		}
	}

	for _, tc := range []struct {
		name           string
		prior, planned types.String
		warn           bool
	}{
		{"added", types.StringNull(), types.StringValue(userDataNginx), true},
		{"added to blank", types.StringValue(" \n"), types.StringValue(userDataNginx), true},
		{"removed", types.StringValue(userDataNginx), types.StringNull(), false},
		{"line endings only", types.StringValue(userDataNginx), types.StringValue(strings.ReplaceAll(userDataNginx, "\n", "\r\n")), false},
		{"blank added", types.StringNull(), types.StringValue("  "), false},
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
					if d.Summary == "user_data was not run on the existing server" &&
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
			if d := (tfsdk.State{Schema: rs.Schema, Raw: raw}).GetAttribute(ctx, path.Root("user_data"), &got); d.HasError() {
				t.Fatalf("new state: %v", d)
			}
			if !got.Equal(tc.planned) {
				t.Fatalf("user_data in the new state = %v, want %v", got, tc.planned)
			}
		})
	}
	if n := f.count(http.MethodPut, "/servers/*") + f.count(http.MethodPost, "/servers") + f.count(http.MethodPost, "/servers/*"); n != 0 {
		t.Fatalf("server changes sent = %d, want 0 (user_data changes are never sent to an existing server)", n)
	}
}

func TestUserDataReplaces(t *testing.T) {
	v := types.StringValue
	null, unknown := types.StringNull(), types.StringUnknown()
	for _, tc := range []struct {
		name           string
		prior, planned types.String
		want           bool
	}{
		{"null → value (import / older provider / added later)", null, v(userDataNginx), false},
		{"blank → value", v("  \n"), v(userDataNginx), false},
		{"null → unknown", null, unknown, false},
		{"value → null (removed)", v(userDataNginx), null, false},
		{"value → blank (removed)", v(userDataNginx), v(" \r\n "), false},
		{"unchanged", v(userDataNginx), v(userDataNginx), false},
		{"CRLF line endings", v(userDataNginx), v(strings.ReplaceAll(userDataNginx, "\n", "\r\n")), false},
		{"BOM and blank space around", v(userDataNginx), v("\ufeff\n  " + userDataNginx + "\n\n"), false},
		{"another value", v(userDataNginx), v("#cloud-config\npackages: [caddy]\n"), true},
		{"indentation inside changed", v("#cloud-config\na:\n  b: 1\n"), v("#cloud-config\na:\n    b: 1\n"), true},
		{"value → unknown", v(userDataNginx), unknown, true},
	} {
		if got := userDataReplaces(tc.prior, tc.planned); got != tc.want {
			t.Errorf("%s: replaces = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUserDataPlanModifierCreateAndDestroy(t *testing.T) {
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
		{"create", absent, present, types.StringNull(), types.StringValue(userDataNginx), false},
		{"destroy", present, absent, types.StringValue(userDataNginx), types.StringNull(), false},
		{"update with another value", present, present, types.StringValue(userDataNginx), types.StringValue("#!/bin/sh\necho hi\n"), true},
	} {
		req := planmodifier.StringRequest{
			Path:       path.Root("user_data"),
			State:      tfsdk.State{Raw: tc.state},
			Plan:       tfsdk.Plan{Raw: tc.plan},
			StateValue: tc.prior,
			PlanValue:  tc.change,
		}
		resp := &planmodifier.StringResponse{PlanValue: tc.change}
		userDataReplace{}.PlanModifyString(ctx, req, resp)
		if resp.RequiresReplace != tc.want {
			t.Errorf("%s: RequiresReplace = %v, want %v", tc.name, resp.RequiresReplace, tc.want)
		}
	}
}

func TestValidateUserData(t *testing.T) {
	maxDoc := "#cloud-config\n" + strings.Repeat("a", userDataMaxBytes-len("#cloud-config\n"))
	for _, tc := range []struct {
		name, in, want string // want: "" = valid, otherwise a part of the message
	}{
		{"empty", "", ""},
		{"blank (not sent)", "  \n\t\n", ""},
		{"cloud-config", userDataNginx, ""},
		{"YAML without the header", "packages: [nginx]\n", ""},
		{"script with tabs", "#!/bin/bash\nif true; then\n\techo hi\nfi\n", ""},
		{"script after a BOM and CRLF", "\ufeff#!/bin/sh\r\n\techo hi\r\n", ""},
		{"tab only inside a block value", "#cloud-config\nwrite_files:\n  - path: /etc/x\n    content: |\n      a\tb\n", ""},
		{"blank line with a tab", "#cloud-config\n\t\npackages: [nginx]\n", ""},
		{"leading blank lines and a tab (trimmed away)", "\n\n\tpackages: [nginx]\n", ""},
		{"exactly 256 KB", maxDoc, ""},
		{"tab-indented YAML", "#cloud-config\npackages:\n\t- nginx\n", "Line 3 of user_data starts with a tab"},
		{"tab line counted from the top", "\n\n#cloud-config\n\tfoo: 1\n", "Line 4 of user_data"},
		{"tab line with CRLF endings", "#cloud-config\r\n\tfoo: 1\r\n", "Line 2 of user_data"},
		{"#include", "#include\nhttps://example.com/a.yaml\n", "not supported: #include"},
		{"#include in capitals", "#INCLUDE\nhttps://example.com/a.yaml\n", "not supported: #include"},
		{"#cloud-boothook", "#cloud-boothook\n#!/bin/sh\necho hi\n", "not supported: #cloud-boothook"},
		{"#cloud-config-archive", "#cloud-config-archive\n- type: text/cloud-config\n", "not supported: #cloud-config-archive"},
		{"Jinja template", "## template: jinja\n#cloud-config\n", "Jinja template"},
		{"MIME multipart", "Content-Type: multipart/mixed; boundary=\"x\"\nMIME-Version: 1.0\n", "MIME multipart"},
		{"too large", maxDoc + "a", "at most 262144 bytes (256 KB)"},
		{"comment, then YAML without the header", "# web\n---\npackages: [nginx]\n", ""},
		{"quoted first key", "\"packages\": [nginx]\n", ""},
		{"plain command without #!", "apt-get install -y nginx\n", "was not recognised"},
		{"base64-encoded document", base64.StdEncoding.EncodeToString([]byte(userDataNginx)), "looks base64-encoded"},
		{"base64-encoded script with line breaks", "IyEvYmluL3NoCmVj\naG8gaGkK\n", "looks base64-encoded"},
	} {
		got := validateUserData(tc.in)
		switch {
		case tc.want == "" && got != "":
			t.Errorf("%s: unexpected error %q", tc.name, got)
		case tc.want != "" && !strings.Contains(got, tc.want):
			t.Errorf("%s: error = %q, want it to contain %q", tc.name, got, tc.want)
		}
	}
}
