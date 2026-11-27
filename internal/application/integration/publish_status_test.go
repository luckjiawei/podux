package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// publishStub emulates the small slice of the Cloudflare API used by the
// publish-status and reconcile paths: tunnel configuration GET/PUT, zone lookup,
// and DNS record list/create.
type publishStub struct {
	mu          sync.Mutex
	t           *testing.T
	ingress     []string
	records     map[string][]DNSRecord
	permission  bool
	configReads int
}

func newPublishStub(t *testing.T) *publishStub {
	return &publishStub{t: t, records: map[string][]DNSRecord{}}
}

func (s *publishStub) writeEnvelope(w http.ResponseWriter, status int, success bool, result any, errs []map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": success,
		"errors":  errs,
		"result":  result,
	})
}

func (s *publishStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.permission {
		s.writeEnvelope(w, http.StatusForbidden, false, nil, []map[string]any{
			{"code": 9109, "message": "Unauthorized to access requested resource"},
		})
		return
	}

	switch {
	case r.URL.Path == "/accounts/acc-1/cfd_tunnel/tun-1/configurations" && r.Method == http.MethodGet:
		s.configReads++
		ingress := make([]map[string]any, 0, len(s.ingress)+1)
		for _, hostname := range s.ingress {
			ingress = append(ingress, map[string]any{"hostname": hostname, "service": "http://127.0.0.1:8080"})
		}
		ingress = append(ingress, map[string]any{"service": "http_status:404"})
		s.writeEnvelope(w, http.StatusOK, true, map[string]any{
			"config": map[string]any{"ingress": ingress},
		}, nil)

	case r.URL.Path == "/accounts/acc-1/cfd_tunnel/tun-1/configurations" && r.Method == http.MethodPut:
		var payload struct {
			Config struct {
				Ingress []struct {
					Hostname string `json:"hostname"`
				} `json:"ingress"`
			} `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			s.t.Errorf("decode ingress config: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.ingress = s.ingress[:0]
		for _, entry := range payload.Config.Ingress {
			if entry.Hostname != "" {
				s.ingress = append(s.ingress, entry.Hostname)
			}
		}
		s.writeEnvelope(w, http.StatusOK, true, map[string]any{}, nil)

	case r.URL.Path == "/zones" && r.Method == http.MethodGet:
		if r.URL.Query().Get("name") == "podux.io" {
			s.writeEnvelope(w, http.StatusOK, true, []map[string]any{{"id": "zone-1", "name": "podux.io"}}, nil)
			return
		}
		s.writeEnvelope(w, http.StatusOK, true, []map[string]any{}, nil)

	case r.URL.Path == "/zones/zone-1/dns_records" && r.Method == http.MethodGet:
		name := r.URL.Query().Get("name")
		s.writeEnvelope(w, http.StatusOK, true, s.records[name], nil)

	case r.URL.Path == "/zones/zone-1/dns_records" && r.Method == http.MethodPost:
		var body struct {
			Type    string `json:"type"`
			Name    string `json:"name"`
			Content string `json:"content"`
			Proxied bool   `json:"proxied"`
			TTL     int    `json:"ttl"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.t.Errorf("decode dns body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		record := DNSRecord{
			ID: "rec-" + body.Name, Type: body.Type, Name: body.Name,
			Content: body.Content, Proxied: body.Proxied, TTL: body.TTL,
		}
		s.records[body.Name] = append(s.records[body.Name], record)
		s.writeEnvelope(w, http.StatusOK, true, record, nil)

	default:
		s.t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		s.writeEnvelope(w, http.StatusNotFound, false, nil, []map[string]any{
			{"code": 7000, "message": "unexpected request"},
		})
	}
}

// usePublishStub swaps the API base for the duration of the test.
func usePublishStub(t *testing.T, stub *publishStub) {
	t.Helper()
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)

	oldBase := cloudflareAPIBase
	cloudflareAPIBase = srv.URL
	t.Cleanup(func() { cloudflareAPIBase = oldBase })
}

func singlePublishItem(t *testing.T, result PublishStatusResult) PublishStatusItem {
	t.Helper()
	if len(result.Items) != 1 {
		t.Fatalf("items = %#v, want exactly 1", result.Items)
	}
	return result.Items[0]
}

func TestCheckPublishStatusAllOK(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	stub := newPublishStub(t)
	stub.ingress = []string{"test.podux.io"}
	stub.records["test.podux.io"] = []DNSRecord{{
		ID: "rec-1", Type: "CNAME", Name: "test.podux.io",
		Content: "tun-1.cfargotunnel.com", Proxied: true, TTL: 1,
	}}
	usePublishStub(t, stub)

	result, err := NewCloudflareService(app).CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus err = %v", err)
	}
	item := singlePublishItem(t, result)
	if item.IngressState != PublishStateOK || item.DNSState != PublishStateOK {
		t.Fatalf("states = ingress %q dns %q, want ok/ok", item.IngressState, item.DNSState)
	}
	if item.ExpectedTarget != "tun-1.cfargotunnel.com" || item.ActualTarget != "tun-1.cfargotunnel.com" {
		t.Fatalf("targets = expected %q actual %q", item.ExpectedTarget, item.ActualTarget)
	}
	if stub.configReads != 1 {
		t.Fatalf("tunnel configuration read %d times, want 1", stub.configReads)
	}
}

func TestCheckPublishStatusDNSMissing(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	stub := newPublishStub(t)
	stub.ingress = []string{"test.podux.io"}
	usePublishStub(t, stub)

	result, err := NewCloudflareService(app).CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus err = %v", err)
	}
	item := singlePublishItem(t, result)
	if item.IngressState != PublishStateOK || item.DNSState != PublishStateMissing {
		t.Fatalf("states = ingress %q dns %q, want ok/missing", item.IngressState, item.DNSState)
	}
	if item.Error != "" || item.ErrorKind != "" {
		t.Fatalf("unexpected error %q kind %q for a plain missing record", item.Error, item.ErrorKind)
	}
}

func TestCheckPublishStatusDNSMismatch(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	stub := newPublishStub(t)
	stub.ingress = []string{"test.podux.io"}
	stub.records["test.podux.io"] = []DNSRecord{{
		ID: "rec-9", Type: "CNAME", Name: "test.podux.io",
		Content: "other-tunnel.cfargotunnel.com", Proxied: true, TTL: 1,
	}}
	usePublishStub(t, stub)

	result, err := NewCloudflareService(app).CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus err = %v", err)
	}
	item := singlePublishItem(t, result)
	if item.DNSState != PublishStateMismatch {
		t.Fatalf("dnsState = %q, want mismatch", item.DNSState)
	}
	if item.ActualTarget != "other-tunnel.cfargotunnel.com" {
		t.Fatalf("actualTarget = %q", item.ActualTarget)
	}
}

func TestCheckPublishStatusDNSNotProxied(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	stub := newPublishStub(t)
	stub.ingress = []string{"test.podux.io"}
	stub.records["test.podux.io"] = []DNSRecord{{
		ID: "rec-1", Type: "CNAME", Name: "test.podux.io",
		Content: "tun-1.cfargotunnel.com", Proxied: false, TTL: 1,
	}}
	usePublishStub(t, stub)

	result, err := NewCloudflareService(app).CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus err = %v", err)
	}
	item := singlePublishItem(t, result)
	if item.DNSState != PublishStateNotProxied {
		t.Fatalf("dnsState = %q, want not-proxied", item.DNSState)
	}
}

func TestCheckPublishStatusIngressMissing(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	stub := newPublishStub(t)
	// Tunnel config exists but has no route for the proxy.
	usePublishStub(t, stub)

	result, err := NewCloudflareService(app).CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus err = %v", err)
	}
	item := singlePublishItem(t, result)
	if item.IngressState != PublishStateMissing {
		t.Fatalf("ingressState = %q, want missing", item.IngressState)
	}
}

func TestCheckPublishStatusPermissionError(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	stub := newPublishStub(t)
	stub.permission = true
	usePublishStub(t, stub)

	result, err := NewCloudflareService(app).CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus err = %v, want a per-item error instead", err)
	}
	item := singlePublishItem(t, result)
	if item.IngressState != PublishStateUnknown || item.DNSState != PublishStateUnknown {
		t.Fatalf("states = %q/%q, want unknown/unknown", item.IngressState, item.DNSState)
	}
	if item.ErrorKind != "permission" {
		t.Fatalf("errorKind = %q, want permission", item.ErrorKind)
	}
	if !strings.Contains(item.Error, "Unauthorized") {
		t.Fatalf("error = %q, want the Cloudflare message", item.Error)
	}
}

func TestCheckPublishStatusAfterSync(t *testing.T) {
	app := newIntegrationTestApp(t)
	integrationRecord, _ := seedCloudflareProxy(t, app)

	stub := newPublishStub(t)
	usePublishStub(t, stub)

	service := NewCloudflareService(app)
	before, err := service.CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus before sync err = %v", err)
	}
	beforeItem := singlePublishItem(t, before)
	if beforeItem.IngressState != PublishStateMissing || beforeItem.DNSState != PublishStateMissing {
		t.Fatalf("before sync = %q/%q, want missing/missing",
			beforeItem.IngressState, beforeItem.DNSState)
	}

	reconciled, err := service.ReconcileDNS(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("ReconcileDNS err = %v", err)
	}
	if reconciled.IngressRoutes != 1 {
		t.Fatalf("ingressRoutes = %d, want 1", reconciled.IngressRoutes)
	}
	if reconciled.Created != 1 {
		t.Fatalf("created = %d, want 1", reconciled.Created)
	}

	after, err := service.CheckPublishStatus(context.Background(), integrationRecord.Id)
	if err != nil {
		t.Fatalf("CheckPublishStatus after sync err = %v", err)
	}
	afterItem := singlePublishItem(t, after)
	if afterItem.IngressState != PublishStateOK || afterItem.DNSState != PublishStateOK {
		t.Fatalf("after sync = %q/%q, want ok/ok", afterItem.IngressState, afterItem.DNSState)
	}
}
