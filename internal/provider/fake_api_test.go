package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeAPI - an in-memory stand-in for the Tres API (v1) used by the resource tests. It follows the API
// contract the provider relies on: item / collection / error envelopes, the error codes
// (409 listener_port_conflict / already_attached, 422 invalid_target / target_limit_reached /
// disk_shrink / invalid_server_type / invalid_project / invalid_firewall / invalid_ip /
// nothing_to_update, 404 not_attached, 403 server_suspended, …), the partial updates (PUT: a field left
// out stays as it is, an explicit null firewall_id removes the firewall) and the asynchronous status
// changes (a server provisions, a volume attaches, a load balancer becomes active).
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	seq       int
	calls     []string
	bodies    map[string][]map[string]any
	failures  map[string]*fakeFailure
	userAgent string

	projects  []projectAPI
	locations []locationAPI
	plans     []serverTypeAPI
	lbTypes   []lbTypeAPI
	images    []map[string]any
	servers   map[string]*fakeServer
	networks  map[string]*networkAPI
	volumes   map[string]*fakeVolume
	lbs       map[string]*fakeLB
	firewalls map[string]*firewallAPI
	netAtts   []*fakeNetAttachment
	// attachSettle > 0 → like API 1.18.0: attach answers "attaching", and GET /networks/{id} reports
	// "attaching" that many times before the attachment becomes "attached" (or "error" with attachFail).
	attachSettle int
	attachFail   bool
}

// fakeNetAttachment - a server attached to a private network.
type fakeNetAttachment struct {
	networkID, serverID, ip string
	pending                 int  // reads left reporting "attaching"
	fail                    bool // then "error" instead of "attached"
}

// status - the attachment's status as the API reports it (old API: always "attached").
func (a *fakeNetAttachment) status() string {
	switch {
	case a.pending > 0:
		return "attaching"
	case a.fail:
		return "error"
	}
	return "attached"
}

const fakeToken = "tres_test_token"

type fakeFailure struct {
	status     int
	code       string
	retryAfter string
	times      int
}

type fakeServer struct {
	api       serverAPI
	suspended bool
	managed   bool // a hidden VM of a managed service - never a valid load balancer target
	pending   int  // GETs that still report "provisioning"
}

type fakeVolume struct {
	api     volumeAPI
	pending int // GETs that still report the transient status
}

type fakeLB struct {
	api        loadBalancerAPI
	maxTargets int64
	pending    int
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	yes, no := true, false
	f := &fakeAPI{
		t:        t,
		bodies:   map[string][]map[string]any{},
		failures: map[string]*fakeFailure{},
		projects: []projectAPI{ // the default project first, as the API lists them
			{ID: 1, UUID: "9d1f0c2a-0000-4000-8000-000000000001", Name: "Default", IsDefault: true, Created: "2026-01-05T10:00:00+03:00"},
			{ID: 2, UUID: "9d1f0c2a-0000-4000-8000-000000000002", Name: "Web", Description: "Public sites", Created: "2026-02-05T10:00:00+03:00"},
			{ID: 3, UUID: "9d1f0c2a-0000-4000-8000-000000000003", Name: "Staging", Created: "2026-03-05T10:00:00+03:00"},
		},
		locations: []locationAPI{
			{RegionID: 1, Slug: "tr-ist-1", Label: "tr-ist-1", Name: "İstanbul", Available: &yes},
			{RegionID: 2, Slug: "tr-ank-1", Label: "tr-ank-1", Name: "Ankara", Available: &yes},
			{RegionID: -101, Slug: "tr-izm-1", Label: "tr-izm-1", Name: "İzmir", Available: &no},
		},
		plans: []serverTypeAPI{
			{ID: 11, Name: "TRS-1", VCPU: 1, RAMGb: 2, DiskGb: 40, MonthlyPrice: 1.5},
			{ID: 12, Name: "TRS-2", VCPU: 2, RAMGb: 4, DiskGb: 80, MonthlyPrice: 3},
			{ID: 13, Name: "TRS-3", VCPU: 4, RAMGb: 8, DiskGb: 160, MonthlyPrice: 6},
		},
		images: []map[string]any{ // GET /images - `value` is the slug a server is created with
			{"value": "ubuntu-24.04", "family": "Ubuntu", "version": "24.04", "name": "Ubuntu 24.04", "windows": false, "supports_user_data": true},
			{"value": "debian-12", "family": "Debian", "version": "12", "name": "Debian 12", "windows": false, "supports_user_data": true},
			{"value": "windows-2022", "family": "Windows", "version": "2022", "name": "Windows 2022", "windows": true, "supports_user_data": false},
			{"value": "legacy-os-1", "family": "Legacy", "version": "1", "name": "Legacy 1", "windows": false}, // an API that does not report supports_user_data
		},
		lbTypes: []lbTypeAPI{
			{ID: 21, Name: "LB-1", MaxConnections: 10000, ThroughputMbit: 1000, MaxTargets: 3, VCPU: 1, RAMGb: 1, TrafficTb: 20, MonthlyPrice: 2, Currency: "USD"},
			{ID: 22, Name: "LB-2", MaxConnections: 50000, ThroughputMbit: 5000, MaxTargets: 25, VCPU: 2, RAMGb: 2, TrafficTb: 20, MonthlyPrice: 4, Currency: "USD"},
		},
		servers:   map[string]*fakeServer{},
		networks:  map[string]*networkAPI{},
		volumes:   map[string]*fakeVolume{},
		lbs:       map[string]*fakeLB{},
		firewalls: map[string]*firewallAPI{},
	}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) endpoint() string { return f.srv.URL + "/v1" }

// providerConfig - the provider block pointing at this fake.
func (f *fakeAPI) providerConfig() string {
	return fmt.Sprintf("provider \"tres\" {\n  endpoint = %q\n  token    = %q\n}\n", f.endpoint(), fakeToken)
}

// ---- knobs for the tests ------------------------------------------------------------------------

// fail answers the next `times` requests "METHOD /path" with an error.
func (f *fakeAPI) fail(method, path string, status int, code string, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures[method+" "+path] = &fakeFailure{status: status, code: code, times: times}
}

// throttle answers the next `times` requests "METHOD /path" with 429 + Retry-After: 0.
func (f *fakeAPI) throttle(method, path string, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures[method+" "+path] = &fakeFailure{status: http.StatusTooManyRequests, code: "rate_limited", retryAfter: "0", times: times}
}

// count - how many requests matched "METHOD /path" (a path ending in "*" matches a prefix).
func (f *fakeAPI) count(method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		want := method + " " + path
		if c == want || (strings.HasSuffix(want, "*") && strings.HasPrefix(c, strings.TrimSuffix(want, "*"))) {
			n++
		}
	}
	return n
}

// lastBody - the JSON body of the last "METHOD /path" request.
func (f *fakeAPI) lastBody(method, path string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.bodies[method+" "+path]
	if len(b) == 0 {
		return nil
	}
	return b[len(b)-1]
}

func (f *fakeAPI) serverByName(name string) *fakeServer {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.servers {
		if s.api.Name == name {
			return s
		}
	}
	f.t.Fatalf("fake API: no server named %q", name)
	return nil
}

func (f *fakeAPI) setSuspended(name string, v bool) {
	s := f.serverByName(name)
	f.mu.Lock()
	defer f.mu.Unlock()
	s.suspended = v
}

// setAttachSettle - attachments made from now on are "attaching" for `reads` network reads, then "attached"
// (or "error" when fail is set), like API 1.18.0. reads = 0 → "attached" at once (older API).
func (f *fakeAPI) setAttachSettle(reads int, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attachSettle, f.attachFail = reads, fail
}

// addServer - a server created outside Terraform.
func (f *fakeAPI) addServer(api serverAPI) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	api.ID = f.newID()
	f.servers[api.ID] = &fakeServer{api: api}
	return api.ID
}

func strPtr(s string) *string { return &s }
func int64Ptr(v int64) *int64 { return &v }

// addManagedServer - a hidden VM of a managed service (database, load balancer, cluster node).
func (f *fakeAPI) addManagedServer() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := &fakeServer{api: serverAPI{ID: f.newID(), Name: "managed-vm", Status: "running", Region: "tr-ist-1"}, managed: true}
	f.servers[s.api.ID] = s
	return s.api.ID
}

// deleteNetworkOutside - the network disappears outside Terraform.
func (f *fakeAPI) deleteNetworkOutside(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, n := range f.networks {
		if n.Name == name {
			delete(f.networks, id)
		}
	}
}

func (f *fakeAPI) volumeByName(name string) volumeAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.volumes {
		if v.api.Name == name {
			return v.api
		}
	}
	f.t.Fatalf("fake API: no volume named %q", name)
	return volumeAPI{}
}

func (f *fakeAPI) loadBalancer() loadBalancerAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, lb := range f.lbs {
		return lb.api
	}
	f.t.Fatal("fake API: no load balancer")
	return loadBalancerAPI{}
}

func (f *fakeAPI) resourceCounts() (servers, networks, volumes, lbs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.servers {
		if !s.managed {
			servers++
		}
	}
	return servers, len(f.networks), len(f.volumes), len(f.lbs)
}

// attachmentsOf - the private networks a server is attached to (network id → ip).
func (f *fakeAPI) attachmentsOf(serverID string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, a := range f.netAtts {
		if a.serverID == serverID {
			out[a.networkID] = a.ip
		}
	}
	return out
}

func (f *fakeAPI) networkByName(name string) networkAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.networks {
		if n.Name == name {
			return *n
		}
	}
	f.t.Fatalf("fake API: no network named %q", name)
	return networkAPI{}
}

// attachOutside - the server is attached to the network outside Terraform (e.g. in the panel).
func (f *fakeAPI) attachOutside(networkName, serverName, ip string) {
	n, s := f.networkByName(networkName), f.serverByName(serverName)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.netAtts = append(f.netAtts, &fakeNetAttachment{networkID: n.ID, serverID: s.api.ID, ip: ip})
}

func (f *fakeAPI) attachmentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.netAtts)
}

// detachOutside - the server is detached from all networks outside Terraform.
func (f *fakeAPI) detachOutside(serverID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeAttachments(func(a *fakeNetAttachment) bool { return a.serverID == serverID })
}

func (f *fakeAPI) removeAttachments(match func(*fakeNetAttachment) bool) {
	kept := f.netAtts[:0]
	for _, a := range f.netAtts {
		if !match(a) {
			kept = append(kept, a)
		}
	}
	f.netAtts = kept
}

// serverFirewall - the firewall applied to a server ("" = none).
func (f *fakeAPI) serverFirewall(name string) string {
	s := f.serverByName(name)
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.api.FirewallID == nil {
		return ""
	}
	return *s.api.FirewallID
}

// setServerFirewallOutside - a firewall is applied to (or removed from) a server outside Terraform.
func (f *fakeAPI) setServerFirewallOutside(name, firewallID string) {
	s := f.serverByName(name)
	f.mu.Lock()
	defer f.mu.Unlock()
	if firewallID == "" {
		s.api.FirewallID = nil
		return
	}
	s.api.FirewallID = strPtr(firewallID)
}

// setLoadBalancerFirewallOutside - a firewall is applied to (or removed from) the load balancer outside
// Terraform (e.g. in the panel).
func (f *fakeAPI) setLoadBalancerFirewallOutside(firewallID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, lb := range f.lbs {
		lb.api.FirewallID = nil
		if firewallID != "" {
			lb.api.FirewallID = strPtr(firewallID)
		}
	}
}

// setFirewallRulesOutside - the firewall's rules are replaced outside Terraform (kept sorted by priority,
// like the API returns them).
func (f *fakeAPI) setFirewallRulesOutside(name string, rules ...firewallRuleAPI) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fw := range f.firewalls {
		if fw.Name == name {
			fw.RuleSet = append([]firewallRuleAPI{}, rules...)
			sort.SliceStable(fw.RuleSet, func(i, j int) bool { return fw.RuleSet[i].Priority < fw.RuleSet[j].Priority })
			return
		}
	}
	f.t.Fatalf("fake API: no firewall named %q", name)
}

func (f *fakeAPI) firewallByName(name string) firewallAPI {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fw := range f.firewalls {
		if fw.Name == name {
			return *fw
		}
	}
	f.t.Fatalf("fake API: no firewall named %q", name)
	return firewallAPI{}
}

// ---- HTTP ---------------------------------------------------------------------------------------

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p := strings.TrimPrefix(r.URL.Path, "/v1")
	key := r.Method + " " + p
	f.calls = append(f.calls, key)
	f.userAgent = r.Header.Get("User-Agent")
	w.Header().Set("Content-Type", "application/json")

	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		f.writeErr(w, http.StatusUnauthorized, "unauthenticated", "Missing or invalid API token.")
		return
	}
	body := map[string]any{}
	if data, _ := io.ReadAll(r.Body); len(data) > 0 {
		if err := json.Unmarshal(data, &body); err != nil {
			f.writeErr(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
	}
	f.bodies[key] = append(f.bodies[key], body)

	if fl := f.failures[key]; fl != nil && fl.times > 0 {
		fl.times--
		if fl.retryAfter != "" {
			w.Header().Set("Retry-After", fl.retryAfter)
		}
		f.writeErr(w, fl.status, fl.code, "Injected failure.")
		return
	}

	seg := strings.Split(strings.Trim(p, "/"), "/")
	switch seg[0] {
	case "locations":
		f.write(w, http.StatusOK, map[string]any{"locations": f.locations, "meta": map[string]any{"total": len(f.locations)}})
	case "server-types":
		f.write(w, http.StatusOK, map[string]any{"server_types": f.plans, "meta": map[string]any{"total": len(f.plans)}})
	case "images":
		f.write(w, http.StatusOK, map[string]any{"images": f.images, "meta": map[string]any{"total": len(f.images)}})
	case "load-balancer-types":
		f.write(w, http.StatusOK, map[string]any{"load_balancer_types": f.lbTypes, "meta": map[string]any{"total": len(f.lbTypes)}})
	case "projects":
		f.handleProjects(w, r, seg)
	case "servers":
		f.handleServers(w, r, seg, body)
	case "networks":
		f.handleNetworks(w, r, seg, body)
	case "volumes":
		f.handleVolumes(w, r, seg, body)
	case "load-balancers":
		f.handleLoadBalancers(w, r, seg, body)
	case "firewalls":
		f.handleFirewalls(w, r, seg, body)
	default:
		f.notFound(w)
	}
}

func (f *fakeAPI) write(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAPI) writeErr(w http.ResponseWriter, status int, code, msg string) {
	f.write(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

// writeErrDetails - an error with field details (422 validation_failed: field → messages).
func (f *fakeAPI) writeErrDetails(w http.ResponseWriter, status int, code, msg string, details map[string]any) {
	f.write(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg, "details": details}})
}

// notFound - the API's 404 envelope (code only).
func (f *fakeAPI) notFound(w http.ResponseWriter) {
	f.write(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": "not_found"}})
}

func (f *fakeAPI) noContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

func (f *fakeAPI) newID() string {
	f.seq++
	return fmt.Sprintf("6f8e2b10-0000-4000-8000-%012d", f.seq)
}

func (f *fakeAPI) nextInt() int64 {
	f.seq++
	return int64(f.seq)
}

func str(body map[string]any, k string) string {
	s, _ := body[k].(string)
	return s
}

func num(body map[string]any, k string) (int64, bool) {
	v, ok := body[k].(float64)
	return int64(v), ok
}

func boolean(body map[string]any, k string) bool {
	b, _ := body[k].(bool)
	return b
}

func (f *fakeAPI) location(ref string) (locationAPI, bool) {
	return matchLocation(f.locations, ref)
}

func (f *fakeAPI) plan(name string) (serverTypeAPI, bool) {
	for _, p := range f.plans {
		if strings.EqualFold(p.Name, name) {
			return p, true
		}
	}
	return serverTypeAPI{}, false
}

func (f *fakeAPI) project(ref string) (projectAPI, bool) {
	for _, p := range f.projects {
		if strconv.FormatInt(p.ID, 10) == ref || p.UUID == ref {
			return p, true
		}
	}
	return projectAPI{}, false
}

// projectFor - project_id of a create request: an integer id or a uuid; absent → the default project.
func (f *fakeAPI) projectFor(w http.ResponseWriter, body map[string]any) (*int64, bool) {
	v, ok := body["project_id"]
	if !ok || v == nil {
		id := f.projects[0].ID
		return &id, true
	}
	ref := ""
	switch x := v.(type) {
	case float64:
		ref = strconv.FormatInt(int64(x), 10)
	case string:
		ref = x
	}
	if p, ok := f.project(ref); ok {
		id := p.ID
		return &id, true
	}
	f.writeErr(w, http.StatusUnprocessableEntity, "invalid_project", "Project not found.")
	return nil, false
}

// ---- projects -----------------------------------------------------------------------------------

func (f *fakeAPI) handleProjects(w http.ResponseWriter, r *http.Request, seg []string) {
	switch {
	case r.Method != http.MethodGet:
		f.writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
	case len(seg) == 1:
		f.write(w, http.StatusOK, map[string]any{"projects": f.projects, "meta": map[string]any{"total": len(f.projects)}})
	case len(seg) == 2:
		if p, ok := f.project(seg[1]); ok {
			f.write(w, http.StatusOK, map[string]any{"project": p})
			return
		}
		f.notFound(w)
	default:
		f.notFound(w)
	}
}

// ---- servers ------------------------------------------------------------------------------------

func (f *fakeAPI) handleServers(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 {
		if r.Method == http.MethodPost {
			f.createServer(w, body)
			return
		}
		f.notFound(w)
		return
	}
	s := f.servers[seg[1]]
	if s == nil || s.managed {
		f.notFound(w)
		return
	}
	// An admin-suspended server can be read, nothing else.
	if r.Method != http.MethodGet && s.suspended {
		f.writeErr(w, http.StatusForbidden, "server_suspended", "This server is suspended; no operation (including deletion) is possible. Contact support.")
		return
	}
	switch {
	case len(seg) == 2 && r.Method == http.MethodGet:
		if s.api.Status == "provisioning" {
			if s.pending > 0 {
				s.pending--
			} else {
				s.api.Status = "running"
			}
		}
		f.write(w, http.StatusOK, map[string]any{"server": f.serverView(s)})
	case len(seg) == 2 && r.Method == http.MethodPut:
		f.updateServer(w, s, body)
	case len(seg) == 2 && r.Method == http.MethodDelete:
		for _, v := range f.volumes {
			if v.api.AttachedTo == s.api.ID {
				f.writeErr(w, http.StatusUnprocessableEntity, "volumes_attached", "Block volumes are attached to this server.")
				return
			}
		}
		delete(f.servers, s.api.ID)
		// A deleted server is no longer listed on its networks.
		f.removeAttachments(func(a *fakeNetAttachment) bool { return a.serverID == s.api.ID })
		f.noContent(w)
	case len(seg) == 4 && seg[2] == "actions" && r.Method == http.MethodPost && seg[3] == "resize":
		f.resizeServer(w, s, body)
	case len(seg) == 4 && seg[2] == "actions" && r.Method == http.MethodPost && seg[3] == "backup-schedule":
		b := &serverBackupAPI{Auto: boolean(body, "backup_auto"), Frequency: "daily", Retention: 7}
		if v := str(body, "frequency"); v != "" {
			b.Frequency = v
		}
		if v, ok := num(body, "retention"); ok {
			b.Retention = v
		}
		s.api.Backup = b
		f.write(w, http.StatusOK, map[string]any{"server": f.serverView(s)})
	default:
		f.notFound(w)
	}
}

func (f *fakeAPI) createServer(w http.ResponseWriter, body map[string]any) {
	loc, ok := f.location(str(body, "location"))
	if !ok || (loc.Available != nil && !*loc.Available) {
		f.writeErr(w, http.StatusUnprocessableEntity, "invalid_location", "Unknown or unavailable location.")
		return
	}
	projectID, ok := f.projectFor(w, body)
	if !ok {
		return
	}
	firewallID, ok := f.firewallFor(w, body)
	if !ok {
		return
	}
	// user_data (cloud-init) is checked, never stored and never returned. Only Linux images run it.
	if ud, _ := body["user_data"].(string); strings.TrimSpace(ud) != "" {
		for _, im := range f.images {
			if im["value"] == str(body, "image") && im["supports_user_data"] == false {
				f.writeErrDetails(w, http.StatusUnprocessableEntity, "validation_failed",
					"Geçersiz istek: user_data (cloud-init) yalnız Linux imajlarında uygulanır.",
					map[string]any{"user_data": []string{"user_data (cloud-init) yalnız Linux imajlarında uygulanır."}})
				return
			}
		}
	}
	// ip_source (where the IP addresses come from) is checked, used at creation only and never returned.
	if src, set := body["ip_source"]; set && src != nil && src != "byoip" && src != "shared" {
		f.writeErrDetails(w, http.StatusUnprocessableEntity, "validation_failed",
			"Geçersiz istek: ip_source byoip ya da shared olmalı.",
			map[string]any{"ip_source": []string{"ip_source byoip ya da shared olmalı."}})
		return
	}
	s := &fakeServer{pending: 1}
	s.api = serverAPI{ID: f.newID(), Name: str(body, "name"), Status: "provisioning", Region: loc.Label, Image: "Ubuntu 24.04 LTS", ProjectID: projectID}
	if name := str(body, "server_type"); name != "" {
		p, ok := f.plan(name)
		if !ok {
			f.writeErr(w, http.StatusUnprocessableEntity, "invalid_server_type", "Unknown server type.")
			return
		}
		planName := p.Name
		s.api.VCPU, s.api.RAMGb, s.api.DiskGb, s.api.ServerType, s.api.MonthlyPrice = p.VCPU, p.RAMGb, p.DiskGb, &planName, p.MonthlyPrice
	} else {
		cpu, ok1 := num(body, "cpu")
		ram, ok2 := num(body, "ram_gb")
		disk, ok3 := num(body, "disk_gb")
		if !ok1 || !ok2 || !ok3 || cpu < 1 || cpu > 64 || ram < 1 || ram > 256 || disk < 20 || disk > 1024 {
			f.writeErr(w, http.StatusUnprocessableEntity, "validation_failed", "Invalid custom size.")
			return
		}
		s.api.VCPU, s.api.RAMGb, s.api.DiskGb = cpu, float64(ram), disk
		s.api.MonthlyPrice = float64(cpu) + float64(ram)/2 + float64(disk)/100
	}
	if v, ok := body["ipv4"].(bool); !ok || v {
		s.api.PrimaryIP = fmt.Sprintf("192.0.2.%d", f.seq%250+1)
	}
	if boolean(body, "ipv6") {
		s.api.IPv6 = fmt.Sprintf("2001:db8::%x", f.seq)
	}
	s.api.FirewallID = firewallID
	f.servers[s.api.ID] = s
	f.write(w, http.StatusCreated, map[string]any{"servers": []serverAPI{f.serverView(s)}, "root_passwords": []string{"generated-root-password"}})
}

// firewallFor - firewall_id of a create request: absent / null → none; unknown → 422 invalid_firewall.
func (f *fakeAPI) firewallFor(w http.ResponseWriter, body map[string]any) (*string, bool) {
	v, _ := body["firewall_id"].(string)
	if v == "" {
		return nil, true
	}
	if f.firewalls[strings.ToLower(v)] == nil {
		f.writeErr(w, http.StatusUnprocessableEntity, "invalid_firewall", "Firewall not found: firewall_id must be the id of a firewall of your account (GET /firewalls).")
		return nil, false
	}
	id := strings.ToLower(v)
	return &id, true
}

// updateServer - PUT /servers/{id}: name and / or firewall_id; a field left out stays as it is.
func (f *fakeAPI) updateServer(w http.ResponseWriter, s *fakeServer, body map[string]any) {
	_, setName := body["name"]
	_, setFirewall := body["firewall_id"]
	if !setName && !setFirewall {
		f.writeErr(w, http.StatusUnprocessableEntity, "nothing_to_update", "Nothing to update: send name and / or firewall_id.")
		return
	}
	var firewallID *string
	if setFirewall {
		var ok bool
		if firewallID, ok = f.firewallFor(w, body); !ok {
			return
		}
	}
	if setName {
		if n := str(body, "name"); n != "" {
			s.api.Name = n
		}
	}
	if setFirewall {
		s.api.FirewallID = firewallID
	}
	f.write(w, http.StatusOK, map[string]any{"server": f.serverView(s)})
}

// serverView - the server object as the API reports it, with the networks it is attached to.
func (f *fakeAPI) serverView(s *fakeServer) serverAPI {
	v := s.api
	v.Networks = []serverNetworkAPI{}
	for _, a := range f.netAtts {
		if a.serverID == s.api.ID {
			if n := f.networks[a.networkID]; n != nil {
				v.Networks = append(v.Networks, serverNetworkAPI{ID: n.ID, Name: n.Name, IP: a.ip, Status: a.status()})
			}
		}
	}
	return v
}

func (f *fakeAPI) resizeServer(w http.ResponseWriter, s *fakeServer, body map[string]any) {
	if name := str(body, "server_type"); name != "" {
		p, ok := f.plan(name)
		if !ok {
			f.writeErr(w, http.StatusUnprocessableEntity, "invalid_server_type", "Unknown server type.")
			return
		}
		if p.DiskGb < s.api.DiskGb {
			f.writeErr(w, http.StatusUnprocessableEntity, "disk_shrink", fmt.Sprintf("The plan's disk (%d GB) is smaller than the current disk (%d GB).", p.DiskGb, s.api.DiskGb))
			return
		}
		planName := p.Name
		s.api.VCPU, s.api.RAMGb, s.api.DiskGb, s.api.ServerType, s.api.MonthlyPrice = p.VCPU, p.RAMGb, p.DiskGb, &planName, p.MonthlyPrice
		f.write(w, http.StatusOK, map[string]any{"server": f.serverView(s)})
		return
	}
	// Custom size - omitted fields keep their current value.
	cpu, ram, disk := s.api.VCPU, int64(s.api.RAMGb), s.api.DiskGb
	if v, ok := num(body, "cpu"); ok {
		cpu = v
	}
	if v, ok := num(body, "ram_gb"); ok {
		ram = v
	}
	if v, ok := num(body, "disk_gb"); ok {
		disk = v
	}
	if disk < s.api.DiskGb {
		f.writeErr(w, http.StatusUnprocessableEntity, "disk_shrink", fmt.Sprintf("Disks cannot shrink: current %d GB, requested %d GB.", s.api.DiskGb, disk))
		return
	}
	s.api.VCPU, s.api.RAMGb, s.api.DiskGb, s.api.ServerType = cpu, float64(ram), disk, nil
	s.api.MonthlyPrice = float64(cpu) + float64(ram)/2 + float64(disk)/100
	f.write(w, http.StatusOK, map[string]any{"server": f.serverView(s)})
}

// ---- networks -----------------------------------------------------------------------------------

func (f *fakeAPI) handleNetworks(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 && r.Method == http.MethodPost {
		projectID, ok := f.projectFor(w, body)
		if !ok {
			return
		}
		n := &networkAPI{ID: f.newID(), Name: str(body, "name"), CIDR: str(body, "cidr"), Status: "active", ProjectID: projectID}
		f.networks[n.ID] = n
		f.write(w, http.StatusCreated, map[string]any{"network": f.networkView(n)})
		return
	}
	if len(seg) < 2 {
		f.notFound(w)
		return
	}
	n := f.networks[seg[1]]
	if n == nil {
		f.notFound(w)
		return
	}
	switch {
	case len(seg) == 2 && r.Method == http.MethodGet:
		f.write(w, http.StatusOK, map[string]any{"network": f.networkView(n)})
	case len(seg) == 2 && r.Method == http.MethodDelete:
		// Servers must be detached first (like the panel); the provider destroys attachments before networks.
		for _, a := range f.netAtts {
			if a.networkID == n.ID {
				f.writeErr(w, http.StatusConflict, "network_in_use", "Servers are attached to this network; detach them first (POST /networks/{id}/actions/detach).")
				return
			}
		}
		delete(f.networks, n.ID)
		f.noContent(w)
	case len(seg) == 4 && seg[2] == "actions" && r.Method == http.MethodPost && seg[3] == "attach":
		f.attachNetwork(w, n, body)
	case len(seg) == 4 && seg[2] == "actions" && r.Method == http.MethodPost && seg[3] == "detach":
		for _, a := range f.netAtts {
			if a.networkID == n.ID && a.serverID == str(body, "server_id") {
				if s := f.servers[a.serverID]; s != nil && s.suspended {
					f.writeErr(w, http.StatusForbidden, "server_suspended", "This server is suspended.")
					return
				}
				f.removeAttachments(func(x *fakeNetAttachment) bool { return x == a })
				f.write(w, http.StatusOK, map[string]any{"attachment": networkAttachmentAPI{NetworkID: n.ID, ServerID: a.serverID, IP: a.ip, Status: "detached"}})
				return
			}
		}
		f.writeErr(w, http.StatusNotFound, "not_attached", "This server is not attached to this network.")
	default:
		f.notFound(w)
	}
}

// attachNetwork - POST /networks/{id}/actions/attach {server_id, ip?}.
func (f *fakeAPI) attachNetwork(w http.ResponseWriter, n *networkAPI, body map[string]any) {
	s := f.servers[str(body, "server_id")]
	if s == nil || s.managed {
		f.writeErr(w, http.StatusUnprocessableEntity, "invalid_server", "Server not found: server_id must be the id of a server of your account (GET /servers).")
		return
	}
	if s.suspended {
		f.writeErr(w, http.StatusForbidden, "server_suspended", "This server is suspended.")
		return
	}
	_, cidr, err := net.ParseCIDR(n.CIDR)
	if err != nil {
		f.writeErr(w, http.StatusUnprocessableEntity, "attach_failed", "The network has no valid range.")
		return
	}
	ip := strings.TrimSpace(str(body, "ip"))
	if ip != "" {
		if p := net.ParseIP(ip); p == nil || p.To4() == nil || !cidr.Contains(p) {
			f.writeErr(w, http.StatusUnprocessableEntity, "invalid_ip", fmt.Sprintf("ip must be an IPv4 address in the network's %s range.", n.CIDR))
			return
		}
	}
	for _, a := range f.netAtts {
		if a.networkID == n.ID && a.serverID == s.api.ID {
			f.writeErr(w, http.StatusConflict, "already_attached", "The server is already attached to this network.")
			return
		}
	}
	if ip == "" { // the next free address from .10 on
		base := cidr.IP.To4()
		for host := 10; ; host++ {
			cand := net.IPv4(base[0], base[1], base[2], base[3]+byte(host)).String()
			free := true
			for _, a := range f.netAtts {
				if a.networkID == n.ID && a.ip == cand {
					free = false
				}
			}
			if free {
				ip = cand
				break
			}
		}
	}
	a := &fakeNetAttachment{networkID: n.ID, serverID: s.api.ID, ip: ip, pending: f.attachSettle, fail: f.attachFail}
	f.netAtts = append(f.netAtts, a)
	f.write(w, http.StatusCreated, map[string]any{"attachment": networkAttachmentAPI{NetworkID: n.ID, ServerID: s.api.ID, IP: ip, Status: a.status()}})
}

// networkView - the network object as the API reports it, with its attached servers.
func (f *fakeAPI) networkView(n *networkAPI) networkAPI {
	v := *n
	v.Servers = []networkServerAPI{}
	for _, a := range f.netAtts {
		if a.networkID == n.ID {
			if s := f.servers[a.serverID]; s != nil {
				v.Servers = append(v.Servers, networkServerAPI{ServerID: s.api.ID, Name: s.api.Name, IP: a.ip, Status: a.status()})
				if a.pending > 0 {
					a.pending-- // each read moves the set-up forward
				}
			}
		}
	}
	return v
}

// ---- volumes ------------------------------------------------------------------------------------

func (f *fakeAPI) handleVolumes(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 && r.Method == http.MethodPost {
		loc, ok := f.location(str(body, "region"))
		if !ok {
			f.writeErr(w, http.StatusUnprocessableEntity, "invalid_region", "Unknown region.")
			return
		}
		projectID, ok := f.projectFor(w, body)
		if !ok {
			return
		}
		size, _ := num(body, "size_gb")
		v := &fakeVolume{pending: 1, api: volumeAPI{ID: f.newID(), Name: str(body, "name"), SizeGb: size, Status: "creating", Region: loc.Label, MonthlyPrice: float64(size) / 10, Currency: "USD", ProjectID: projectID}}
		f.volumes[v.api.ID] = v
		f.write(w, http.StatusCreated, map[string]any{"volume": v.api})
		return
	}
	if len(seg) < 2 {
		f.notFound(w)
		return
	}
	v := f.volumes[seg[1]]
	if v == nil {
		f.notFound(w)
		return
	}
	switch {
	case len(seg) == 2 && r.Method == http.MethodGet:
		f.advanceVolume(v)
		f.write(w, http.StatusOK, map[string]any{"volume": v.api})
	case len(seg) == 2 && r.Method == http.MethodDelete:
		if v.api.AttachedTo != "" {
			f.writeErr(w, http.StatusUnprocessableEntity, "attached", "Detach the volume first.")
			return
		}
		delete(f.volumes, v.api.ID)
		f.noContent(w)
	case len(seg) == 4 && seg[2] == "actions" && r.Method == http.MethodPost:
		switch seg[3] {
		case "attach":
			if v.api.Status != "available" {
				f.writeErr(w, http.StatusUnprocessableEntity, "not_available", "Only an available volume can be attached.")
				return
			}
			s := f.servers[str(body, "server")]
			if s == nil || s.managed {
				f.writeErr(w, http.StatusNotFound, "server_not_found", "Server not found.")
				return
			}
			if s.api.Status != "running" {
				f.writeErr(w, http.StatusUnprocessableEntity, "server_not_running", "Volumes attach to running servers only.")
				return
			}
			if s.api.Region != v.api.Region {
				f.writeErr(w, http.StatusUnprocessableEntity, "region_mismatch", "The volume and the server must be in the same region.")
				return
			}
			v.api.Status, v.api.AttachedTo, v.pending = "attaching", s.api.ID, 1
			f.write(w, http.StatusOK, map[string]any{"volume": v.api})
		case "detach":
			if v.api.AttachedTo == "" || v.api.Status != "attached" {
				f.writeErr(w, http.StatusUnprocessableEntity, "not_attached", "The volume is not attached.")
				return
			}
			v.api.Status, v.pending = "detaching", 1
			f.write(w, http.StatusOK, map[string]any{"volume": v.api})
		case "resize":
			size, _ := num(body, "size_gb")
			if size < v.api.SizeGb {
				f.writeErr(w, http.StatusUnprocessableEntity, "resize_failed", "Volumes only grow.")
				return
			}
			v.api.SizeGb = size
			f.write(w, http.StatusOK, map[string]any{"volume": v.api})
		default:
			f.notFound(w)
		}
	default:
		f.notFound(w)
	}
}

func (f *fakeAPI) advanceVolume(v *fakeVolume) {
	if v.pending > 0 {
		v.pending--
		return
	}
	switch v.api.Status {
	case "creating":
		v.api.Status = "available"
	case "attaching":
		v.api.Status, v.api.Device = "attached", "/dev/vdb"
	case "detaching":
		v.api.Status, v.api.AttachedTo, v.api.Device = "available", "", ""
	}
}

// ---- load balancers -----------------------------------------------------------------------------

func (f *fakeAPI) handleLoadBalancers(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 && r.Method == http.MethodPost {
		f.createLoadBalancer(w, body)
		return
	}
	if len(seg) < 2 {
		f.notFound(w)
		return
	}
	lb := f.lbs[seg[1]]
	if lb == nil {
		f.notFound(w)
		return
	}
	switch {
	case len(seg) == 2 && r.Method == http.MethodGet:
		if lb.api.Status == "provisioning" {
			if lb.pending > 0 {
				lb.pending--
			} else {
				lb.api.Status = "active"
			}
		}
		f.write(w, http.StatusOK, map[string]any{"load_balancer": lb.api})
	case len(seg) == 2 && r.Method == http.MethodPut:
		_, setLabel := body["label"]
		_, setFirewall := body["firewall_id"]
		if !setLabel && !setFirewall {
			f.writeErr(w, http.StatusUnprocessableEntity, "nothing_to_update", "Nothing to update: send label and / or firewall_id.")
			return
		}
		var firewallID *string
		if setFirewall {
			var ok bool
			if firewallID, ok = f.firewallFor(w, body); !ok {
				return
			}
			lb.api.FirewallID = firewallID
		}
		if setLabel {
			if l := strings.TrimSpace(str(body, "label")); l != "" {
				lb.api.Label = l
			}
		}
		f.write(w, http.StatusOK, map[string]any{"load_balancer": lb.api})
	case len(seg) == 2 && r.Method == http.MethodDelete:
		delete(f.lbs, lb.api.ID)
		f.noContent(w)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "listeners":
		f.addListener(w, lb, body)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "targets":
		f.addTarget(w, lb, body)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "certificates":
		f.addCertificate(w, lb, body)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "target-groups":
		f.createTargetGroup(w, lb, body)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "rules":
		f.createRule(w, lb, body)
	case len(seg) == 4 && r.Method == http.MethodPut && seg[2] == "listeners":
		f.updateListener(w, lb, seg[3], body)
	case len(seg) == 4 && r.Method == http.MethodPut && seg[2] == "target-groups":
		f.updateTargetGroup(w, lb, seg[3], body)
	case len(seg) == 4 && r.Method == http.MethodPut && seg[2] == "rules":
		f.updateRule(w, lb, seg[3], body)
	case len(seg) == 4 && r.Method == http.MethodDelete:
		f.removeLBItem(w, lb, seg[2], seg[3])
	default:
		f.notFound(w)
	}
}

func (f *fakeAPI) createLoadBalancer(w http.ResponseWriter, body map[string]any) {
	planID, _ := num(body, "plan_id")
	var plan *lbTypeAPI
	for i := range f.lbTypes {
		if f.lbTypes[i].ID == planID {
			plan = &f.lbTypes[i]
		}
	}
	regionID, _ := num(body, "region_id")
	loc, okLoc := f.location(strconv.FormatInt(regionID, 10))
	label := str(body, "label")
	algo := str(body, "algorithm")
	if plan == nil || !okLoc || label == "" || (algo != "round_robin" && algo != "leastconn" && algo != "source") {
		f.writeErr(w, http.StatusUnprocessableEntity, "validation_failed", "plan_id, label, region_id and algorithm are required.")
		return
	}
	projectID, ok := f.projectFor(w, body)
	if !ok {
		return
	}
	firewallID, ok := f.firewallFor(w, body)
	if !ok {
		return
	}
	price, traffic := plan.MonthlyPrice, plan.TrafficTb
	lb := &fakeLB{maxTargets: plan.MaxTargets, pending: 1, api: loadBalancerAPI{
		ID: f.newID(), Label: label, Status: "provisioning", Algorithm: algo, Plan: plan.Name, Region: loc.Label,
		IPv4: fmt.Sprintf("198.51.100.%d", f.seq%250+1), IPv6: fmt.Sprintf("2001:db8:1b::%x", f.seq),
		MonthlyPrice: &price, Currency: "USD", TrafficTb: &traffic, ProjectID: projectID, FirewallID: firewallID, Created: "2026-12-22T10:00:00+03:00",
		Listeners: []lbListenerAPI{}, Targets: []lbTargetAPI{}, Certificates: []lbCertificateAPI{},
	}}
	// Like API 1.22.0: every load balancer has a default target group.
	lb.api.TargetGroups = []lbTargetGroupAPI{{ID: f.newID(), Name: "default", IsDefault: true, HealthMode: "inherit", Created: "2026-12-22T10:00:00+03:00"}}
	// Like the API: without an explicit "listeners" list a default http:80 listener is created.
	if _, given := body["listeners"]; !given {
		lb.api.Listeners = append(lb.api.Listeners, lbListenerAPI{ID: f.nextInt(), Protocol: "http", Port: 80, HealthCheck: "TCP · 5s · rise 2/fall 3", TargetGroupID: lb.api.defaultTargetGroupID()})
	}
	if ts, _ := body["targets"].([]any); len(ts) > 0 {
		f.writeErr(w, http.StatusUnprocessableEntity, "validation_failed", "The fake API does not support initial targets.")
		return
	}
	f.lbs[lb.api.ID] = lb
	f.write(w, http.StatusCreated, map[string]any{"load_balancer": lb.api})
}

func (f *fakeAPI) addListener(w http.ResponseWriter, lb *fakeLB, body map[string]any) {
	proto := str(body, "protocol")
	port, _ := num(body, "port")
	if (proto != "tcp" && proto != "http" && proto != "https") || port < 1 || port > 65535 {
		f.writeErr(w, http.StatusUnprocessableEntity, "validation_failed", "protocol / port invalid.")
		return
	}
	cert := ""
	if proto == "https" {
		for _, c := range lb.api.Certificates {
			if c.ID == str(body, "certificate_id") {
				cert = c.ID
			}
		}
		if cert == "" {
			f.writeErr(w, http.StatusUnprocessableEntity, "certificate_required", "An https listener needs a valid certificate_id.")
			return
		}
	}
	group, ok := f.lbGroup(w, lb, body)
	if !ok {
		return
	}
	for _, l := range lb.api.Listeners {
		if l.Port == port {
			f.writeErr(w, http.StatusConflict, "listener_port_conflict", fmt.Sprintf("A listener on port %d already exists on this load balancer.", port))
			return
		}
	}
	l := lbListenerAPI{ID: f.nextInt(), Protocol: proto, Port: port, TLSCertificate: cert,
		RedirectHTTPS: boolean(body, "redirect_https"), Sticky: boolean(body, "sticky"), HealthCheck: "TCP · 5s · rise 2/fall 3", TargetGroupID: group}
	if tp, ok := num(body, "target_port"); ok {
		l.TargetPort = &tp
	}
	lb.api.Listeners = append(lb.api.Listeners, l)
	f.write(w, http.StatusCreated, map[string]any{"load_balancer": lb.api})
}

func (f *fakeAPI) addTarget(w http.ResponseWriter, lb *fakeLB, body map[string]any) {
	kind := "ip"
	if str(body, "type") == "server" {
		kind = "server"
	}
	ref := strings.TrimSpace(str(body, "target"))
	if kind == "ip" {
		if net.ParseIP(ref) == nil {
			f.writeErr(w, http.StatusUnprocessableEntity, "invalid_target", "Invalid IP target: a single IPv4 or IPv6 address.")
			return
		}
	} else if s := f.servers[ref]; s == nil || s.managed {
		f.writeErr(w, http.StatusUnprocessableEntity, "invalid_target", "Target server not found: it must be a server of your account.")
		return
	}
	group, ok := f.lbGroup(w, lb, body)
	if !ok {
		return
	}
	var port *int64
	if v, ok := num(body, "port"); ok {
		port = &v
	}
	// Like API 1.22.0: the same target and port twice in one group is refused, and the plan's limit counts
	// distinct servers / IP addresses (the same server in another group or on another port is free).
	distinct := map[string]bool{}
	for _, t := range lb.api.Targets {
		distinct[t.Type+"|"+t.Target] = true
		if group != "" && t.Type == kind && t.Target == ref && t.TargetGroupID == group && samePort(t.Port, port) {
			f.writeErr(w, http.StatusConflict, "duplicate_target", "This target is already in the target group with the same port.")
			return
		}
	}
	if lb.maxTargets > 0 && !distinct[kind+"|"+ref] && int64(len(distinct))+1 > lb.maxTargets {
		f.writeErr(w, http.StatusUnprocessableEntity, "target_limit_reached", fmt.Sprintf("This plan supports at most %d targets.", lb.maxTargets))
		return
	}
	t := lbTargetAPI{ID: f.nextInt(), Type: kind, Target: ref, Weight: 1, Port: port, TargetGroupID: group}
	if v, ok := num(body, "weight"); ok && v > 0 {
		t.Weight = v
	}
	lb.api.Targets = append(lb.api.Targets, t)
	f.write(w, http.StatusCreated, map[string]any{"load_balancer": lb.api})
}

func (f *fakeAPI) addCertificate(w http.ResponseWriter, lb *fakeLB, body map[string]any) {
	if !strings.Contains(str(body, "cert_pem"), "BEGIN CERTIFICATE") {
		f.writeErr(w, http.StatusUnprocessableEntity, "invalid_certificate", "Send a valid PEM certificate.")
		return
	}
	if !strings.Contains(str(body, "key_pem"), "PRIVATE KEY") {
		f.writeErr(w, http.StatusUnprocessableEntity, "key_mismatch", "The private key does not match the certificate.")
		return
	}
	c := lbCertificateAPI{ID: f.newID(), Name: str(body, "name"), Domains: []string{"app.example.test", "www.example.test"}, ExpiresAt: "2027-12-31T23:59:59+00:00"}
	lb.api.Certificates = append(lb.api.Certificates, c)
	f.write(w, http.StatusCreated, map[string]any{"certificate": c})
}

func (f *fakeAPI) removeLBItem(w http.ResponseWriter, lb *fakeLB, kind, id string) {
	switch kind {
	case "listeners":
		for i, l := range lb.api.Listeners {
			if strconv.FormatInt(l.ID, 10) == id {
				lb.api.Listeners = append(lb.api.Listeners[:i], lb.api.Listeners[i+1:]...)
				f.noContent(w)
				return
			}
		}
	case "targets":
		for i, t := range lb.api.Targets {
			if strconv.FormatInt(t.ID, 10) == id {
				lb.api.Targets = append(lb.api.Targets[:i], lb.api.Targets[i+1:]...)
				f.noContent(w)
				return
			}
		}
	case "target-groups":
		for i, g := range lb.api.TargetGroups {
			if g.ID != id {
				continue
			}
			if g.IsDefault {
				f.writeErr(w, http.StatusConflict, "default_target_group", "The default target group cannot be deleted.")
				return
			}
			for _, l := range lb.api.Listeners {
				used := l.TargetGroupID == id
				for _, r := range l.Rules {
					used = used || r.TargetGroupID == id
				}
				if used {
					f.writeErr(w, http.StatusConflict, "target_group_in_use", "A listener or rule sends traffic to this target group.")
					return
				}
			}
			kept := lb.api.Targets[:0]
			for _, t := range lb.api.Targets { // the group's targets go with it
				if t.TargetGroupID != id {
					kept = append(kept, t)
				}
			}
			lb.api.Targets = kept
			lb.api.TargetGroups = append(lb.api.TargetGroups[:i], lb.api.TargetGroups[i+1:]...)
			f.noContent(w)
			return
		}
	case "rules":
		for li := range lb.api.Listeners {
			l := &lb.api.Listeners[li]
			for i, r := range l.Rules {
				if r.ID == id {
					l.Rules = append(l.Rules[:i], l.Rules[i+1:]...)
					f.noContent(w)
					return
				}
			}
		}
	case "certificates":
		for i, c := range lb.api.Certificates {
			if c.ID == id {
				for _, l := range lb.api.Listeners {
					if l.TLSCertificate == id {
						f.writeErr(w, http.StatusConflict, "conflict", "The certificate is used by a listener.")
						return
					}
				}
				lb.api.Certificates = append(lb.api.Certificates[:i], lb.api.Certificates[i+1:]...)
				f.noContent(w)
				return
			}
		}
	}
	f.notFound(w)
}

// ---- load balancer target groups and rules (API 1.22.0) ------------------------------------------

func samePort(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// lbGroup - the target group a request names (left out, null or "" = the default group); false after a
// 422 for a group of another load balancer. "" for a load balancer of an older API (no groups).
func (f *fakeAPI) lbGroup(w http.ResponseWriter, lb *fakeLB, body map[string]any) (string, bool) {
	ref, _ := body["target_group_id"].(string)
	if ref == "" {
		return lb.api.defaultTargetGroupID(), true
	}
	for _, g := range lb.api.TargetGroups {
		if strings.EqualFold(g.ID, ref) {
			return g.ID, true
		}
	}
	f.writeErr(w, http.StatusUnprocessableEntity, "invalid_target_group", "target_group_id is not a target group of this load balancer.")
	return "", false
}

func (f *fakeAPI) listenerIndex(lb *fakeLB, id string) int {
	for i, l := range lb.api.Listeners {
		if strconv.FormatInt(l.ID, 10) == id {
			return i
		}
	}
	return -1
}

func (f *fakeAPI) updateListener(w http.ResponseWriter, lb *fakeLB, id string, body map[string]any) {
	i := f.listenerIndex(lb, id)
	if i < 0 {
		f.notFound(w)
		return
	}
	if len(body) == 0 {
		f.writeErr(w, http.StatusUnprocessableEntity, "nothing_to_update", "Nothing to update.")
		return
	}
	l := &lb.api.Listeners[i]
	if _, set := body["target_group_id"]; set {
		group, ok := f.lbGroup(w, lb, body)
		if !ok {
			return
		}
		l.TargetGroupID = group
	}
	if v, set := body["target_port"]; set {
		if v == nil {
			l.TargetPort = nil
		} else {
			tp, _ := num(body, "target_port")
			l.TargetPort = &tp
		}
	}
	if _, set := body["redirect_https"]; set {
		l.RedirectHTTPS = boolean(body, "redirect_https")
	}
	if _, set := body["sticky"]; set {
		l.Sticky = boolean(body, "sticky")
	}
	f.write(w, http.StatusOK, map[string]any{"load_balancer": lb.api})
}

func (f *fakeAPI) groupIndex(lb *fakeLB, id string) int {
	for i, g := range lb.api.TargetGroups {
		if g.ID == id {
			return i
		}
	}
	return -1
}

// groupSettings - name, port and health check of a group, like the API (health_path and health_expect
// only together with health_mode; an http check without a path checks "/"). False after an error.
func (f *fakeAPI) groupSettings(w http.ResponseWriter, lb *fakeLB, g *lbTargetGroupAPI, body map[string]any, creating bool) bool {
	if _, set := body["name"]; set || creating {
		name := strings.TrimSpace(str(body, "name"))
		if name == "" || len([]rune(name)) > 60 {
			f.writeErr(w, http.StatusUnprocessableEntity, "invalid_target_group_name", "Name: 1-60 characters.")
			return false
		}
		for _, o := range lb.api.TargetGroups {
			if o.ID != g.ID && strings.EqualFold(o.Name, name) {
				f.writeErr(w, http.StatusConflict, "target_group_name_taken", "Another target group has this name.")
				return false
			}
		}
		g.Name = name
	}
	if v, set := body["port"]; set || creating {
		if v == nil {
			g.Port = nil
		} else {
			p, _ := num(body, "port")
			if p < 1 || p > 65535 {
				f.writeErr(w, http.StatusUnprocessableEntity, "invalid_port", "Port: 1-65535.")
				return false
			}
			g.Port = &p
		}
	}
	if _, set := body["health_mode"]; set || creating {
		mode := str(body, "health_mode")
		switch mode {
		case "", "inherit":
			mode = "inherit"
		case "tcp", "http", "none":
		default:
			f.writeErr(w, http.StatusUnprocessableEntity, "validation_failed", "health_mode: inherit, tcp, http or none.")
			return false
		}
		g.HealthMode, g.HealthPath, g.HealthExpect = mode, nil, nil
		if mode == "http" {
			hp := strings.TrimSpace(str(body, "health_path"))
			if hp == "" {
				hp = "/"
			}
			g.HealthPath = &hp
			if he := strings.TrimSpace(str(body, "health_expect")); he != "" {
				g.HealthExpect = &he
			}
		}
	}
	return true
}

func (f *fakeAPI) createTargetGroup(w http.ResponseWriter, lb *fakeLB, body map[string]any) {
	g := lbTargetGroupAPI{ID: f.newID(), Created: "2026-12-29T10:00:00+03:00"}
	if !f.groupSettings(w, lb, &g, body, true) {
		return
	}
	lb.api.TargetGroups = append(lb.api.TargetGroups, g)
	f.write(w, http.StatusCreated, map[string]any{"target_group": g})
}

func (f *fakeAPI) updateTargetGroup(w http.ResponseWriter, lb *fakeLB, id string, body map[string]any) {
	i := f.groupIndex(lb, id)
	if i < 0 {
		f.notFound(w)
		return
	}
	if len(body) == 0 {
		f.writeErr(w, http.StatusUnprocessableEntity, "nothing_to_update", "Nothing to update.")
		return
	}
	g := lb.api.TargetGroups[i]
	if !f.groupSettings(w, lb, &g, body, false) {
		return
	}
	lb.api.TargetGroups[i] = g
	f.write(w, http.StatusOK, map[string]any{"target_group": g})
}

// ruleMatch - host and path as the API stores them (lower-case host without a trailing dot; "/" = no
// path), or an error code.
func ruleMatch(l lbListenerAPI, hostV, pathV any) (*string, *string, string) {
	h, _ := hostV.(string)
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	p, _ := pathV.(string)
	p = strings.TrimSpace(p)
	if p == "/" {
		p = ""
	}
	isHTTP := l.Protocol == "http" || l.Protocol == "https"
	switch {
	case h != "" && !lbRuleHostRe.MatchString(h):
		return nil, nil, "invalid_rule_host"
	case p != "" && !isHTTP:
		return nil, nil, "path_not_supported"
	case p != "" && !lbRulePathRe.MatchString(p):
		return nil, nil, "invalid_rule_path"
	case h == "" && (p == "" || !isHTTP):
		return nil, nil, "invalid_rule"
	}
	var hp, pp *string
	if h != "" {
		hp = &h
	}
	if p != "" {
		pp = &p
	}
	return hp, pp, ""
}

func sortRules(l *lbListenerAPI) {
	sort.SliceStable(l.Rules, func(i, j int) bool { return l.Rules[i].Priority < l.Rules[j].Priority })
}

func ruleDuplicate(l lbListenerAPI, host, path *string, except string) bool {
	val := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for _, r := range l.Rules {
		if r.ID != except && val(r.Host) == val(host) && val(r.Path) == val(path) {
			return true
		}
	}
	return false
}

func (f *fakeAPI) createRule(w http.ResponseWriter, lb *fakeLB, body map[string]any) {
	lid, _ := num(body, "listener_id")
	li := f.listenerIndex(lb, strconv.FormatInt(lid, 10))
	if li < 0 {
		f.writeErr(w, http.StatusUnprocessableEntity, "invalid_listener", "listener_id must be a listener of this load balancer.")
		return
	}
	l := &lb.api.Listeners[li]
	group, ok := f.lbGroup(w, lb, body)
	if !ok {
		return
	}
	host, path, code := ruleMatch(*l, body["host"], body["path"])
	if code != "" {
		f.writeErr(w, http.StatusUnprocessableEntity, code, "Invalid rule ("+code+").")
		return
	}
	if ruleDuplicate(*l, host, path, "") {
		f.writeErr(w, http.StatusConflict, "duplicate_rule", "The listener already has a rule for this host and path.")
		return
	}
	prio, given := num(body, "priority")
	if !given {
		prio = 0
		for _, r := range l.Rules {
			prio = max(prio, r.Priority)
		}
		prio = min(prio+10, 10000)
	}
	rule := lbRuleAPI{ID: f.newID(), ListenerID: l.ID, TargetGroupID: group, Priority: prio, Host: host, Path: path, Created: "2026-12-29T10:00:00+03:00"}
	l.Rules = append(l.Rules, rule)
	sortRules(l)
	f.write(w, http.StatusCreated, map[string]any{"rule": rule})
}

func (f *fakeAPI) updateRule(w http.ResponseWriter, lb *fakeLB, id string, body map[string]any) {
	for li := range lb.api.Listeners {
		l := &lb.api.Listeners[li]
		for i := range l.Rules {
			if l.Rules[i].ID != id {
				continue
			}
			if len(body) == 0 {
				f.writeErr(w, http.StatusUnprocessableEntity, "nothing_to_update", "Nothing to update.")
				return
			}
			rule := l.Rules[i]
			hostV, pathV := any(nil), any(nil)
			if rule.Host != nil {
				hostV = *rule.Host
			}
			if rule.Path != nil {
				pathV = *rule.Path
			}
			if v, set := body["host"]; set {
				hostV = v
			}
			if v, set := body["path"]; set {
				pathV = v
			}
			host, path, code := ruleMatch(*l, hostV, pathV)
			if code != "" {
				f.writeErr(w, http.StatusUnprocessableEntity, code, "Invalid rule ("+code+").")
				return
			}
			if ruleDuplicate(*l, host, path, rule.ID) {
				f.writeErr(w, http.StatusConflict, "duplicate_rule", "The listener already has a rule for this host and path.")
				return
			}
			if _, set := body["target_group_id"]; set {
				group, ok := f.lbGroup(w, lb, body)
				if !ok {
					return
				}
				rule.TargetGroupID = group
			}
			if p, set := num(body, "priority"); set {
				rule.Priority = p
			}
			rule.Host, rule.Path = host, path
			l.Rules[i] = rule
			sortRules(l)
			f.write(w, http.StatusOK, map[string]any{"rule": rule})
			return
		}
	}
	f.notFound(w)
}

// lbMoveListenerOutside - a listener's target group changed outside Terraform (panel / API).
func (f *fakeAPI) lbMoveListenerOutside(port int64, group string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, lb := range f.lbs {
		for i := range lb.api.Listeners {
			if lb.api.Listeners[i].Port == port {
				lb.api.Listeners[i].TargetGroupID = group
			}
		}
	}
}

// lbAddRuleOutside - a rule created outside Terraform on the listener with this port.
func (f *fakeAPI) lbAddRuleOutside(port int64, host, group string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, lb := range f.lbs {
		for i := range lb.api.Listeners {
			l := &lb.api.Listeners[i]
			if l.Port == port {
				h := host
				r := lbRuleAPI{ID: f.newID(), ListenerID: l.ID, TargetGroupID: group, Priority: 9000, Host: &h}
				l.Rules = append(l.Rules, r)
				return r.ID
			}
		}
	}
	f.t.Fatalf("fake API: no listener on port %d", port)
	return ""
}

// lbRemoveRuleOutside - a rule deleted outside Terraform.
func (f *fakeAPI) lbRemoveRuleOutside(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, lb := range f.lbs {
		for li := range lb.api.Listeners {
			l := &lb.api.Listeners[li]
			for i := range l.Rules {
				if l.Rules[i].ID == id {
					l.Rules = append(l.Rules[:i], l.Rules[i+1:]...)
					return
				}
			}
		}
	}
}

// lbGroupID - the id of the target group with this name.
func (f *fakeAPI) lbGroupID(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, lb := range f.lbs {
		for _, g := range lb.api.TargetGroups {
			if g.Name == name {
				return g.ID
			}
		}
	}
	f.t.Fatalf("fake API: no target group named %q", name)
	return ""
}

// ---- firewalls ----------------------------------------------------------------------------------

func (f *fakeAPI) handleFirewalls(w http.ResponseWriter, r *http.Request, seg []string, body map[string]any) {
	if len(seg) == 1 && r.Method == http.MethodPost {
		fw := &firewallAPI{ID: f.newID()}
		if !f.writeFirewall(w, fw, body) {
			return
		}
		f.firewalls[fw.ID] = fw
		f.write(w, http.StatusCreated, map[string]any{"firewall": f.firewallView(fw)})
		return
	}
	if len(seg) != 2 {
		f.notFound(w)
		return
	}
	fw := f.firewalls[seg[1]]
	if fw == nil {
		f.notFound(w)
		return
	}
	switch r.Method {
	case http.MethodGet:
		f.write(w, http.StatusOK, map[string]any{"firewall": f.firewallView(fw)})
	case http.MethodPut:
		if !f.writeFirewall(w, fw, body) {
			return
		}
		f.write(w, http.StatusOK, map[string]any{"firewall": f.firewallView(fw)})
	case http.MethodDelete:
		// Servers and load balancers using the firewall lose it (the API detaches them).
		for _, s := range f.servers {
			if s.api.FirewallID != nil && *s.api.FirewallID == fw.ID {
				s.api.FirewallID = nil
			}
		}
		for _, lb := range f.lbs {
			if lb.api.FirewallID != nil && *lb.api.FirewallID == fw.ID {
				lb.api.FirewallID = nil
			}
		}
		delete(f.firewalls, fw.ID)
		f.noContent(w)
	default:
		f.notFound(w)
	}
}

// writeFirewall - name, description and the rules as the API stores them: defaults filled in, tcp / udp
// rules without a port dropped, ordered by priority. Like the API, a priority that is sent must be 1-9999
// (null or left out = 10, 20, 30, … by position); otherwise 422 validation_failed and nothing changes.
func (f *fakeAPI) writeFirewall(w http.ResponseWriter, fw *firewallAPI, body map[string]any) bool {
	rules, _ := body["rules"].([]any)
	for i, x := range rules {
		m, _ := x.(map[string]any)
		if raw, sent := m["priority"]; sent && raw != nil {
			if v, ok := num(m, "priority"); !ok || v < 1 || v > 9999 {
				field := fmt.Sprintf("rules.%d.priority", i)
				f.writeErrDetails(w, http.StatusUnprocessableEntity, "validation_failed", field+" en az 1 olmalıdır.", map[string]any{field: []string{field + " en az 1 olmalıdır."}})
				return false
			}
		}
	}
	fw.Name, fw.Description = str(body, "name"), str(body, "description")
	fw.RuleSet = []firewallRuleAPI{}
	for i, x := range rules {
		m, _ := x.(map[string]any)
		rl := firewallRuleAPI{Action: "allow", Protocol: "tcp", Port: strings.TrimSpace(str(m, "port")), Source: strings.TrimSpace(str(m, "source"))}
		if str(m, "action") == "deny" {
			rl.Action = "deny"
		}
		switch p := str(m, "protocol"); p {
		case "udp", "icmp", "any":
			rl.Protocol = p
		}
		if rl.Port == "" && rl.Protocol != "icmp" && rl.Protocol != "any" {
			continue
		}
		if rl.Source == "" {
			rl.Source = "0.0.0.0/0"
		}
		if v, ok := num(m, "priority"); ok && v > 0 {
			rl.Priority = v
		} else {
			rl.Priority = int64(i+1) * 10
		}
		fw.RuleSet = append(fw.RuleSet, rl)
	}
	sort.SliceStable(fw.RuleSet, func(i, j int) bool { return fw.RuleSet[i].Priority < fw.RuleSet[j].Priority })
	return true
}

// firewallView - the firewall detail: where it is applied (servers, load balancers) in creation order.
func (f *fakeAPI) firewallView(fw *firewallAPI) firewallAPI {
	v := *fw
	v.ServerIDs, v.LoadBalancerIDs = []string{}, []string{}
	for id, s := range f.servers {
		if !s.managed && s.api.FirewallID != nil && *s.api.FirewallID == fw.ID {
			v.ServerIDs = append(v.ServerIDs, id)
		}
	}
	for id, lb := range f.lbs {
		if lb.api.FirewallID != nil && *lb.api.FirewallID == fw.ID {
			v.LoadBalancerIDs = append(v.LoadBalancerIDs, id)
		}
	}
	sort.Strings(v.ServerIDs) // fake IDs are sequential: sorted = created first
	sort.Strings(v.LoadBalancerIDs)
	return v
}
