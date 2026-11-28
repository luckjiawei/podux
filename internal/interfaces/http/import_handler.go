package httphandler

import (
	"errors"
	"net/http"

	"podux/internal/application/importer"

	"github.com/pocketbase/pocketbase/core"
)

// maxImportBodyBytes bounds the whole request body. Link content has its own
// smaller limit in the importer service.
const maxImportBodyBytes = 1 << 20

type ImportHandler struct {
	app     core.App
	service *importer.Service
}

func NewImportHandler(app core.App, service *importer.Service) *ImportHandler {
	return &ImportHandler{app: app, service: service}
}

func (h *ImportHandler) RegisterHandlers(e *core.ServeEvent) {
	// Preview: parse TOML or a frpc-desktop link and return server/proxy info.
	e.Router.POST("/api/import/preview", requireAuth(h.handlePreview))

	// Execute: import servers and proxies within one transaction.
	e.Router.POST("/api/import/execute", requireAuth(h.handleExecute))
}

func (h *ImportHandler) handlePreview(e *core.RequestEvent) error {
	var req importer.ParseImportRequest
	if err := h.bindBody(e, &req); err != nil {
		return e.JSON(http.StatusBadRequest, map[string]interface{}{
			"error": "invalid request body",
		})
	}

	preview, err := h.service.Parse(&req)
	if err != nil {
		return writeImportError(e, err)
	}

	return e.JSON(http.StatusOK, preview)
}

func (h *ImportHandler) handleExecute(e *core.RequestEvent) error {
	var req importer.ExecuteImportRequest
	if err := h.bindBody(e, &req); err != nil {
		return e.JSON(http.StatusBadRequest, map[string]interface{}{
			"error": "invalid request body",
		})
	}

	result, err := h.service.ExecuteImport(&req)
	if err != nil {
		return writeImportError(e, err)
	}

	return e.JSON(http.StatusOK, map[string]interface{}{
		"message": "import successful",
		"result":  result,
	})
}

func (h *ImportHandler) bindBody(e *core.RequestEvent, dst interface{}) error {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, maxImportBodyBytes)
	return e.BindBody(dst)
}

func writeImportError(e *core.RequestEvent, err error) error {
	status := http.StatusInternalServerError
	var validation *importer.ValidationError
	if errors.As(err, &validation) {
		status = http.StatusBadRequest
	}
	return e.JSON(status, map[string]interface{}{
		"error": err.Error(),
	})
}
