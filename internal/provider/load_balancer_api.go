package provider

import (
	"fmt"
	"strconv"
	"strings"
)

// Yük dengeleyici API tipleri — LB ile alt kaynakları (listener / target / certificate) ortak kullanır.
// Alt kaynak oluşturma uçları (POST …/listeners, …/targets) yeni öğenin id'sini değil LB'nin tamamını
// döndürür; yeni öğe doğal anahtarıyla (protokol+port, tip+hedef+port) bulunur.

type lbListenerAPI struct {
	ID             int64  `json:"id"`
	Protocol       string `json:"protocol"`
	Port           int64  `json:"port"`
	TargetPort     *int64 `json:"target_port"`
	TLSCertificate string `json:"tls_certificate"`
	RedirectHTTPS  bool   `json:"redirect_https"`
	Sticky         bool   `json:"sticky"`
	HealthCheck    string `json:"health_check"`
}

type lbTargetAPI struct {
	ID     int64  `json:"id"`
	Type   string `json:"type"`
	Target string `json:"target"`
	Port   *int64 `json:"port"`
	Weight int64  `json:"weight"`
}

type lbCertificateAPI struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Domains   []string `json:"domains"`
	ExpiresAt string   `json:"expires_at"`
}

type loadBalancerAPI struct {
	ID           string             `json:"id"`
	Label        string             `json:"label"`
	Status       string             `json:"status"`
	StatusLabel  string             `json:"status_label"`
	Algorithm    string             `json:"algorithm"`
	IPv4         string             `json:"ipv4"`
	IPv6         string             `json:"ipv6"`
	Plan         string             `json:"plan"`
	MonthlyPrice float64            `json:"monthly_price"`
	Currency     string             `json:"currency"`
	TrafficTB    float64            `json:"traffic_tb"`
	Project      string             `json:"project"`
	Listeners    []lbListenerAPI    `json:"listeners"`
	Targets      []lbTargetAPI      `json:"targets"`
	Certificates []lbCertificateAPI `json:"certificates"`
}

type loadBalancerEnvelope struct {
	LoadBalancer loadBalancerAPI `json:"load_balancer"`
}

type lbTypeAPI struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	MaxConnections int64   `json:"max_connections"`
	ThroughputMbit int64   `json:"throughput_mbit"`
	MaxTargets     int64   `json:"max_targets"`
	VCPU           int64   `json:"vcpu"`
	RAMGb          float64 `json:"ram_gb"`
	TrafficTB      float64 `json:"traffic_tb"`
	MonthlyPrice   float64 `json:"monthly_price"`
	Currency       string  `json:"currency"`
}

type locationAPI struct {
	RegionID  int64  `json:"region_id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

// findLBType — plan adını (ör. `LB-1`, büyük/küçük harf duyarsız) GET /load-balancer-types'tan çözer.
func findLBType(c *Client, name string) (lbTypeAPI, error) {
	var out struct {
		Types []lbTypeAPI `json:"load_balancer_types"`
	}
	if err := c.Get("/load-balancer-types", &out); err != nil {
		return lbTypeAPI{}, err
	}
	names := make([]string, 0, len(out.Types))
	for _, t := range out.Types {
		if strings.EqualFold(t.Name, name) {
			return t, nil
		}
		names = append(names, t.Name)
	}
	return lbTypeAPI{}, fmt.Errorf("load balancer type %q not found (available: %s)", name, strings.Join(names, ", "))
}

// findRegionID — bölge slug'ını ya da adını (`tr-ist-1`, `İstanbul`) GET /locations'tan sayısal region_id'ye çözer.
func findRegionID(c *Client, location string) (int64, error) {
	var out struct {
		Locations []locationAPI `json:"locations"`
	}
	if err := c.Get("/locations", &out); err != nil {
		return 0, err
	}
	slugs := make([]string, 0, len(out.Locations))
	for _, l := range out.Locations {
		if strings.EqualFold(l.Slug, location) || strings.EqualFold(l.Name, location) {
			if l.RegionID == 0 || !l.Available {
				return 0, fmt.Errorf("location %q is not available", location)
			}
			return l.RegionID, nil
		}
		slugs = append(slugs, l.Slug)
	}
	return 0, fmt.Errorf("location %q not found (available: %s)", location, strings.Join(slugs, ", "))
}

// getLoadBalancer — GET /load-balancers/{id}.
func getLoadBalancer(c *Client, id string) (loadBalancerAPI, error) {
	var out loadBalancerEnvelope
	err := c.Get("/load-balancers/"+id, &out)
	return out.LoadBalancer, err
}

// splitSubID — `<lb-uuid>/<öğe-id>` biçimindeki bileşik id'yi böler.
func splitSubID(id string) (string, string, error) {
	lb, sub, ok := strings.Cut(id, "/")
	if !ok || lb == "" || sub == "" {
		return "", "", fmt.Errorf("expected `<load_balancer_id>/<id>`, got %q", id)
	}
	return lb, sub, nil
}

func subID(lb string, id int64) string { return lb + "/" + strconv.FormatInt(id, 10) }

func int64PtrEqual(p *int64, v int64, set bool) bool {
	if !set {
		return p == nil || *p == 0
	}
	return p != nil && *p == v
}
