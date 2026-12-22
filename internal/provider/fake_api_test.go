package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeAPI — an in-memory stand-in for the Tres API (v1) used by the resource tests. It follows the API
// contract the provider relies on: item / collection / error envelopes, the error codes
// (409 listener_port_conflict, 422 invalid_target / target_limit_reached / disk_shrink /
// invalid_server_type / invalid_project, 403 server_suspended, …) and the asynchronous status changes
// (a server provisions, a volume attaches, a load balancer becomes active).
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
	servers   map[string]*fakeServer
	networks  map[string]*networkAPI
	volumes   map[string]*fakeVolume
	lbs       map[string]*fakeLB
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
	managed   bool // a hidden VM of a managed service — never a valid load balancer target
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
		lbTypes: []lbTypeAPI{
			{ID: 21, Name: "LB-1", MaxConnections: 10000, ThroughputMbit: 1000, MaxTargets: 3, VCPU: 1, RAMGb: 1, TrafficTb: 20, MonthlyPrice: 2, Currency: "USD"},
			{ID: 22, Name: "LB-2", MaxConnections: 50000, ThroughputMbit: 5000, MaxTargets: 25, VCPU: 2, RAMGb: 2, TrafficTb: 20, MonthlyPrice: 4, Currency: "USD"},
		},
		servers:  map[string]*fakeServer{},
		networks: map[string]*networkAPI{},
		volumes:  map[string]*fakeVolume{},
		lbs:      map[string]*fakeLB{},
	}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) endpoint() string { return f.srv.URL + "/v1" }

// providerConfig — the provider block pointing at this fake.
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

// count — how many requests matched "METHOD /path" (a path ending in "*" matches a prefix).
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

// lastBody — the JSON body of the last "METHOD /path" request.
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

// addServer — a server created outside Terraform.
func (f *fakeAPI) addServer(api serverAPI) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	api.ID = f.newID()
	f.servers[api.ID] = &fakeServer{api: api}
	return api.ID
}

func strPtr(s string) *string { return &s }
func int64Ptr(v int64) *int64 { return &v }

// addManagedServer — a hidden VM of a managed service (database, load balancer, cluster node).
func (f *fakeAPI) addManagedServer() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := &fakeServer{api: serverAPI{ID: f.newID(), Name: "managed-vm", Status: "running", Region: "tr-ist-1"}, managed: true}
	f.servers[s.api.ID] = s
	return s.api.ID
}

// deleteNetworkOutside — the network disappears outside Terraform.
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

// notFound — the API's 404 envelope (code only).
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

// projectFor — project_id of a create request: an integer id or a uuid; absent → the default project.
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
		f.write(w, http.StatusOK, map[string]any{"server": s.api})
	case len(seg) == 2 && r.Method == http.MethodPut:
		if n := str(body, "name"); n != "" {
			s.api.Name = n
		}
		f.write(w, http.StatusOK, map[string]any{"server": s.api})
	case len(seg) == 2 && r.Method == http.MethodDelete:
		for _, v := range f.volumes {
			if v.api.AttachedTo == s.api.ID {
				f.writeErr(w, http.StatusUnprocessableEntity, "volumes_attached", "Block volumes are attached to this server.")
				return
			}
		}
		delete(f.servers, s.api.ID)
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
		f.write(w, http.StatusOK, map[string]any{"server": s.api})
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
	f.servers[s.api.ID] = s
	f.write(w, http.StatusCreated, map[string]any{"servers": []serverAPI{s.api}, "root_passwords": []string{"generated-root-password"}})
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
		f.write(w, http.StatusOK, map[string]any{"server": s.api})
		return
	}
	// Custom size — omitted fields keep their current value.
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
	f.write(w, http.StatusOK, map[string]any{"server": s.api})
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
		f.write(w, http.StatusCreated, map[string]any{"network": n})
		return
	}
	if len(seg) != 2 {
		f.notFound(w)
		return
	}
	n := f.networks[seg[1]]
	if n == nil {
		f.notFound(w)
		return
	}
	switch r.Method {
	case http.MethodGet:
		f.write(w, http.StatusOK, map[string]any{"network": n})
	case http.MethodDelete:
		delete(f.networks, n.ID)
		f.noContent(w)
	default:
		f.notFound(w)
	}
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
	case len(seg) == 2 && r.Method == http.MethodDelete:
		delete(f.lbs, lb.api.ID)
		f.noContent(w)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "listeners":
		f.addListener(w, lb, body)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "targets":
		f.addTarget(w, lb, body)
	case len(seg) == 3 && r.Method == http.MethodPost && seg[2] == "certificates":
		f.addCertificate(w, lb, body)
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
	price, traffic := plan.MonthlyPrice, plan.TrafficTb
	lb := &fakeLB{maxTargets: plan.MaxTargets, pending: 1, api: loadBalancerAPI{
		ID: f.newID(), Label: label, Status: "provisioning", Algorithm: algo, Plan: plan.Name, Region: loc.Label,
		IPv4: fmt.Sprintf("198.51.100.%d", f.seq%250+1), IPv6: fmt.Sprintf("2001:db8:1b::%x", f.seq),
		MonthlyPrice: &price, Currency: "USD", TrafficTb: &traffic, ProjectID: projectID, Created: "2026-12-22T10:00:00+03:00",
		Listeners: []lbListenerAPI{}, Targets: []lbTargetAPI{}, Certificates: []lbCertificateAPI{},
	}}
	// Like the API: without an explicit "listeners" list a default http:80 listener is created.
	if _, given := body["listeners"]; !given {
		lb.api.Listeners = append(lb.api.Listeners, lbListenerAPI{ID: f.nextInt(), Protocol: "http", Port: 80, HealthCheck: "TCP · 5s · rise 2/fall 3"})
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
	for _, l := range lb.api.Listeners {
		if l.Port == port {
			f.writeErr(w, http.StatusConflict, "listener_port_conflict", fmt.Sprintf("A listener on port %d already exists on this load balancer.", port))
			return
		}
	}
	l := lbListenerAPI{ID: f.nextInt(), Protocol: proto, Port: port, TLSCertificate: cert,
		RedirectHTTPS: boolean(body, "redirect_https"), Sticky: boolean(body, "sticky"), HealthCheck: "TCP · 5s · rise 2/fall 3"}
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
	if lb.maxTargets > 0 && int64(len(lb.api.Targets))+1 > lb.maxTargets {
		f.writeErr(w, http.StatusUnprocessableEntity, "target_limit_reached", fmt.Sprintf("This plan supports at most %d targets.", lb.maxTargets))
		return
	}
	t := lbTargetAPI{ID: f.nextInt(), Type: kind, Target: ref, Weight: 1}
	if v, ok := num(body, "weight"); ok && v > 0 {
		t.Weight = v
	}
	if v, ok := num(body, "port"); ok {
		t.Port = &v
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
