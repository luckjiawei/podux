package hooks

import (
	"podux/internal/application/integration"
	"podux/internal/application/tunnel"

	"github.com/pocketbase/pocketbase/core"
)

// Register wires all PocketBase record hooks for the application.
func Register(app core.App, cloudflareService *integration.CloudflareService, frpcProvider tunnel.Provider) {
	registerIntegrationHooks(app)
	registerProxyHooks(app, cloudflareService, frpcProvider)

	// After the server is up, retry DNS reconciliation once for active
	// cloudflare integrations. This covers records that failed while the API
	// token lacked DNS permissions, without blocking startup.
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		go cloudflareService.AutoReconcileDNS()
		return e.Next()
	})
}
