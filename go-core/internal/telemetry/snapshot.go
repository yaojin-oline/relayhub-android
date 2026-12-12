package telemetry

import (
	"context"
	"relayhub/internal/model"
	"relayhub/internal/store"
	"strings"
	"time"
)

type Snapshot struct {
	SiteTotal, SiteOK, SiteErr                                int
	Adapters                                                  map[string]int
	Features                                                  map[string]bool
	DBBucket, SyncOKBucket, FirstSyncBucket, UptimeDaysBucket string
}

func Collect(ctx context.Context, st store.Store, settings model.Settings, uptimeDays int64) (Snapshot, error) {
	sites, err := st.ListSites(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{Adapters: map[string]int{"new-api": 0, "one-api": 0, "sub2api": 0, "unknown": 0}, Features: map[string]bool{"notification": settings.NotifyEnabled, "auto_checkin": settings.AutoCheckin, "proxy": strings.TrimSpace(settings.Proxy) != "" || strings.TrimSpace(settings.ProxySubscription) != "", "cfsolve": strings.TrimSpace(settings.CaptchaProvider) != ""}}
	out.SiteTotal = len(sites)
	var firstSyncSeconds int64
	var firstSyncKnown bool
	for _, s := range sites {
		if s.CreatedAt != "" && s.LastSyncAt != "" {
			created, ce := time.Parse(time.RFC3339, s.CreatedAt)
			synced, se := time.Parse(time.RFC3339, s.LastSyncAt)
			if ce == nil && se == nil && synced.After(created) {
				d := int64(synced.Sub(created) / time.Second)
				if !firstSyncKnown || d < firstSyncSeconds {
					firstSyncSeconds, firstSyncKnown = d, true
				}
			}
		}
		switch strings.ToLower(s.Status) {
		case "ok", "success", "synced", "online":
			out.SiteOK++
		default:
			out.SiteErr++
		}
		a := strings.ToLower(strings.TrimSpace(s.Adapter))
		if a == "newapi" {
			a = "new-api"
		}
		if a != "new-api" && a != "one-api" && a != "sub2api" {
			a = "unknown"
		}
		out.Adapters[a]++
	}
	out.DBBucket = DBBucket(int64(out.SiteTotal))
	if out.SiteTotal > 0 {
		out.SyncOKBucket = SyncOKBucket(float64(out.SiteOK) * 100 / float64(out.SiteTotal))
	} else {
		out.SyncOKBucket = SyncOKBucket(0)
	}
	out.FirstSyncBucket = FirstSyncBucket(firstSyncSeconds, firstSyncKnown)
	out.UptimeDaysBucket = UptimeDaysBucket(uptimeDays)
	return out, nil
}
