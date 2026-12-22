package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Bu testler gerçek Terraform CLI'ı (PATH'te ya da TF_ACC_TERRAFORM_PATH) bellekteki sahte API'ye
// karşı çalıştırır; Tres hesabı ya da token gerektirmez.

func TestServerCustomSpecAndResize(t *testing.T) {
	f := newFakeAPI(t)
	custom := func(vcpu, ram, disk int) string {
		return f.providerConfig() + fmt.Sprintf(`
resource "tres_server" "ch" {
  name     = "ch-1"
  location = "tr-ist-1"
  image    = "debian-13"
  vcpu     = %d
  ram_gb   = %d
  disk_gb  = %d
}
`, vcpu, ram, disk)
	}
	plan := f.providerConfig() + `
resource "tres_server" "ch" {
  name        = "ch-1"
  location    = "tr-ist-1"
  image       = "debian-13"
  server_type = "TRS-6"
}
`
	var firstID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []resource.TestStep{
			{
				Config: custom(12, 48, 300),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_server.ch", "vcpu", "12"),
					resource.TestCheckResourceAttr("tres_server.ch", "ram_gb", "48"),
					resource.TestCheckResourceAttr("tres_server.ch", "disk_gb", "300"),
					resource.TestCheckResourceAttr("tres_server.ch", "monthly_price", "102"),
					func(s *terraform.State) error {
						firstID = s.RootModule().Resources["tres_server.ch"].Primary.ID
						return nil
					},
				),
			},
			{
				// Özel boyut büyür: yerinde boyutlandırma, sunucu değişmez.
				Config: custom(16, 64, 600),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("tres_server.ch", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_server.ch", "vcpu", "16"),
					resource.TestCheckResourceAttr("tres_server.ch", "disk_gb", "600"),
					sameID("tres_server.ch", &firstID),
				),
			},
			{
				// Disk küçültülemez: apply'a gelmeden plan hata verir.
				Config:      custom(16, 64, 500),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Disk cannot be shrunk`),
			},
			{
				// Özel boyuttan pakete geçiş de yerinde olur.
				Config: plan,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("tres_server.ch", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_server.ch", "server_type", "TRS-6"),
					resource.TestCheckResourceAttr("tres_server.ch", "vcpu", "6"),
					sameID("tres_server.ch", &firstID),
				),
			},
		},
	})
	if n := f.called("POST", "/servers/"+firstID+"/actions/resize"); n != 2 {
		t.Fatalf("expected 2 resize calls, got %d", n)
	}
}

func TestServerSizeValidation(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []resource.TestStep{
			{
				Config: f.providerConfig() + `
resource "tres_server" "x" {
  name        = "x"
  location    = "tr-ist-1"
  image       = "debian-13"
  server_type = "TRS-1"
  vcpu        = 4
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Conflicting server size`),
			},
			{
				Config: f.providerConfig() + `
resource "tres_server" "x" {
  name     = "x"
  location = "tr-ist-1"
  image    = "debian-13"
  vcpu     = 4
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Missing server size`),
			},
		},
	})
}

func TestVolumeAttachment(t *testing.T) {
	f := newFakeAPI(t)
	cfg := f.providerConfig() + `
resource "tres_server" "s" {
  name        = "db-1"
  location    = "tr-ist-1"
  image       = "debian-13"
  server_type = "TRS-1"
}

resource "tres_volume" "data" {
  name    = "db-1-data"
  size_gb = 100
  region  = "tr-ist-1"
}

resource "tres_volume_attachment" "data" {
  volume_id = tres_volume.data.id
  server_id = tres_server.s.id
}
`
	var volumeID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		CheckDestroy: func(*terraform.State) error {
			if len(f.volumes) != 0 || len(f.servers) != 0 {
				return fmt.Errorf("left behind %d volumes, %d servers", len(f.volumes), len(f.servers))
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// Yeni sunucu provisioning, yeni volume creating durumunda: bağlama ikisini de bekler.
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_volume_attachment.data", "device", "/dev/vdb"),
					resource.TestCheckResourceAttrPair("tres_volume_attachment.data", "id", "tres_volume.data", "id"),
					resource.TestCheckResourceAttrPair("tres_volume_attachment.data", "server_id", "tres_server.s", "id"),
					func(s *terraform.State) error {
						volumeID = s.RootModule().Resources["tres_volume.data"].Primary.ID
						return nil
					},
				),
			},
			{
				ResourceName:      "tres_volume_attachment.data",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Volume dışarıdan ayrılırsa drift görünür ve bağlantı yeniden kurulur.
				PreConfig: func() {
					f.mu.Lock()
					v := f.volumes[volumeID]
					v["attached_to"], v["device"], v["status"] = nil, nil, "available"
					f.mu.Unlock()
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("tres_volume_attachment.data", plancheck.ResourceActionCreate)},
				},
				Check: resource.TestCheckResourceAttr("tres_volume_attachment.data", "device", "/dev/vdb"),
			},
		},
	})
	if n := f.called("POST", "/volumes/"+volumeID+"/actions/detach"); n != 1 {
		t.Fatalf("expected the attachment destroy to detach once, got %d", n)
	}
}

func TestLoadBalancer(t *testing.T) {
	f := newFakeAPI(t)
	cfg := func(weight int) string {
		return f.providerConfig() + fmt.Sprintf(`
resource "tres_server" "es" {
  count       = 2
  name        = "es-${count.index}"
  location    = "tr-ist-1"
  image       = "debian-13"
  server_type = "TRS-1"
}

resource "tres_load_balancer" "es" {
  name      = "es"
  type      = "lb-1"
  location  = "tr-ist-1"
  algorithm = "leastconn"
}

resource "tres_load_balancer_certificate" "es" {
  load_balancer_id = tres_load_balancer.es.id
  name             = "es-cert"
  certificate      = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
  private_key      = "-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----\n"
}

resource "tres_load_balancer_listener" "https" {
  load_balancer_id = tres_load_balancer.es.id
  protocol         = "https"
  port             = 443
  target_port      = 9200
  certificate_id   = tres_load_balancer_certificate.es.certificate_id
}

resource "tres_load_balancer_listener" "tcp" {
  load_balancer_id = tres_load_balancer.es.id
  protocol         = "tcp"
  port             = 9200
}

resource "tres_load_balancer_target" "es" {
  count            = 2
  load_balancer_id = tres_load_balancer.es.id
  server_id        = tres_server.es[count.index].id
  weight           = %d
}

resource "tres_load_balancer_target" "external" {
  load_balancer_id = tres_load_balancer.es.id
  ip               = "203.0.113.7"
  port             = 9201
}

data "tres_load_balancer_type" "lb1" {
  name = "LB-1"
}

data "tres_load_balancer" "es" {
  id         = tres_load_balancer.es.id
  depends_on = [tres_load_balancer_target.es]
}
`, weight)
	}
	var targetID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		CheckDestroy: func(*terraform.State) error {
			if len(f.lbs) != 0 {
				return fmt.Errorf("%d load balancers left behind", len(f.lbs))
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: cfg(1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_load_balancer.es", "ipv4_address", "198.51.100.10"),
					resource.TestCheckResourceAttr("tres_load_balancer.es", "algorithm", "leastconn"),
					resource.TestCheckResourceAttr("tres_load_balancer_listener.https", "target_port", "9200"),
					resource.TestCheckNoResourceAttr("tres_load_balancer_listener.tcp", "target_port"),
					resource.TestCheckResourceAttr("tres_load_balancer_listener.tcp", "health_check", "tcp"),
					resource.TestCheckResourceAttrPair("tres_load_balancer_target.es.1", "server_id", "tres_server.es.1", "id"),
					resource.TestCheckResourceAttr("tres_load_balancer_target.external", "ip", "203.0.113.7"),
					resource.TestCheckResourceAttr("tres_load_balancer_certificate.es", "domains.0", "lb.example.com"),
					resource.TestCheckResourceAttr("data.tres_load_balancer_type.lb1", "max_targets", "10"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.es", "type", "LB-1"),
					resource.TestCheckResourceAttr("data.tres_load_balancer.es", "ipv4_address", "198.51.100.10"),
					func(s *terraform.State) error {
						targetID = s.RootModule().Resources["tres_load_balancer_target.es.0"].Primary.ID
						return nil
					},
				),
			},
			{ResourceName: "tres_load_balancer_listener.tcp", ImportState: true, ImportStateVerify: true},
			{ResourceName: "tres_load_balancer_target.external", ImportState: true, ImportStateVerify: true},
			{
				ResourceName: "tres_load_balancer.es", ImportState: true, ImportStateVerify: true,
				// API bölgeyi döndürmüyor; plan adı import'ta API'deki yazımıyla (LB-1) gelir.
				ImportStateVerifyIgnore: []string{"location", "type"},
			},
			{
				ResourceName: "tres_load_balancer_certificate.es", ImportState: true, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"certificate", "private_key"}, // PEM geri okunamaz
			},
			{
				// Hedefin güncelleme ucu yok: ağırlık değişince hedef yeniden eklenir, LB yerinde kalır.
				Config: cfg(5),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("tres_load_balancer_target.es[0]", plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectResourceAction("tres_load_balancer.es", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("tres_load_balancer_target.es.0", "weight", "5"),
					func(s *terraform.State) error {
						if s.RootModule().Resources["tres_load_balancer_target.es.0"].Primary.ID == targetID {
							return fmt.Errorf("target was not replaced")
						}
						return nil
					},
				),
			},
		},
	})
}

// Plan adı büyük/küçük harf duyarsız: `lb-1` ile import edilen (`LB-1`) LB yeniden oluşturulmaz.
func TestLoadBalancerTypeIsCaseInsensitive(t *testing.T) {
	f := newFakeAPI(t)
	lower := f.providerConfig() + `
resource "tres_load_balancer" "x" {
  type     = "lb-1"
  location = "tr-ist-1"
}
`
	upper := f.providerConfig() + `
resource "tres_load_balancer" "x" {
  type     = "LB-1"
  location = "tr-ist-1"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []resource.TestStep{
			{Config: lower},
			{Config: upper, PlanOnly: true},
			{
				// API etiketi kendisi atasa da (name verilmemiş) plan boş kalır.
				PreConfig: func() {
					f.mu.Lock()
					for _, lb := range f.lbs {
						lb.obj["label"] = "lb-auto-1"
					}
					f.mu.Unlock()
				},
				Config:   upper,
				PlanOnly: true,
			},
		},
	})
}

func TestLoadBalancerUnknownTypeAndLocation(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []resource.TestStep{
			{
				Config: f.providerConfig() + `
resource "tres_load_balancer" "x" {
  type     = "LB-9"
  location = "tr-ist-1"
}
`,
				ExpectError: regexp.MustCompile(`load balancer type "LB-9" not found \(available: LB-1, LB-2\)`),
			},
			{
				Config: f.providerConfig() + `
resource "tres_load_balancer" "x" {
  type     = "LB-1"
  location = "tr-izm-1"
}
`,
				ExpectError: regexp.MustCompile(`location "tr-izm-1" is not available`),
			},
		},
	})
}

// Read geçici bir hatada (500) kaynağı state'ten düşürmemeli; aksi halde sonraki plan onu yeniden oluşturur.
func TestReadKeepsStateOnServerError(t *testing.T) {
	f := newFakeAPI(t)
	cfg := f.providerConfig() + `
resource "tres_volume" "v" {
  size_gb = 10
  region  = "tr-ist-1"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig:   func() { f.mu.Lock(); f.failGets = 1; f.mu.Unlock() },
				Config:      cfg,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`geçici hata`),
			},
			{
				// Hata geçince kaynak hâlâ state'te: plan boş.
				Config:   cfg,
				PlanOnly: true,
			},
			{
				// Gerçekten silinmiş (404) kaynak state'ten düşer ve yeniden oluşturulur.
				PreConfig: func() {
					f.mu.Lock()
					for id := range f.volumes {
						delete(f.volumes, id)
					}
					f.mu.Unlock()
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func sameID(name string, want *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		got := s.RootModule().Resources[name].Primary.ID
		if got != *want {
			return fmt.Errorf("%s was replaced: id %s, want %s", name, got, *want)
		}
		return nil
	}
}

func TestSplitSubID(t *testing.T) {
	if lb, id, err := splitSubID("abc/12"); err != nil || lb != "abc" || id != "12" {
		t.Fatalf("got %q %q %v", lb, id, err)
	}
	for _, bad := range []string{"abc", "/12", "abc/", ""} {
		if _, _, err := splitSubID(bad); err == nil {
			t.Fatalf("%q: want error", bad)
		}
	}
}
