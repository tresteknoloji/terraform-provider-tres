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

func netAttachConfig(f *fakeAPI, extra string) string {
	return f.providerConfig() + `
resource "tres_server" "app" {
  name        = "app-1"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

resource "tres_network" "internal" {
  name = "internal"
  cidr = "10.20.0.0/16"
}
` + extra
}

func netAttachment(ip string) string {
	if ip != "" {
		ip = fmt.Sprintf("  ip         = %q\n", ip)
	}
	return `
resource "tres_network_attachment" "app" {
  network_id = tres_network.internal.id
  server_id  = tres_server.app.id
` + ip + `}
`
}

func TestNetworkAttachment(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_network_attachment.app"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Created together with the server and the network: waits until the new server has
				// provisioned, then attaches it with an automatic address.
				Config: netAttachConfig(f, netAttachment("")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ip", "10.20.0.10"),
					resource.TestCheckResourceAttr(addr, "status", "attached"),
					resource.TestCheckResourceAttrPair(addr, "network_id", "tres_network.internal", "id"),
					resource.TestCheckResourceAttrPair(addr, "server_id", "tres_server.app", "id"),
					func(s *terraform.State) error {
						netID, srvID := stateAttr(s, "tres_network.internal", "id"), stateAttr(s, "tres_server.app", "id")
						if got := stateAttr(s, addr, "id"); got != netID+"/"+srvID {
							return fmt.Errorf("id = %q, want %s/%s", got, netID, srvID)
						}
						b := f.lastBody(http.MethodPost, "/networks/"+netID+"/actions/attach")
						if b["server_id"] != srvID {
							return fmt.Errorf("attach body = %v", b)
						}
						if _, ok := b["ip"]; ok {
							return fmt.Errorf("no ip is configured, none may be sent: %v", b)
						}
						if got := f.attachmentsOf(srvID); got[netID] != "10.20.0.10" {
							return fmt.Errorf("attachments of the server = %v", got)
						}
						return nil
					},
				),
			},
			{
				// After a refresh the network and the server report the attachment - without a diff.
				Config: netAttachConfig(f, netAttachment("")+`
data "tres_network" "internal" {
  id         = tres_network.internal.id
  depends_on = [tres_network_attachment.app]
}

data "tres_server" "app" {
  id         = tres_server.app.id
  depends_on = [tres_network_attachment.app]
}
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_network.internal", "servers.#", "1"),
					resource.TestCheckResourceAttrPair("tres_network.internal", "servers.0.server_id", "tres_server.app", "id"),
					resource.TestCheckResourceAttr("tres_network.internal", "servers.0.name", "app-1"),
					resource.TestCheckResourceAttr("tres_network.internal", "servers.0.ip", "10.20.0.10"),
					resource.TestCheckResourceAttr("tres_network.internal", "servers.0.status", "attached"),
					resource.TestCheckResourceAttr("tres_server.app", "networks.#", "1"),
					resource.TestCheckResourceAttrPair("tres_server.app", "networks.0.id", "tres_network.internal", "id"),
					resource.TestCheckResourceAttr("tres_server.app", "networks.0.name", "internal"),
					resource.TestCheckResourceAttr("tres_server.app", "networks.0.ip", "10.20.0.10"),
					resource.TestCheckResourceAttr("tres_server.app", "networks.0.status", "attached"),
					resource.TestCheckResourceAttr("data.tres_network.internal", "servers.#", "1"),
					resource.TestCheckResourceAttr("data.tres_network.internal", "servers.0.ip", "10.20.0.10"),
					resource.TestCheckResourceAttr("data.tres_server.app", "networks.#", "1"),
					resource.TestCheckResourceAttrPair("data.tres_server.app", "networks.0.id", "tres_network.internal", "id"),
				),
			},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{
				ResourceName:  addr,
				ImportState:   true,
				ImportStateId: "just-a-network-id",
				ExpectError:   regexp.MustCompile(`(?s)Invalid import ID.*<network_id>/<server_id>`),
			},
			{
				// A fixed address: detached and attached again with it.
				Config: netAttachConfig(f, netAttachment("10.20.5.5")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
					plancheck.ExpectResourceAction("tres_server.app", plancheck.ResourceActionNoop),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ip", "10.20.5.5"),
					func(s *terraform.State) error {
						netID := stateAttr(s, "tres_network.internal", "id")
						if b := f.lastBody(http.MethodPost, "/networks/"+netID+"/actions/attach"); b["ip"] != "10.20.5.5" {
							return fmt.Errorf("attach body = %v", b)
						}
						if n := f.count(http.MethodPost, "/networks/"+netID+"/actions/detach"); n != 1 {
							return fmt.Errorf("detach requests = %d, want 1", n)
						}
						return nil
					},
				),
			},
			{
				// Removing ip from the configuration keeps the attachment and its address.
				Config: netAttachConfig(f, netAttachment("")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.TestCheckResourceAttr(addr, "ip", "10.20.5.5"),
			},
			{
				// Not a single IPv4 address → rejected before anything is sent.
				Config:      netAttachConfig(f, netAttachment("10.20.0.0/24")),
				ExpectError: regexp.MustCompile(`Invalid IPv4 address`),
			},
			{
				Config:      netAttachConfig(f, netAttachment("fd00::5")),
				ExpectError: regexp.MustCompile(`Invalid IPv4 address`),
			},
			{
				// An address outside the network's range → 422 invalid_ip from the API.
				Config: netAttachConfig(f, netAttachment("")+`
resource "tres_network" "other" {
  name = "other"
  cidr = "10.30.0.0/16"
}

resource "tres_network_attachment" "other" {
  network_id = tres_network.other.id
  server_id  = tres_server.app.id
  ip         = "192.168.1.5"
}
`),
				ExpectError: regexp.MustCompile(`(?s)Server could not be attached to the network.*invalid_ip`),
			},
			{
				// The server can be attached to several networks, one attachment each.
				Config: netAttachConfig(f, netAttachment("")+`
resource "tres_network" "other" {
  name = "other"
  cidr = "10.30.0.0/16"
}

resource "tres_network_attachment" "other" {
  network_id = tres_network.other.id
  server_id  = tres_server.app.id
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_network_attachment.other", "ip", "10.30.0.10"),
					func(s *terraform.State) error {
						if got := f.attachmentsOf(stateAttr(s, "tres_server.app", "id")); len(got) != 2 {
							return fmt.Errorf("attachments of the server = %v, want 2", got)
						}
						return nil
					},
				),
			},
			{
				// Removing an attachment detaches the server from that network only.
				Config: netAttachConfig(f, netAttachment("")),
				Check: func(s *terraform.State) error {
					got := f.attachmentsOf(stateAttr(s, "tres_server.app", "id"))
					if len(got) != 1 || got[stateAttr(s, "tres_network.internal", "id")] != "10.20.5.5" {
						return fmt.Errorf("attachments of the server = %v, want only the internal network", got)
					}
					return nil
				},
			},
		},
	})
	// The final destroy detaches the server before it deletes the network (which refuses while in use).
	if servers, networks, _, _ := f.resourceCounts(); servers != 0 || networks != 0 || f.attachmentCount() != 0 {
		t.Fatalf("left behind: %d servers, %d networks, %d attachments", servers, networks, f.attachmentCount())
	}
}

// Detached outside Terraform → planned again; the API reports the server not ready for a moment → waited for.
func TestNetworkAttachmentDetachedOutsideAndNotReady(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_network_attachment.app"
	attachPath := func() string { return "/networks/" + f.networkByName("internal").ID + "/actions/attach" }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: netAttachConfig(f, ``)},
			{
				// 409 server_not_ready twice: the provider keeps waiting instead of failing.
				PreConfig: func() { f.fail(http.MethodPost, attachPath(), http.StatusConflict, "server_not_ready", 2) },
				Config:    netAttachConfig(f, netAttachment("")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ip", "10.20.0.10"),
					func(*terraform.State) error {
						if n := f.count(http.MethodPost, attachPath()); n != 3 {
							return fmt.Errorf("attach requests = %d, want 3 (2 × not ready, then attached)", n)
						}
						return nil
					},
				),
			},
			{
				PreConfig: func() { f.detachOutside(f.serverByName("app-1").api.ID) },
				Config:    netAttachConfig(f, netAttachment("")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "status", "attached"),
			},
			{
				// Detached outside Terraform and gone from the API by the time Terraform destroys it:
				// not_attached (404) is not an error.
				PreConfig: func() { f.detachOutside(f.serverByName("app-1").api.ID) },
				Config:    netAttachConfig(f, ``),
			},
		},
	})
}

// API 1.18.0: the attach answer is "attaching" and the interface is set up in the background; creating the
// resource waits until it is "attached", so whatever depends on the private address finds it working.
func TestNetworkAttachmentWaitsUntilReady(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_network_attachment.app"
	netPath := func() string { return "/networks/" + f.networkByName("internal").ID }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: netAttachConfig(f, ``)},
			{
				PreConfig: func() { f.setAttachSettle(3, false) },
				Config:    netAttachConfig(f, netAttachment("")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "status", "attached"),
					resource.TestCheckResourceAttr(addr, "ip", "10.20.0.10"),
					func(*terraform.State) error {
						if n := f.count(http.MethodGet, netPath()); n < 4 {
							return fmt.Errorf("network reads = %d, want at least 4 (3 × attaching, then attached)", n)
						}
						return nil
					},
				),
			},
			{
				Config: netAttachConfig(f, netAttachment("")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
		},
	})
}

// The interface could not be set up (status error): the apply fails, the attachment stays in the state as
// tainted, and the next apply detaches it and attaches it again.
func TestNetworkAttachmentErrorIsReplaced(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_network_attachment.app"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: netAttachConfig(f, ``)},
			{
				PreConfig:   func() { f.setAttachSettle(1, true) },
				Config:      netAttachConfig(f, netAttachment("")),
				ExpectError: regexp.MustCompile(`(?s)could not be set up on the server.*Apply again`),
			},
			{
				PreConfig: func() { f.setAttachSettle(1, false) },
				Config:    netAttachConfig(f, netAttachment("")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "status", "attached"),
					func(*terraform.State) error {
						if n := f.attachmentCount(); n != 1 {
							return fmt.Errorf("attachments = %d, want 1 (the failed one was detached)", n)
						}
						return nil
					},
				),
			},
		},
	})
	if f.attachmentCount() != 0 {
		t.Fatalf("attachments left = %d, want 0", f.attachmentCount())
	}
}

// Attached outside Terraform (e.g. in the panel): the resource adopts it instead of failing with
// already_attached - unless it is configured with another address.
func TestNetworkAttachmentAdoptsExisting(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_network_attachment.app"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: netAttachConfig(f, ``)},
			{
				PreConfig:   func() { f.attachOutside("internal", "app-1", "10.20.0.77") },
				Config:      netAttachConfig(f, netAttachment("10.20.0.5")),
				ExpectError: regexp.MustCompile(`(?s)already attached to this network with the private IP 10\.20\.0\.77`),
			},
			{
				Config: netAttachConfig(f, netAttachment("")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "ip", "10.20.0.77"),
					resource.TestCheckResourceAttr(addr, "status", "attached"),
				),
			},
			{
				Config: netAttachConfig(f, netAttachment("")),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
		},
	})
	if f.attachmentCount() != 0 {
		t.Fatalf("attachments left = %d, want 0", f.attachmentCount())
	}
}

// A network that still has servers attached is not deleted (409 network_in_use); the error says how to
// avoid it.
func TestNetworkDeleteInUse(t *testing.T) {
	f := newFakeAPI(t)
	serverOnly := f.providerConfig() + `
resource "tres_server" "app" {
  name        = "app-1"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: netAttachConfig(f, ``)},
			{
				// Attached outside Terraform (not with tres_network_attachment): the network stays.
				PreConfig:   func() { f.attachOutside("internal", "app-1", "10.20.0.9") },
				Config:      serverOnly,
				ExpectError: regexp.MustCompile(`(?s)Network could not be deleted.*network_in_use.*tres_network_attachment`),
			},
			{
				// Detached: deleted.
				PreConfig: func() { f.detachOutside(f.serverByName("app-1").api.ID) },
				Config:    serverOnly,
				Check: func(*terraform.State) error {
					if _, networks, _, _ := f.resourceCounts(); networks != 0 {
						return fmt.Errorf("%d networks left, want 0", networks)
					}
					return nil
				},
			},
		},
	})
}
