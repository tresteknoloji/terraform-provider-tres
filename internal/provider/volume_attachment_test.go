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

func attachmentConfig(f *fakeAPI, extra string) string {
	return f.providerConfig() + `
resource "tres_server" "db" {
  name        = "db-1"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

resource "tres_volume" "data" {
  name    = "data"
  size_gb = 50
  region  = "tr-ist-1"
}
` + extra
}

const attachment = `
resource "tres_volume_attachment" "data" {
  volume_id = tres_volume.data.id
  server_id = tres_server.db.id
}
`

func TestVolumeAttachment(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_volume_attachment.data"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				// Created together with the volume and the server: waits until the new volume is
				// available and the new server is running, then until the hot-plug is done.
				Config: attachmentConfig(f, attachment),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "device", "/dev/vdb"),
					resource.TestCheckResourceAttrPair(addr, "volume_id", "tres_volume.data", "id"),
					resource.TestCheckResourceAttrPair(addr, "server_id", "tres_server.db", "id"),
					func(s *terraform.State) error {
						vol, srv := stateAttr(s, "tres_volume.data", "id"), stateAttr(s, "tres_server.db", "id")
						if got := stateAttr(s, addr, "id"); got != vol+"/"+srv {
							return fmt.Errorf("id = %q, want %s/%s", got, vol, srv)
						}
						if v := f.volumeByName("data"); v.Status != "attached" || v.AttachedTo != srv {
							return fmt.Errorf("volume = %s attached to %q, want attached to %s", v.Status, v.AttachedTo, srv)
						}
						if b := f.lastBody(http.MethodPost, "/volumes/"+vol+"/actions/attach"); b["server"] != srv {
							return fmt.Errorf("attach body = %v", b)
						}
						return nil
					},
				),
			},
			{
				// The volume reports the attachment after a refresh — without a diff.
				Config: attachmentConfig(f, attachment),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_volume.data", "status", "attached"),
					resource.TestCheckResourceAttrPair("tres_volume.data", "attached_to", "tres_server.db", "id"),
				),
			},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{
				// The volume ID alone is enough to import.
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) { return stateAttr(s, "tres_volume.data", "id"), nil },
			},
			{
				// The volume is busy on db-1: a second attachment is refused with a clear message.
				Config: attachmentConfig(f, attachment+`
resource "tres_server" "db2" {
  name        = "db-2"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

resource "tres_volume_attachment" "other" {
  volume_id = tres_volume.data.id
  server_id = tres_server.db2.id
}
`),
				ExpectError: regexp.MustCompile(`(?s)Volume could not be attached.*attached to another server`),
			},
			{
				// Removing the attachment detaches the volume and waits until it is free.
				Config: attachmentConfig(f, ``),
				Check: func(*terraform.State) error {
					if v := f.volumeByName("data"); v.Status != "available" || v.AttachedTo != "" {
						return fmt.Errorf("volume = %s attached to %q, want available", v.Status, v.AttachedTo)
					}
					return nil
				},
			},
			{
				// Attached again; the final destroy must detach before it deletes the server (the API
				// refuses to delete a server with volumes attached).
				Config: attachmentConfig(f, attachment),
				Check:  resource.TestCheckResourceAttr(addr, "device", "/dev/vdb"),
			},
		},
	})
	if servers, _, volumes, _ := f.resourceCounts(); servers != 0 || volumes != 0 {
		t.Fatalf("left behind: %d servers, %d volumes", servers, volumes)
	}
	if n := f.count(http.MethodPost, "/volumes/*"); n == 0 {
		t.Fatal("no volume actions were sent")
	}
}

// Detached outside Terraform → the attachment disappears from the state and is planned again.
func TestVolumeAttachmentDetachedOutside(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "tres_volume_attachment.data"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: attachmentConfig(f, attachment)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, v := range f.volumes {
						v.api.Status, v.api.AttachedTo, v.api.Device = "available", "", ""
					}
				},
				Config: attachmentConfig(f, attachment),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "device", "/dev/vdb"),
			},
		},
	})
}
