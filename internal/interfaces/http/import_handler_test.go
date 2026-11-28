package httphandler

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"podux/internal/application/importer"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"

	_ "podux/migrations"
)

func newImportHandlerTest(t *testing.T) (*ImportHandler, *tests.TestApp) {
	t.Helper()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("create test app: %v", err)
	}
	t.Cleanup(app.Cleanup)
	service := importer.NewService(app)
	return NewImportHandler(app, service), app
}

func linkBody(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal link payload: %v", err)
	}
	link := importer.LinkPrefix + base64.StdEncoding.EncodeToString(raw)
	body, err := json.Marshal(map[string]string{"linkContent": link})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	return string(body)
}

func callImport(t *testing.T, app *tests.TestApp, handler func(*core.RequestEvent) error, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/import", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	event := &core.RequestEvent{App: app}
	event.Request = request
	event.Response = recorder
	if err := handler(event); err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	return recorder
}

func responseError(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", recorder.Body.String(), err)
	}
	return payload.Error
}

func TestImportPreviewAcceptsLinkAndReturnsWarnings(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := linkBody(t, map[string]any{
		"serverAddr":       "frp.example.com",
		"serverPort":       7000,
		"heartbeatTimeout": 30,
	})

	recorder := callImport(t, app, handler.handlePreview, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	var preview importer.ImportPreviewResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if preview.Server.ServerAddr != "frp.example.com" || len(preview.Proxies) != 0 {
		t.Fatalf("preview = %#v", preview)
	}
	if len(preview.Warnings) != 1 || !strings.Contains(preview.Warnings[0], "heartbeatTimeout") {
		t.Fatalf("warnings = %#v", preview.Warnings)
	}
}

func TestImportPreviewRejectsAmbiguousSource(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := linkBody(t, map[string]any{"serverAddr": "frp.example.com", "serverPort": 7000})
	body = strings.Replace(body, `"linkContent":`, `"tomlContent":"serverAddr = \"frp.example.com\"","linkContent":`, 1)

	recorder := callImport(t, app, handler.handlePreview, body)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestImportPreviewRejectsEmptySource(t *testing.T) {
	handler, app := newImportHandlerTest(t)

	recorder := callImport(t, app, handler.handlePreview, `{}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestImportPreviewRejectsOversizedLink(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := linkBody(t, map[string]any{
		"serverAddr": "frp.example.com",
		"serverPort": 7000,
		"user":       strings.Repeat("x", importer.MaxImportLinkSize),
	})

	recorder := callImport(t, app, handler.handlePreview, body)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(responseError(t, recorder), "限制") {
		t.Fatalf("error = %q, want size limit", responseError(t, recorder))
	}
}

func TestImportRejectsOversizedBody(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := `{"tomlContent":"` + strings.Repeat("x", maxImportBodyBytes) + `"}`

	recorder := callImport(t, app, handler.handlePreview, body)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestImportRejectsInvalidBody(t *testing.T) {
	handler, app := newImportHandlerTest(t)

	for _, body := range []string{`{`, `{"tomlContent":1}`, `null`} {
		recorder := callImport(t, app, handler.handlePreview, body)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %q: status = %d, want 400; body = %s", body, recorder.Code, recorder.Body.String())
		}
	}
}

func TestImportExecuteLinkReturnsServerID(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := linkBody(t, map[string]any{
		"serverAddr": "frp.example.com",
		"serverPort": 7000,
		"auth":       map[string]any{"method": "token", "token": "s3cr3t-token"},
	})
	body = `{"linkContent":` + extractLink(t, body) + `,"importServer":true,"serverName":"linked"}`

	recorder := callImport(t, app, handler.handleExecute, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	var response struct {
		Result importer.ImportResult `json:"result"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !response.Result.ServerImported || response.Result.ServerID == "" {
		t.Fatalf("result = %#v, want serverId", response.Result)
	}
	if count, err := app.CountRecords("fh_servers"); err != nil || count != 1 {
		t.Fatalf("servers = %d, err = %v, want 1", count, err)
	}
}

func TestImportExecuteInvalidLinkReturnsBadRequestAndPersistsNothing(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := `{"linkContent":"frp://%%%broken%%%","importServer":true}`

	recorder := callImport(t, app, handler.handleExecute, body)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
	if count, err := app.CountRecords("fh_servers"); err != nil || count != 0 {
		t.Fatalf("servers = %d, err = %v, want 0", count, err)
	}
}

func TestImportPreviewRejectsTomlVisitors(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := `{"tomlContent":"serverAddr = \"frp.example.com\"\n[[visitors]]\nname = \"v\"\ntype = \"tcp\"\n"}`

	recorder := callImport(t, app, handler.handlePreview, body)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestImportPreviewKeepsTomlCompatibility(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := `{"tomlContent":"serverAddr = \"frp.example.com\"\nserverPort = 7000\n"}`

	recorder := callImport(t, app, handler.handlePreview, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestImportErrorDoesNotLeakLinkCredentials(t *testing.T) {
	handler, app := newImportHandlerTest(t)
	body := `{"linkContent":"frp://` + base64.StdEncoding.EncodeToString([]byte(`{"serverAddr":"frp.example.com","serverPort":7000,"metadatas":{"secret":1},"auth":{"token":"leaked-token"}}`)) + `","importServer":true}`

	recorder := callImport(t, app, handler.handleExecute, body)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "leaked-token") {
		t.Fatalf("error leaked link credential: %s", recorder.Body.String())
	}
}

func extractLink(t *testing.T, body string) string {
	t.Helper()
	var payload struct {
		LinkContent string `json:"linkContent"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	encoded, err := json.Marshal(payload.LinkContent)
	if err != nil {
		t.Fatalf("encode link: %v", err)
	}
	return string(encoded)
}
