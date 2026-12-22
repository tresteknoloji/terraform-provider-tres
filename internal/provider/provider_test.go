package provider

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The resource tests run Terraform against an in-memory fake of the Tres API (fake_api_test.go): no
// account, token or network access is needed — only a terraform binary on PATH (or TF_ACC_TERRAFORM_PATH).
var testProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"tres": providerserver.NewProtocol6WithError(New("test")()),
}

func TestMain(m *testing.M) {
	// The fake API settles asynchronous states after a GET or two; poll fast.
	pollInterval = 10 * time.Millisecond
	os.Exit(m.Run())
}

// stateAttr — an attribute of a resource in the state (for PreConfig closures that need IDs).
func stateAttr(s *terraform.State, address, name string) string {
	for _, m := range s.Modules {
		if r, ok := m.Resources[address]; ok && r.Primary != nil {
			return r.Primary.Attributes[name]
		}
	}
	return ""
}

// importID — an ImportStateIdFunc that returns the `id` of the given resource.
func importID(address string) func(*terraform.State) (string, error) {
	return func(s *terraform.State) (string, error) { return stateAttr(s, address, "id"), nil }
}

func TestProviderSendsVersionedUserAgent(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{{
			Config: f.providerConfig() + `data "tres_project" "d" { default = true }`,
			Check:  resource.TestCheckResourceAttr("data.tres_project.d", "name", "Default"),
		}},
	})
	if !strings.HasPrefix(f.userAgent, "terraform-provider-tres/test") {
		t.Fatalf("User-Agent = %q, want terraform-provider-tres/<version>", f.userAgent)
	}
}
