package importer

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	_ "podux/migrations"
)

func newImporterTestApp(t *testing.T) *tests.TestApp {
	t.Helper()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("create test app: %v", err)
	}
	t.Cleanup(app.Cleanup)
	return app
}

func newImporterService(t *testing.T) (*Service, *tests.TestApp) {
	t.Helper()
	app := newImporterTestApp(t)
	return NewService(app), app
}

func encodeLink(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return LinkPrefix + base64.StdEncoding.EncodeToString(raw)
}

func encodeRawLink(t *testing.T, raw []byte) string {
	t.Helper()
	return LinkPrefix + base64.StdEncoding.EncodeToString(raw)
}

func countRecords(t *testing.T, app *tests.TestApp, collection string) int64 {
	t.Helper()
	count, err := app.CountRecords(collection)
	if err != nil {
		t.Fatalf("count %s: %v", collection, err)
	}
	return count
}

func saveExistingServer(t *testing.T, app *tests.TestApp, name, addr string, port int) *core.Record {
	t.Helper()
	collection, err := app.FindCollectionByNameOrId("fh_servers")
	if err != nil {
		t.Fatalf("find fh_servers: %v", err)
	}
	record := core.NewRecord(collection)
	record.Set("serverName", name)
	record.Set("serverAddr", addr)
	record.Set("serverPort", port)
	record.Set("serverVersion", "built-in")
	record.Set("bootStatus", "stopped")
	if err := app.Save(record); err != nil {
		t.Fatalf("save server: %v", err)
	}
	return record
}

func mustValidationError(t *testing.T, err error) {
	t.Helper()
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("err = %v, want ValidationError", err)
	}
}

func TestParseLinkPreservesServerPayload(t *testing.T) {
	service, _ := newImporterService(t)
	link := encodeLink(t, map[string]any{
		"multiuser":  true,
		"user":       "team-a",
		"serverAddr": "frp.example.com",
		"serverPort": 7443,
		"auth": map[string]any{
			"method": "token",
			"token":  "s3cr3t-token",
		},
		"transport": map[string]any{
			"protocol": "quic",
			"tls": map[string]any{
				"enable":                    true,
				"serverName":                "frp.example.com",
				"certFile":                  "",
				"keyFile":                   "",
				"trustedCaFile":             "",
				"disableCustomTLSFirstByte": true,
			},
		},
		"metadatas": map[string]string{"env": "prod"},
	})

	preview, err := service.Parse(&ParseImportRequest{LinkContent: link})
	if err != nil {
		t.Fatalf("parse link: %v", err)
	}

	if len(preview.Warnings) != 0 {
		t.Fatalf("warnings = %#v, want none", preview.Warnings)
	}
	if len(preview.Proxies) != 0 {
		t.Fatalf("proxies = %d, want server-only payload", len(preview.Proxies))
	}
	if preview.Server.ServerAddr != "frp.example.com" || preview.Server.ServerPort != 7443 {
		t.Fatalf("server = %#v", preview.Server)
	}
	if preview.Server.User != "team-a" {
		t.Fatalf("user = %q, want team-a", preview.Server.User)
	}
	if preview.Server.Auth["method"] != "token" || preview.Server.Auth["token"] != "s3cr3t-token" {
		t.Fatalf("auth = %#v", preview.Server.Auth)
	}
	tls, _ := preview.Server.Transport["tls"].(map[string]any)
	if preview.Server.Transport["protocol"] != "quic" || tls["enable"] != true {
		t.Fatalf("transport = %#v", preview.Server.Transport)
	}
	if tls["certFile"] != "" || tls["keyFile"] != "" || tls["trustedCaFile"] != "" {
		t.Fatalf("empty certificate paths must stay valid: %#v", tls)
	}
	if tls["disableCustomTLSFirstByte"] != true {
		t.Fatalf("tls = %#v", tls)
	}
	if preview.Server.Metadatas["env"] != "prod" {
		t.Fatalf("metadatas = %#v", preview.Server.Metadatas)
	}
}

func TestParseLinkRejectsMalformedInput(t *testing.T) {
	service, _ := newImporterService(t)

	tests := []struct {
		name string
		link string
	}{
		{name: "missing prefix", link: "http://example.com/config"},
		{name: "invalid base64", link: LinkPrefix + "%%%not-base64%%%"},
		{name: "malformed json", link: encodeRawLink(t, []byte(`{"serverAddr":`))},
		{name: "non-object json", link: encodeRawLink(t, []byte(`["serverAddr"]`))},
		{name: "json string", link: encodeRawLink(t, []byte(`"serverAddr"`))},
		{name: "missing address", link: encodeLink(t, map[string]any{"serverPort": 7000})},
		{name: "zero port", link: encodeLink(t, map[string]any{"serverAddr": "frp.example.com", "serverPort": 0})},
		{name: "port too large", link: encodeLink(t, map[string]any{"serverAddr": "frp.example.com", "serverPort": 70000})},
		{name: "port as string", link: encodeLink(t, map[string]any{"serverAddr": "frp.example.com", "serverPort": "7000"})},
		{name: "auth wrong type", link: encodeLink(t, map[string]any{"serverAddr": "frp.example.com", "serverPort": 7000, "auth": "token"})},
		{name: "metadata value not string", link: encodeLink(t, map[string]any{
			"serverAddr": "frp.example.com",
			"serverPort": 7000,
			"auth":       map[string]any{"method": "token", "token": "s3cr3t-token"},
			"metadatas":  map[string]any{"bad": 1},
		})},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.Parse(&ParseImportRequest{LinkContent: tc.link})
			if err == nil {
				t.Fatal("err = nil, want validation failure")
			}
			mustValidationError(t, err)
			if strings.Contains(err.Error(), "s3cr3t-token") {
				t.Fatalf("error leaked credential: %v", err)
			}
		})
	}
}

func TestParseLinkWarnsUnknownFieldsWithoutLeakingValues(t *testing.T) {
	service, _ := newImporterService(t)
	link := encodeLink(t, map[string]any{
		"serverAddr": "frp.example.com",
		"serverPort": 7000,
		"proxies": []map[string]any{{
			"name": "ssh",
			"auth": map[string]any{"token": "leaked-token"},
		}},
		"heartbeatTimeout": 30,
	})

	preview, err := service.Parse(&ParseImportRequest{LinkContent: link})
	if err != nil {
		t.Fatalf("parse link: %v", err)
	}

	if len(preview.Warnings) != 2 {
		t.Fatalf("warnings = %#v, want 2", preview.Warnings)
	}
	joined := strings.Join(preview.Warnings, "\n")
	for _, field := range []string{"heartbeatTimeout", "proxies"} {
		if !strings.Contains(joined, field) {
			t.Fatalf("warnings = %#v, want field %q", preview.Warnings, field)
		}
	}
	if strings.Contains(joined, "leaked-token") {
		t.Fatalf("warning leaked payload value: %v", joined)
	}
	if len(preview.Proxies) != 0 {
		t.Fatalf("proxies = %d, want none", len(preview.Proxies))
	}
}

func TestParseLinkRejectsOversizedContent(t *testing.T) {
	service, _ := newImporterService(t)
	link := encodeLink(t, map[string]any{
		"serverAddr": "frp.example.com",
		"serverPort": 7000,
		"user":       strings.Repeat("x", MaxImportLinkSize),
	})

	if len(link) <= MaxImportLinkSize {
		t.Fatalf("test link length = %d, want > %d", len(link), MaxImportLinkSize)
	}

	_, err := service.Parse(&ParseImportRequest{LinkContent: link})
	if err == nil {
		t.Fatal("err = nil, want oversize rejection")
	}
	mustValidationError(t, err)
	if !strings.Contains(err.Error(), "限制") {
		t.Fatalf("err = %v, want size limit message", err)
	}
}

func TestExecuteLinkCreatesServerOnlyAndReturnsServerID(t *testing.T) {
	service, app := newImporterService(t)
	link := encodeLink(t, map[string]any{
		"user":       "team-a",
		"serverAddr": "frp.example.com",
		"serverPort": 7443,
		"auth":       map[string]any{"method": "token", "token": "s3cr3t-token"},
		"transport": map[string]any{
			"protocol": "quic",
			"tls": map[string]any{
				"enable":        true,
				"certFile":      "",
				"keyFile":       "",
				"trustedCaFile": "",
			},
		},
		"metadatas": map[string]string{"env": "prod"},
	})

	result, err := service.ExecuteImport(&ExecuteImportRequest{
		LinkContent:  link,
		ServerName:   "linked server",
		ImportServer: true,
	})
	if err != nil {
		t.Fatalf("execute link: %v", err)
	}

	if !result.ServerImported || result.ServerID == "" {
		t.Fatalf("result = %#v, want imported server with id", result)
	}
	if result.ProxiesImported != 0 || result.ProxiesSkipped != 0 {
		t.Fatalf("result = %#v, want no proxies", result)
	}
	if count := countRecords(t, app, "fh_proxies"); count != 0 {
		t.Fatalf("proxies = %d, want 0", count)
	}

	record, err := app.FindRecordById("fh_servers", result.ServerID)
	if err != nil {
		t.Fatalf("find server: %v", err)
	}
	if record.GetString("serverName") != "linked server" ||
		record.GetString("serverAddr") != "frp.example.com" ||
		record.GetString("user") != "team-a" {
		t.Fatalf("server = %#v", record)
	}
	if !strings.Contains(record.GetString("auth"), "s3cr3t-token") {
		t.Fatalf("auth not preserved: %s", record.GetString("auth"))
	}
	if !strings.Contains(record.GetString("transport"), `"protocol":"quic"`) ||
		!strings.Contains(record.GetString("transport"), `"certFile":""`) {
		t.Fatalf("transport not preserved: %s", record.GetString("transport"))
	}
	if !strings.Contains(record.GetString("metadatas"), `"env":"prod"`) {
		t.Fatalf("metadatas not preserved: %s", record.GetString("metadatas"))
	}
}

func TestExecuteLinkDuplicateServerSkipsThenOverwrites(t *testing.T) {
	service, app := newImporterService(t)
	existing := saveExistingServer(t, app, "existing name", "frp.example.com", 7443)
	link := encodeLink(t, map[string]any{
		"user":       "new-user",
		"serverAddr": "frp.example.com",
		"serverPort": 7443,
		"auth":       map[string]any{"method": "token", "token": "new-token"},
	})

	result, err := service.ExecuteImport(&ExecuteImportRequest{
		LinkContent:  link,
		ServerName:   "ignored name",
		ImportServer: true,
	})
	if err != nil {
		t.Fatalf("skip duplicate: %v", err)
	}
	if result.ServerImported {
		t.Fatalf("result = %#v, want duplicate skipped", result)
	}
	if result.ServerID != existing.Id {
		t.Fatalf("serverId = %q, want %q", result.ServerID, existing.Id)
	}
	record, err := app.FindRecordById("fh_servers", existing.Id)
	if err != nil {
		t.Fatalf("find server: %v", err)
	}
	if record.GetString("serverName") != "existing name" {
		t.Fatalf("existing server was overwritten without opt-in: %#v", record)
	}

	result, err = service.ExecuteImport(&ExecuteImportRequest{
		LinkContent:     link,
		ServerName:      "updated name",
		ImportServer:    true,
		OverwriteServer: true,
	})
	if err != nil {
		t.Fatalf("overwrite duplicate: %v", err)
	}
	if !result.ServerImported || result.ServerID != existing.Id {
		t.Fatalf("result = %#v, want overwrite of %q", result, existing.Id)
	}
	record, err = app.FindRecordById("fh_servers", existing.Id)
	if err != nil {
		t.Fatalf("find server: %v", err)
	}
	if record.GetString("serverName") != "updated name" || record.GetString("user") != "new-user" {
		t.Fatalf("server not updated: %#v", record)
	}
	if count := countRecords(t, app, "fh_servers"); count != 1 {
		t.Fatalf("servers = %d, want 1", count)
	}
}

func TestInvalidLinkCreatesNoRecords(t *testing.T) {
	service, app := newImporterService(t)

	_, err := service.ExecuteImport(&ExecuteImportRequest{
		LinkContent:  LinkPrefix + "%%%broken%%%",
		ImportServer: true,
	})
	if err == nil {
		t.Fatal("err = nil, want rejection")
	}
	mustValidationError(t, err)
	if count := countRecords(t, app, "fh_servers"); count != 0 {
		t.Fatalf("servers = %d, want 0", count)
	}
	if count := countRecords(t, app, "fh_proxies"); count != 0 {
		t.Fatalf("proxies = %d, want 0", count)
	}
}

func TestAmbiguousOrEmptyImportSource(t *testing.T) {
	service, _ := newImporterService(t)

	_, err := service.Parse(&ParseImportRequest{})
	if err == nil {
		t.Fatal("empty source accepted")
	}
	mustValidationError(t, err)

	_, err = service.Parse(&ParseImportRequest{
		TomlContent: "serverAddr = \"frp.example.com\"",
		LinkContent: encodeLink(t, map[string]any{"serverAddr": "frp.example.com", "serverPort": 7000}),
	})
	if err == nil {
		t.Fatal("ambiguous source accepted")
	}
	mustValidationError(t, err)
}

func TestTomlVisitorsAreRejectedBeforePersistence(t *testing.T) {
	service, app := newImporterService(t)
	tomlContent := `
serverAddr = "frp.example.com"
serverPort = 7000

[[visitors]]
name = "visitor-1"
type = "tcp"
serverName = "ssh"
bindAddr = "127.0.0.1"
bindPort = 6000
`

	_, err := service.Parse(&ParseImportRequest{TomlContent: tomlContent})
	if err == nil {
		t.Fatal("preview accepted visitors")
	}
	mustValidationError(t, err)
	if !strings.Contains(err.Error(), "visitors") {
		t.Fatalf("err = %v, want visitors rejection", err)
	}

	_, err = service.ExecuteImport(&ExecuteImportRequest{
		TomlContent:  tomlContent,
		ImportServer: true,
	})
	if err == nil {
		t.Fatal("execute accepted visitors")
	}
	mustValidationError(t, err)
	if count := countRecords(t, app, "fh_servers"); count != 0 {
		t.Fatalf("servers = %d, want 0", count)
	}
	if count := countRecords(t, app, "fh_proxies"); count != 0 {
		t.Fatalf("proxies = %d, want 0", count)
	}
}

func TestTomlSyntaxErrorReportsPositionWithoutDumpingSecrets(t *testing.T) {
	service, _ := newImporterService(t)
	tomlContent := "serverAddr = \"frp.example.com\"\nauth.token = \"super-secret-token\"\n[broken\n"

	_, err := service.Parse(&ParseImportRequest{TomlContent: tomlContent})
	if err == nil {
		t.Fatal("err = nil, want syntax error")
	}
	mustValidationError(t, err)
	if !strings.Contains(err.Error(), "行") || !strings.Contains(err.Error(), "列") {
		t.Fatalf("err = %v, want line and column", err)
	}
	if strings.Contains(err.Error(), "super-secret-token") {
		t.Fatalf("err leaked TOML content: %v", err)
	}
}

func TestOmittedProxyOptionsImportAll(t *testing.T) {
	service, app := newImporterService(t)
	tomlContent := `
serverAddr = "frp.example.com"
serverPort = 7100

[[proxies]]
name = "alpha"
type = "tcp"
localIP = "127.0.0.1"
localPort = 2201
remotePort = 6201

[[proxies]]
name = "beta"
type = "udp"
localIP = "127.0.0.1"
localPort = 2202
remotePort = 6202
`

	result, err := service.ExecuteImport(&ExecuteImportRequest{
		TomlContent:  tomlContent,
		ImportServer: true,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.ProxiesImported != 2 || result.ProxiesSkipped != 0 {
		t.Fatalf("result = %#v, want all proxies imported", result)
	}
	if count := countRecords(t, app, "fh_proxies"); count != 2 {
		t.Fatalf("proxies = %d, want 2", count)
	}
}

func TestExplicitEmptyProxyOptionsSelectNone(t *testing.T) {
	service, app := newImporterService(t)
	tomlContent := `
serverAddr = "frp.example.com"
serverPort = 7200

[[proxies]]
name = "alpha"
type = "tcp"
localIP = "127.0.0.1"
localPort = 2201
remotePort = 6201

[[proxies]]
name = "beta"
type = "udp"
localIP = "127.0.0.1"
localPort = 2202
remotePort = 6202
`

	result, err := service.ExecuteImport(&ExecuteImportRequest{
		TomlContent:  tomlContent,
		ImportServer: true,
		Proxies:      []ProxyImportOption{},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.ProxiesImported != 0 || result.ProxiesSkipped != 2 {
		t.Fatalf("result = %#v, want all proxies skipped", result)
	}
	if count := countRecords(t, app, "fh_proxies"); count != 0 {
		t.Fatalf("proxies = %d, want 0", count)
	}
}

func TestExplicitFalseProxyOptionRemainsSkipped(t *testing.T) {
	service, app := newImporterService(t)
	tomlContent := `
serverAddr = "frp.example.com"
serverPort = 7300

[[proxies]]
name = "alpha"
type = "tcp"
localIP = "127.0.0.1"
localPort = 2201
remotePort = 6201

[[proxies]]
name = "beta"
type = "udp"
localIP = "127.0.0.1"
localPort = 2202
remotePort = 6202
`

	result, err := service.ExecuteImport(&ExecuteImportRequest{
		TomlContent:  tomlContent,
		ImportServer: true,
		Proxies: []ProxyImportOption{
			{Name: "alpha", Import: true},
			{Name: "beta", Import: false},
		},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.ProxiesImported != 1 || result.ProxiesSkipped != 1 {
		t.Fatalf("result = %#v, want one imported and one skipped", result)
	}
	if count := countRecords(t, app, "fh_proxies"); count != 1 {
		t.Fatalf("proxies = %d, want 1", count)
	}
}

func TestTomlPreservesTcpUdpHTTPAndHTTPSProxies(t *testing.T) {
	service, app := newImporterService(t)
	tomlContent := `
serverAddr = "frp.example.com"
serverPort = 7400

[[proxies]]
name = "tcp-proxy"
type = "tcp"
localIP = "127.0.0.1"
localPort = 2201
remotePort = 6201

[[proxies]]
name = "udp-proxy"
type = "udp"
localIP = "127.0.0.1"
localPort = 2202
remotePort = 6202

[[proxies]]
name = "http-proxy"
type = "http"
localIP = "127.0.0.1"
localPort = 8080
customDomains = ["http.example.com"]

[[proxies]]
name = "https-proxy"
type = "https"
localIP = "127.0.0.1"
localPort = 8443
customDomains = ["https.example.com"]
`

	result, err := service.ExecuteImport(&ExecuteImportRequest{
		TomlContent:  tomlContent,
		ImportServer: true,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.ProxiesImported != 4 {
		t.Fatalf("result = %#v, want 4 proxies", result)
	}

	records, err := app.FindAllRecords("fh_proxies")
	if err != nil {
		t.Fatalf("find proxies: %v", err)
	}
	got := map[string]string{}
	for _, record := range records {
		got[record.GetString("name")] = record.GetString("proxyType")
	}
	want := map[string]string{
		"tcp-proxy":   "tcp",
		"udp-proxy":   "udp",
		"http-proxy":  "http",
		"https-proxy": "https",
	}
	for name, proxyType := range want {
		if got[name] != proxyType {
			t.Fatalf("proxy %s type = %q, want %q (all: %#v)", name, got[name], proxyType, got)
		}
	}
}
