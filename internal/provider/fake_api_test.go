package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// fakeAPI — testler için bellekte çalışan Tres API'si. Yanıt biçimleri OpenAPI 1.11.1 ile aynı:
// tekil kaynak `{"server": {...}}`, alt kaynak ekleme uçları LB'nin tamamını döndürür.
type fakeAPI struct {
	mu     sync.Mutex
	srv    *httptest.Server
	nextID int

	servers map[string]map[string]any
	volumes map[string]map[string]any
	lbs     map[string]*fakeLB

	// Testlerin araya girmesi için
	failGets    int      // sıradaki N GET isteği 500 döner
	rateLimited int      // sıradaki N istek 429 döner
	calls       []string // "METHOD path" günlüğü
}

type fakeLB struct {
	obj          map[string]any
	listeners    []map[string]any
	targets      []map[string]any
	certificates []map[string]any
	nextSub      int
}

var fakeServerTypes = map[string][3]float64{
	"TRS-1": {2, 4, 40},
	"TRS-6": {6, 16, 120},
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{
		servers: map[string]map[string]any{},
		volumes: map[string]map[string]any{},
		lbs:     map[string]*fakeLB{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)

	oldPoll, oldRetry := defaultPollInterval, defaultRetryWait
	defaultPollInterval, defaultRetryWait = 10*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { defaultPollInterval, defaultRetryWait = oldPoll, oldRetry })
	return f
}

func (f *fakeAPI) providerConfig() string {
	return fmt.Sprintf(`
provider "tres" {
  endpoint = %q
  token    = "tres_test"
}
`, f.srv.URL)
}

func (f *fakeAPI) factories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"tres": providerserver.NewProtocol6WithError(New("test")()),
	}
}

func (f *fakeAPI) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s-0000-0000-0000-%012d", prefix, f.nextID)
}

func (f *fakeAPI) called(method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == method+" "+path {
			n++
		}
	}
	return n
}

func (f *fakeAPI) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	path := r.URL.Path
	f.calls = append(f.calls, r.Method+" "+path)

	if r.Header.Get("Authorization") != "Bearer tres_test" {
		apiErr(w, 401, "unauthorized", "Geçersiz veya eksik API token.")
		return
	}
	if f.rateLimited > 0 {
		f.rateLimited--
		w.Header().Set("Retry-After", "0")
		apiErr(w, 429, "rate_limited", "Hız sınırı aşıldı")
		return
	}
	if r.Method == http.MethodGet && f.failGets > 0 {
		f.failGets--
		apiErr(w, 500, "server_error", "geçici hata")
		return
	}

	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	seg := strings.Split(strings.Trim(path, "/"), "/")

	switch {
	case path == "/locations":
		writeJSON(w, 200, map[string]any{"locations": []map[string]any{
			{"region_id": 1, "slug": "tr-ist-1", "name": "İstanbul", "available": true},
			{"region_id": 0, "slug": "tr-izm-1", "name": "İzmir", "available": false},
		}})
	case path == "/load-balancer-types":
		writeJSON(w, 200, map[string]any{"load_balancer_types": []map[string]any{
			{"id": 1, "name": "LB-1", "max_connections": 5000, "throughput_mbit": 500, "max_targets": 10, "vcpu": 1, "ram_gb": 1, "traffic_tb": 20, "monthly_price": 8, "currency": "USD"},
			{"id": 2, "name": "LB-2", "max_connections": 20000, "throughput_mbit": 1000, "max_targets": 30, "vcpu": 2, "ram_gb": 2, "traffic_tb": 20, "monthly_price": 16, "currency": "USD"},
		}})
	case seg[0] == "servers":
		f.handleServers(w, r, seg, body)
	case seg[0] == "volumes":
		f.handleVolumes(w, r, seg, body)
	case seg[0] == "load-balancers":
		f.handleLBs(w, r, seg, body)
	default:
		apiErr(w, 404, "not_found", "Bulunamadı")
	}
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

func (f *fakeAPI) handleServers(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 && r.Method == http.MethodPost {
		var spec [3]float64
		if st, ok := body["server_type"].(string); ok {
			s, ok := fakeServerTypes[st]
			if !ok {
				apiErr(w, 422, "validation", "bilinmeyen paket")
				return
			}
			spec = s
		} else {
			spec = [3]float64{num(body["cpu"]), num(body["ram_gb"]), num(body["disk_gb"])}
			if spec[0] == 0 || spec[1] == 0 || spec[2] == 0 {
				apiErr(w, 422, "validation", "server_type ya da cpu/ram_gb/disk_gb gerekli")
				return
			}
		}
		id := f.id("5e000000")
		s := map[string]any{
			"id": id, "name": body["name"], "status": "provisioning", "region": "İstanbul", "image": body["image"],
			"vcpu": spec[0], "ram_gb": spec[1], "disk_gb": spec[2],
			"primary_ip": fmt.Sprintf("192.0.2.%d", f.nextID), "ipv6": "",
			"monthly_price": spec[0]*1.25 + spec[1]*1.5 + spec[2]*0.05, "currency": "USD",
		}
		f.servers[id] = s
		writeJSON(w, 201, map[string]any{"servers": []any{s}, "root_passwords": []string{"rootpw"}})
		return
	}
	if len(seg) < 2 {
		apiErr(w, 404, "not_found", "Bulunamadı")
		return
	}
	s, ok := f.servers[seg[1]]
	if !ok {
		apiErr(w, 404, "not_found", "Sunucu bulunamadı")
		return
	}
	switch {
	case len(seg) == 2 && r.Method == http.MethodGet:
		out := copyMap(s)
		if s["status"] == "provisioning" {
			s["status"] = "running" // ilk okumada provisioning görünür, sonra çalışır
		}
		writeJSON(w, 200, map[string]any{"server": out})
	case len(seg) == 2 && r.Method == http.MethodPut:
		s["name"] = body["name"]
		writeJSON(w, 200, map[string]any{"server": s})
	case len(seg) == 2 && r.Method == http.MethodDelete:
		for _, v := range f.volumes {
			if v["attached_to"] == seg[1] {
				v["attached_to"], v["device"], v["status"] = nil, nil, "available"
			}
		}
		delete(f.servers, seg[1])
		w.WriteHeader(204)
	case len(seg) == 4 && seg[3] == "resize":
		if st, ok := body["server_type"].(string); ok {
			spec := fakeServerTypes[st]
			s["vcpu"], s["ram_gb"], s["disk_gb"] = spec[0], spec[1], spec[2]
		} else {
			if num(body["disk_gb"]) < num(s["disk_gb"]) {
				apiErr(w, 422, "validation", "disk küçültülemez")
				return
			}
			s["vcpu"], s["ram_gb"], s["disk_gb"] = num(body["cpu"]), num(body["ram_gb"]), num(body["disk_gb"])
		}
		writeJSON(w, 200, map[string]any{"server": s})
	default:
		apiErr(w, 404, "not_found", "Bulunamadı")
	}
}

func (f *fakeAPI) handleVolumes(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 && r.Method == http.MethodPost {
		id := f.id("7a000000")
		v := map[string]any{
			"id": id, "name": body["name"], "size_gb": num(body["size_gb"]), "status": "creating", "region": body["region"],
			"attached_to": nil, "device": nil, "monthly_price": num(body["size_gb"]) * 0.05, "currency": "USD",
		}
		if v["name"] == nil {
			v["name"] = "volume-" + strconv.Itoa(f.nextID)
		}
		f.volumes[id] = v
		writeJSON(w, 201, map[string]any{"volume": v})
		return
	}
	if len(seg) < 2 {
		apiErr(w, 404, "not_found", "Bulunamadı")
		return
	}
	v, ok := f.volumes[seg[1]]
	if !ok {
		apiErr(w, 404, "not_found", "Volume bulunamadı")
		return
	}
	switch {
	case len(seg) == 2 && r.Method == http.MethodGet:
		out := copyMap(v)
		if v["status"] == "creating" {
			v["status"] = "available"
		}
		writeJSON(w, 200, map[string]any{"volume": out})
	case len(seg) == 2 && r.Method == http.MethodDelete:
		if v["attached_to"] != nil {
			apiErr(w, 409, "conflict", "bağlı volume silinemez")
			return
		}
		delete(f.volumes, seg[1])
		w.WriteHeader(204)
	case len(seg) == 4 && seg[3] == "attach":
		srvID, _ := body["server"].(string)
		s, ok := f.servers[srvID]
		if !ok {
			apiErr(w, 404, "not_found", "Sunucu bulunamadı")
			return
		}
		if s["status"] != "running" || v["status"] != "available" {
			apiErr(w, 409, "conflict", "sunucu çalışmıyor ya da volume hazır değil")
			return
		}
		v["attached_to"], v["device"], v["status"] = srvID, "/dev/vdb", "attached"
		writeJSON(w, 200, map[string]any{"volume": v})
	case len(seg) == 4 && seg[3] == "detach":
		v["attached_to"], v["device"], v["status"] = nil, nil, "available"
		writeJSON(w, 200, map[string]any{"volume": v})
	case len(seg) == 4 && seg[3] == "resize":
		v["size_gb"] = num(body["size_gb"])
		writeJSON(w, 200, map[string]any{"volume": v})
	default:
		apiErr(w, 404, "not_found", "Bulunamadı")
	}
}

func (lb *fakeLB) view() map[string]any {
	out := copyMap(lb.obj)
	out["listeners"], out["targets"], out["certificates"] = lb.listeners, lb.targets, lb.certificates
	return out
}

func (f *fakeAPI) handleLBs(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 && r.Method == http.MethodPost {
		if num(body["plan_id"]) == 0 || num(body["region_id"]) == 0 {
			apiErr(w, 422, "validation", "plan_id ve region_id gerekli")
			return
		}
		id := f.id("1b000000")
		alg, _ := body["algorithm"].(string)
		lb := &fakeLB{obj: map[string]any{
			"id": id, "label": body["label"], "status": "provisioning", "status_label": "Kuruluyor", "algorithm": alg,
			"ipv4": nil, "ipv6": nil, "plan": "LB-" + strconv.Itoa(int(num(body["plan_id"]))), "monthly_price": 8, "currency": "USD", "traffic_tb": 20,
		}, listeners: []map[string]any{}, targets: []map[string]any{}, certificates: []map[string]any{}}
		f.lbs[id] = lb
		writeJSON(w, 201, map[string]any{"load_balancer": lb.view()})
		return
	}
	if len(seg) < 2 {
		apiErr(w, 404, "not_found", "Bulunamadı")
		return
	}
	lb, ok := f.lbs[seg[1]]
	if !ok {
		apiErr(w, 404, "not_found", "Yük dengeleyici bulunamadı")
		return
	}
	switch {
	case len(seg) == 2 && r.Method == http.MethodGet:
		out := lb.view()
		if lb.obj["status"] == "provisioning" {
			lb.obj["status"], lb.obj["status_label"], lb.obj["ipv4"] = "active", "Aktif", "198.51.100.10"
		}
		writeJSON(w, 200, map[string]any{"load_balancer": out})
	case len(seg) == 2 && r.Method == http.MethodDelete:
		delete(f.lbs, seg[1])
		w.WriteHeader(204)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "listeners":
		for _, l := range lb.listeners {
			if num(l["port"]) == num(body["port"]) {
				apiErr(w, 422, "validation", "port kullanımda")
				return
			}
		}
		if body["protocol"] == "https" && body["certificate_id"] == nil {
			apiErr(w, 422, "validation", "https için certificate_id gerekir")
			return
		}
		lb.nextSub++
		l := map[string]any{"id": lb.nextSub, "protocol": body["protocol"], "port": num(body["port"]), "target_port": body["target_port"],
			"tls_certificate": nil, "redirect_https": body["redirect_https"] == true, "sticky": body["sticky"] == true, "health_check": "tcp"}
		if cid, ok := body["certificate_id"].(string); ok {
			for _, c := range lb.certificates {
				if c["id"] == cid {
					l["tls_certificate"] = c["name"]
				}
			}
		}
		if l["target_port"] == nil {
			l["target_port"] = num(body["port"]) // API hedef portu boşsa dinleyici portunu kopyalar
		}
		lb.listeners = append(lb.listeners, l)
		writeJSON(w, 201, map[string]any{"load_balancer": lb.view()})
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "targets":
		lb.nextSub++
		typ, _ := body["type"].(string)
		if typ == "" {
			typ = "ip"
		}
		t := map[string]any{"id": lb.nextSub, "type": typ, "target": body["target"], "port": body["port"], "weight": num(body["weight"])}
		lb.targets = append(lb.targets, t)
		writeJSON(w, 201, map[string]any{"load_balancer": lb.view()})
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "certificates":
		c := map[string]any{"id": f.id("ce000000"), "name": body["name"], "domains": []string{"lb.example.com"}, "expires_at": "2027-12-31T00:00:00Z"}
		lb.certificates = append(lb.certificates, c)
		writeJSON(w, 201, map[string]any{"certificate": c})
	case len(seg) == 4 && r.Method == http.MethodDelete:
		switch seg[2] {
		case "listeners":
			lb.listeners = removeByID(lb.listeners, seg[3])
		case "targets":
			lb.targets = removeByID(lb.targets, seg[3])
		case "certificates":
			for _, l := range lb.listeners {
				for _, c := range lb.certificates {
					if c["id"] == seg[3] && l["tls_certificate"] == c["name"] {
						apiErr(w, 409, "conflict", "sertifika bir dinleyicide kullanılıyor")
						return
					}
				}
			}
			lb.certificates = removeByID(lb.certificates, seg[3])
		}
		w.WriteHeader(204)
	default:
		apiErr(w, 404, "not_found", "Bulunamadı")
	}
}

func removeByID(items []map[string]any, id string) []map[string]any {
	out := items[:0]
	for _, it := range items {
		if fmt.Sprint(it["id"]) != id {
			out = append(out, it)
		}
	}
	return out
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
