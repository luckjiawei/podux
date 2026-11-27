package hooks

import (
	"context"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

// proxyTypeSyncTimeout bounds each tunnel sync triggered by the backfill.
const proxyTypeSyncTimeout = 30 * time.Second

// backfillProxyTypes repairs fh_proxies.type for rows created before the proxy
// form sent it. th_tunnels.type is authoritative:
//
//   - cloudflare tunnel → type must be "cloudflare"
//   - frp tunnel        → type must be "frp"
//
// Rows that already match are skipped, so running it on every start is
// idempotent. After a cloudflare row is repaired its integration is synced once
// (deduplicated by integration id) so the tunnel ingress and DNS pick the proxy
// up immediately instead of waiting for the next manual edit.
//
// Failures are only logged: a broken record must never block startup.
func backfillProxyTypes(app core.App, sync func(ctx context.Context, integrationID string) error) (repaired int) {
	logger := app.Logger().With("source", "proxy-type-backfill")

	tunnels, err := app.FindAllRecords("th_tunnels")
	if err != nil {
		logger.Error("proxy type backfill: list tunnels failed", "error", err)
		return 0
	}

	type tunnelInfo struct {
		tunnelType    string
		integrationID string
	}
	byID := make(map[string]tunnelInfo, len(tunnels))
	for _, tunnel := range tunnels {
		byID[tunnel.Id] = tunnelInfo{
			tunnelType:    tunnel.GetString("type"),
			integrationID: tunnel.GetString("integrationId"),
		}
	}

	proxies, err := app.FindAllRecords("fh_proxies")
	if err != nil {
		logger.Error("proxy type backfill: list proxies failed", "error", err)
		return 0
	}

	pendingSync := make(map[string]struct{})
	for _, proxy := range proxies {
		tunnelID := proxy.GetString("tunnelId")
		if tunnelID == "" {
			continue
		}
		tunnel, ok := byID[tunnelID]
		if !ok {
			continue
		}

		want := ""
		switch tunnel.tunnelType {
		case "cloudflare":
			want = "cloudflare"
		case "frp":
			want = "frp"
		default:
			continue
		}
		if proxy.GetString("type") == want {
			continue
		}

		previous := proxy.GetString("type")
		proxy.Set("type", want)
		if err := app.Save(proxy); err != nil {
			logger.Error("proxy type backfill: save proxy failed",
				"error", err, "proxyId", proxy.Id, "wanted", want)
			continue
		}
		repaired++
		logger.Info("proxy type backfilled",
			"proxyId", proxy.Id, "tunnelId", tunnelID, "from", previous, "to", want)

		if want == "cloudflare" && tunnel.integrationID != "" {
			pendingSync[tunnel.integrationID] = struct{}{}
		}
	}

	if sync != nil {
		for integrationID := range pendingSync {
			ctx, cancel := context.WithTimeout(context.Background(), proxyTypeSyncTimeout)
			syncErr := sync(ctx, integrationID)
			cancel()
			if syncErr != nil {
				logger.Warn("proxy type backfill: sync failed",
					"error", syncErr, "integrationId", integrationID)
				continue
			}
			logger.Info("proxy type backfill: sync done", "integrationId", integrationID)
		}
	}

	if repaired > 0 {
		logger.Info("proxy type backfill finished",
			"repaired", repaired, "syncedIntegrations", len(pendingSync))
	}
	return repaired
}
