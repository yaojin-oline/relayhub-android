package service

import (
	"context"
	"errors"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"relayhub/internal/adapters"
	"relayhub/internal/model"
)

const (
	perfCacheTTL            = 60 * time.Second
	perfUnsupportedCooldown = 5 * time.Minute
	perfErrorCooldown       = 30 * time.Second
	perfFetchTimeout        = 8 * time.Second
)

type sitePerfEntry struct {
	fetchedAt        time.Time
	unsupportedUntil time.Time
	retryAfter       time.Time
	windowStart      int64
	windowEnd        int64
	summary          *adapters.PerfSummaryStats
	models           map[string]adapters.PerfModelSummary
	series           map[string][]adapters.PerfSuccessPoint
	queriedKeys      map[string]bool
}

type perfCache struct {
	mu     sync.Mutex
	bySite map[string]*sitePerfEntry
}

func (c *perfCache) key(siteID int64, hours int) string {
	return sitePerfCacheKey(siteID, hours)
}

func sitePerfCacheKey(siteID int64, hours int) string {
	return strings.Join([]string{itoa64(siteID), itoa64(int64(hours))}, ":")
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

type PlazaPerfModelSummary struct {
	ModelName           string                      `json:"model_name"`
	AvgLatencyMs        *int64                      `json:"avg_latency_ms"`
	SuccessRate         *float64                    `json:"success_rate"`
	AvgTps              *float64                    `json:"avg_tps"`
	RecentSuccessSeries []adapters.PerfSuccessPoint `json:"recent_success_series,omitempty"`
	Source              string                      `json:"source,omitempty"`
	WindowLabel         string                      `json:"window_label,omitempty"`
}

type PlazaPerfSummaryData struct {
	Summary             *adapters.PerfSummaryStats             `json:"summary,omitempty"`
	WindowStart         int64                                  `json:"window_start,omitempty"`
	WindowEnd           int64                                  `json:"window_end,omitempty"`
	Models              []PlazaPerfModelSummary                `json:"models"`
	RecentSuccessSeries map[string][]adapters.PerfSuccessPoint `json:"recent_success_series,omitempty"`
}

type PlazaPerfDetailData struct {
	Summary      *adapters.PerfSummaryStats `json:"summary,omitempty"`
	Series       []adapters.PerfSeriesPoint `json:"series,omitempty"`
	WindowStart  int64                      `json:"window_start,omitempty"`
	WindowEnd    int64                      `json:"window_end,omitempty"`
	ModelName    string                     `json:"model_name"`
	SeriesSchema string                     `json:"series_schema,omitempty"`
	Groups       []adapters.PerfGroup       `json:"groups"`
	Source       string                     `json:"source,omitempty"`
}

func siteDisplayName(site model.Site) string {
	if strings.TrimSpace(site.Name) != "" {
		return strings.TrimSpace(site.Name)
	}
	if strings.TrimSpace(site.Domain) != "" {
		return strings.TrimSpace(site.Domain)
	}
	return "站点 " + itoa64(site.ID)
}

func siteMatchesFilter(site model.Site, filter string) bool {
	filter = strings.TrimSpace(filter)
	if filter == "" || strings.EqualFold(filter, "all") {
		return true
	}
	if strings.EqualFold(siteDisplayName(site), filter) {
		return true
	}
	if strings.TrimSpace(site.Domain) != "" && strings.EqualFold(strings.TrimSpace(site.Domain), filter) {
		return true
	}
	return false
}

func (m *Manager) PlazaPerfSummary(ctx context.Context, hours int, recentModels []string, siteFilter string) (*PlazaPerfSummaryData, error) {
	if hours <= 0 {
		hours = 24
	}
	if hours > 24*30 {
		hours = 24 * 30
	}

	sites, err := m.store.ListSites(ctx)
	if err != nil {
		return nil, err
	}
	modelRows, _ := m.store.ListModels(ctx)
	re := m.tagRegex()

	// Canonicalize requested model names and map site -> baseKey -> []rawModelName.
	canonicalName := map[string]string{}
	requestedKeys := make([]string, 0, len(recentModels))
	requestedSet := map[string]bool{}
	for _, raw := range recentModels {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		base, _ := applyTag(re, trimmed)
		if base == "" {
			base = trimmed
		}
		k := strings.ToLower(base)
		if _, ok := canonicalName[k]; !ok {
			canonicalName[k] = trimmed
		}
		if !requestedSet[k] {
			requestedSet[k] = true
			requestedKeys = append(requestedKeys, k)
		}
	}

	siteRawModels := map[int64]map[string][]string{}
	for _, row := range modelRows {
		base, _ := applyTag(re, row.ModelName)
		if base == "" {
			base = strings.TrimSpace(row.ModelName)
		}
		if base == "" {
			continue
		}
		k := strings.ToLower(base)
		if _, ok := canonicalName[k]; !ok {
			canonicalName[k] = base
		}
		byBase := siteRawModels[row.SiteID]
		if byBase == nil {
			byBase = map[string][]string{}
			siteRawModels[row.SiteID] = byBase
		}
		byBase[k] = appendUnique(byBase[k], row.ModelName)
	}

	// Collect local usage_records stats (30d + 24h) for latency/TPS fallback and weighting.
	since30d := time.Now().AddDate(0, 0, -30).Unix()
	perfRows, _ := m.store.ModelPerfStats(ctx, since30d)
	type siteModelKey struct {
		siteID   int64
		modelKey string
	}
	siteUsageMap := map[siteModelKey]*usagePerfAgg{}
	totalUsageMap := map[string]*usagePerfAgg{}

	activeSiteMap := map[int64]model.Site{}
	for _, s := range sites {
		if s.Status == "disabled" || !siteMatchesFilter(s, siteFilter) {
			continue
		}
		activeSiteMap[s.ID] = s
	}

	for _, pr := range perfRows {
		if _, ok := activeSiteMap[pr.SiteID]; !ok {
			continue
		}
		base, _ := applyTag(re, pr.Model)
		if base == "" {
			base = strings.TrimSpace(pr.Model)
		}
		if base == "" {
			continue
		}
		k := strings.ToLower(base)
		if _, ok := canonicalName[k]; !ok {
			canonicalName[k] = base
		}
		smk := siteModelKey{siteID: pr.SiteID, modelKey: k}
		su := siteUsageMap[smk]
		if su == nil {
			su = &usagePerfAgg{}
			siteUsageMap[smk] = su
		}
		su.add(pr)

		tu := totalUsageMap[k]
		if tu == nil {
			tu = &usagePerfAgg{activeSites: map[int64]bool{}}
			totalUsageMap[k] = tu
		}
		tu.add(pr)
	}

	// Query upstream /api/perf-metrics/summary across matching active newapi sites.
	type siteUpstreamResult struct {
		siteID int64
		entry  *sitePerfEntry
	}
	targetSites := make([]model.Site, 0, len(activeSiteMap))
	for _, s := range activeSiteMap {
		if strings.EqualFold(strings.TrimSpace(s.Adapter), "sub2api") {
			continue
		}
		targetSites = append(targetSites, s)
	}
	sort.Slice(targetSites, func(i, j int) bool { return targetSites[i].ID < targetSites[j].ID })

	results := make([]siteUpstreamResult, len(targetSites))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, site := range targetSites {
		wg.Add(1)
		go func(idx int, site model.Site) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			entry := m.fetchSitePerfSummaryCached(ctx, site, hours, requestedKeys, siteRawModels[site.ID], re)
			results[idx] = siteUpstreamResult{siteID: site.ID, entry: entry}
		}(i, site)
	}
	wg.Wait()

	type siteModelMetric struct {
		siteID      int64
		weight      float64
		hasRate     bool
		successRate float64
		latencyMs   int64
		tps         float64
		series      []adapters.PerfSuccessPoint
	}
	perModelUpstream := map[string][]siteModelMetric{}
	var windowStart, windowEnd int64

	for _, res := range results {
		if res.entry == nil {
			continue
		}
		if res.entry.windowStart > 0 && (windowStart == 0 || res.entry.windowStart < windowStart) {
			windowStart = res.entry.windowStart
		}
		if res.entry.windowEnd > windowEnd {
			windowEnd = res.entry.windowEnd
		}
		seenKeys := map[string]bool{}
		for k := range res.entry.models {
			seenKeys[k] = true
		}
		for k := range res.entry.series {
			seenKeys[k] = true
		}
		for k := range seenKeys {
			if len(requestedSet) > 0 && !requestedSet[k] {
				continue
			}
			if _, ok := canonicalName[k]; !ok {
				if um, ok2 := res.entry.models[k]; ok2 && um.ModelName != "" {
					canonicalName[k] = um.ModelName
				} else {
					canonicalName[k] = k
				}
			}
			weight := 1.0
			if su := siteUsageMap[siteModelKey{siteID: res.siteID, modelKey: k}]; su != nil && su.requests30d > 0 {
				weight = float64(su.requests30d)
			}
			metric := siteModelMetric{
				siteID: res.siteID,
				weight: weight,
				series: res.entry.series[k],
			}
			if um, ok := res.entry.models[k]; ok {
				metric.hasRate = true
				metric.successRate = um.SuccessRate
				metric.latencyMs = um.AvgLatencyMs
				metric.tps = um.AvgTps
				if len(metric.series) == 0 && len(um.RecentSuccessSeries) > 0 {
					metric.series = um.RecentSuccessSeries
				}
			}
			perModelUpstream[k] = append(perModelUpstream[k], metric)
		}
	}

	// Build unified model keys set: requested models + any upstream + any local usage models.
	allKeysMap := map[string]bool{}
	for _, k := range requestedKeys {
		allKeysMap[k] = true
	}
	for k := range perModelUpstream {
		allKeysMap[k] = true
	}
	if len(requestedSet) == 0 {
		for k := range totalUsageMap {
			allKeysMap[k] = true
		}
	}
	allKeys := make([]string, 0, len(allKeysMap))
	for k := range allKeysMap {
		allKeys = append(allKeys, k)
	}
	sort.Strings(allKeys)

	out := &PlazaPerfSummaryData{
		WindowStart:         windowStart,
		WindowEnd:           windowEnd,
		Models:              make([]PlazaPerfModelSummary, 0, len(allKeys)),
		RecentSuccessSeries: map[string][]adapters.PerfSuccessPoint{},
	}

	var overallLatSum, overallRateSum, overallTpsSum float64
	var overallLatN, overallRateN, overallTpsN int

	for _, k := range allKeys {
		name := canonicalName[k]
		if name == "" {
			name = k
		}
		ups := perModelUpstream[k]
		usage := totalUsageMap[k]

		var (
			ratePtr   *float64
			latPtr    *int64
			tpsPtr    *float64
			seriesOut []adapters.PerfSuccessPoint
			fromUp    bool
			fromUsage bool
			winLabel  string
		)

		if len(ups) > 0 {
			var rateW, rateSum float64
			var latW, latSum float64
			var tpsW, tpsSum float64
			bucketRates := map[int64]struct {
				wSum float64
				wTot float64
			}{}

			for _, u := range ups {
				if u.hasRate {
					rateSum += u.successRate * u.weight
					rateW += u.weight
					fromUp = true
				}
				if u.latencyMs > 0 {
					latSum += float64(u.latencyMs) * u.weight
					latW += u.weight
					fromUp = true
				}
				if u.tps > 0 {
					tpsSum += u.tps * u.weight
					tpsW += u.weight
					fromUp = true
				}
				for _, pt := range u.series {
					b := bucketRates[pt.TS]
					b.wSum += pt.SuccessRate * u.weight
					b.wTot += u.weight
					bucketRates[pt.TS] = b
				}
			}

			if rateW > 0 {
				v := math.Round((rateSum/rateW)*100) / 100
				ratePtr = &v
				winLabel = "24h"
			}
			if latW > 0 {
				v := int64(math.Round(latSum / latW))
				latPtr = &v
				winLabel = "24h"
			}
			if tpsW > 0 {
				v := math.Round((tpsSum/tpsW)*100) / 100
				tpsPtr = &v
				winLabel = "24h"
			}
			if len(bucketRates) > 0 {
				seriesOut = make([]adapters.PerfSuccessPoint, 0, len(bucketRates))
				for ts, b := range bucketRates {
					if b.wTot <= 0 {
						continue
					}
					seriesOut = append(seriesOut, adapters.PerfSuccessPoint{
						TS:          ts,
						SuccessRate: math.Round((b.wSum/b.wTot)*100) / 100,
					})
				}
				sort.Slice(seriesOut, func(i, j int) bool { return seriesOut[i].TS < seriesOut[j].TS })
				if len(seriesOut) > 24 {
					seriesOut = seriesOut[len(seriesOut)-24:]
				}
				out.RecentSuccessSeries[name] = seriesOut
			}
		}

		// Supplement missing latency / throughput from usage_records (never fabricate success_rate).
		if usage != nil {
			_, lat30d, tps30d, lat24h, tps24h := usage.derivedValues()
			if latPtr == nil {
				if lat24h != nil {
					latPtr = lat24h
					fromUsage = true
					if winLabel == "" {
						winLabel = "24h"
					}
				} else if lat30d != nil {
					latPtr = lat30d
					fromUsage = true
					if winLabel == "" {
						winLabel = "30d"
					}
				}
			}
			if tpsPtr == nil {
				if tps24h != nil {
					tpsPtr = tps24h
					fromUsage = true
					if winLabel == "" {
						winLabel = "24h"
					}
				} else if tps30d != nil {
					tpsPtr = tps30d
					fromUsage = true
					if winLabel == "" {
						winLabel = "30d"
					}
				}
			}
		}

		if ratePtr == nil && latPtr == nil && tpsPtr == nil && len(seriesOut) == 0 {
			continue
		}

		source := ""
		switch {
		case fromUp && fromUsage:
			source = "mixed"
		case fromUp:
			source = "upstream"
		case fromUsage:
			source = "usage_records"
		}

		if ratePtr != nil {
			overallRateSum += *ratePtr
			overallRateN++
		}
		if latPtr != nil && *latPtr > 0 {
			overallLatSum += float64(*latPtr)
			overallLatN++
		}
		if tpsPtr != nil && *tpsPtr > 0 {
			overallTpsSum += *tpsPtr
			overallTpsN++
		}

		out.Models = append(out.Models, PlazaPerfModelSummary{
			ModelName:           name,
			AvgLatencyMs:        latPtr,
			SuccessRate:         ratePtr,
			AvgTps:              tpsPtr,
			RecentSuccessSeries: seriesOut,
			Source:              source,
			WindowLabel:         winLabel,
		})
	}

	if overallLatN > 0 || overallRateN > 0 || overallTpsN > 0 {
		s := &adapters.PerfSummaryStats{}
		if overallLatN > 0 {
			s.AvgLatencyMs = int64(math.Round(overallLatSum / float64(overallLatN)))
		}
		if overallRateN > 0 {
			v := math.Round((overallRateSum/float64(overallRateN))*100) / 100
			s.SuccessRate = &v
		}
		if overallTpsN > 0 {
			s.AvgTps = math.Round((overallTpsSum/float64(overallTpsN))*100) / 100
		}
		out.Summary = s
	}

	return out, nil
}

func (m *Manager) fetchSitePerfSummaryCached(
	ctx context.Context,
	site model.Site,
	hours int,
	requestedKeys []string,
	rawByBase map[string][]string,
	re *regexp.Regexp,
) *sitePerfEntry {
	now := time.Now()
	cKey := sitePerfCacheKey(site.ID, hours)

	m.perfCache.mu.Lock()
	if m.perfCache.bySite == nil {
		m.perfCache.bySite = map[string]*sitePerfEntry{}
	}
	cached := cloneSitePerfEntry(m.perfCache.bySite[cKey])
	if cached != nil {
		if now.Before(cached.unsupportedUntil) || now.Before(cached.retryAfter) {
			clone := cloneSitePerfEntry(cached)
			m.perfCache.mu.Unlock()
			return clone
		}
		if now.Sub(cached.fetchedAt) < perfCacheTTL {
			allCovered := true
			for _, k := range requestedKeys {
				if !cached.queriedKeys[k] {
					allCovered = false
					break
				}
			}
			if allCovered {
				clone := cloneSitePerfEntry(cached)
				m.perfCache.mu.Unlock()
				return clone
			}
		}
	}
	m.perfCache.mu.Unlock()

	// Determine raw model names to send as recent_model.
	var toFetchBase []string
	if cached != nil && now.Sub(cached.fetchedAt) < perfCacheTTL {
		for _, k := range requestedKeys {
			if !cached.queriedKeys[k] {
				toFetchBase = append(toFetchBase, k)
			}
		}
	} else {
		toFetchBase = append(toFetchBase, requestedKeys...)
	}

	rawNames := make([]string, 0, len(toFetchBase))
	seenRaw := map[string]bool{}
	for _, k := range toFetchBase {
		if len(rawByBase) > 0 {
			if candidates := rawByBase[k]; len(candidates) > 0 {
				for _, c := range candidates {
					if !seenRaw[c] {
						seenRaw[c] = true
						rawNames = append(rawNames, c)
					}
				}
				continue
			}
			// Site doesn't list this model in its catalog; still mark queried.
			continue
		}
		if seenRaw[k] {
			continue
		}
		seenRaw[k] = true
		rawNames = append(rawNames, k)
	}

	if cached != nil && now.Sub(cached.fetchedAt) < perfCacheTTL && len(rawNames) == 0 {
		m.perfCache.mu.Lock()
		if cur := m.perfCache.bySite[cKey]; cur != nil {
			for _, k := range toFetchBase {
				cur.queriedKeys[k] = true
			}
			clone := cloneSitePerfEntry(cur)
			m.perfCache.mu.Unlock()
			return clone
		}
		m.perfCache.mu.Unlock()
	}

	fetchCtx, cancel := context.WithTimeout(ctx, perfFetchTimeout)
	defer cancel()

	adapter, err := m.buildAdapter(fetchCtx, &site, m.decryptSession(&site))
	if err != nil {
		m.markSitePerfError(cKey, now, err)
		return nil
	}
	defer adapter.Close()

	newapiAdapter, ok := adapter.(*adapters.NewAPI)
	if !ok {
		return nil
	}
	data, err := newapiAdapter.FetchPerfMetricsSummary(fetchCtx, hours, rawNames)
	if err != nil {
		m.markSitePerfError(cKey, now, err)
		return nil
	}

	m.perfCache.mu.Lock()
	defer m.perfCache.mu.Unlock()
	if m.perfCache.bySite == nil {
		m.perfCache.bySite = map[string]*sitePerfEntry{}
	}
	entry := m.perfCache.bySite[cKey]
	if entry == nil || now.Sub(entry.fetchedAt) >= perfCacheTTL {
		entry = &sitePerfEntry{
			models:      map[string]adapters.PerfModelSummary{},
			series:      map[string][]adapters.PerfSuccessPoint{},
			queriedKeys: map[string]bool{},
		}
		m.perfCache.bySite[cKey] = entry
	}
	entry.fetchedAt = now
	entry.unsupportedUntil = time.Time{}
	entry.retryAfter = time.Time{}
	entry.windowStart = data.WindowStart
	entry.windowEnd = data.WindowEnd
	if data.Summary != nil {
		entry.summary = data.Summary
	}
	for _, k := range toFetchBase {
		entry.queriedKeys[k] = true
	}
	for _, um := range data.Models {
		base, _ := applyTag(re, um.ModelName)
		if base == "" {
			base = strings.TrimSpace(um.ModelName)
		}
		if base == "" {
			continue
		}
		k := strings.ToLower(base)
		entry.models[k] = um
		if len(um.RecentSuccessSeries) > 0 {
			entry.series[k] = um.RecentSuccessSeries
		}
	}
	for rawModel, pts := range data.RecentSuccessSeries {
		base, _ := applyTag(re, rawModel)
		if base == "" {
			base = strings.TrimSpace(rawModel)
		}
		if base == "" || len(pts) == 0 {
			continue
		}
		k := strings.ToLower(base)
		entry.series[k] = pts
	}
	return cloneSitePerfEntry(entry)
}

func (m *Manager) markSitePerfError(cKey string, now time.Time, err error) {
	m.perfCache.mu.Lock()
	defer m.perfCache.mu.Unlock()
	if m.perfCache.bySite == nil {
		m.perfCache.bySite = map[string]*sitePerfEntry{}
	}
	entry := m.perfCache.bySite[cKey]
	if entry == nil {
		entry = &sitePerfEntry{
			models:      map[string]adapters.PerfModelSummary{},
			series:      map[string][]adapters.PerfSuccessPoint{},
			queriedKeys: map[string]bool{},
		}
		m.perfCache.bySite[cKey] = entry
	}
	if errors.Is(err, adapters.ErrPerfMetricsUnsupported) {
		entry.unsupportedUntil = now.Add(perfUnsupportedCooldown)
	} else {
		entry.retryAfter = now.Add(perfErrorCooldown)
	}
}

func cloneSitePerfEntry(src *sitePerfEntry) *sitePerfEntry {
	if src == nil {
		return nil
	}
	out := &sitePerfEntry{
		fetchedAt:        src.fetchedAt,
		unsupportedUntil: src.unsupportedUntil,
		retryAfter:       src.retryAfter,
		windowStart:      src.windowStart,
		windowEnd:        src.windowEnd,
		summary:          src.summary,
		models:           make(map[string]adapters.PerfModelSummary, len(src.models)),
		series:           make(map[string][]adapters.PerfSuccessPoint, len(src.series)),
		queriedKeys:      make(map[string]bool, len(src.queriedKeys)),
	}
	for k, v := range src.models {
		out.models[k] = v
	}
	for k, v := range src.series {
		cp := make([]adapters.PerfSuccessPoint, len(v))
		copy(cp, v)
		out.series[k] = cp
	}
	for k, v := range src.queriedKeys {
		out.queriedKeys[k] = v
	}
	return out
}

func (m *Manager) PlazaPerfDetail(ctx context.Context, modelName string, hours int, siteFilter string) (*PlazaPerfDetailData, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil, errors.New("model is required")
	}
	if hours <= 0 {
		hours = 24
	}
	if hours > 24*30 {
		hours = 24 * 30
	}

	re := m.tagRegex()
	reqBase, _ := applyTag(re, modelName)
	if reqBase == "" {
		reqBase = modelName
	}
	reqKey := strings.ToLower(reqBase)

	sites, err := m.store.ListSites(ctx)
	if err != nil {
		return nil, err
	}
	modelRows, _ := m.store.ListModels(ctx)

	activeSites := map[int64]model.Site{}
	for _, s := range sites {
		if s.Status == "disabled" || !siteMatchesFilter(s, siteFilter) {
			continue
		}
		activeSites[s.ID] = s
	}

	siteRawModels := map[int64][]string{}
	for _, row := range modelRows {
		if _, ok := activeSites[row.SiteID]; !ok {
			continue
		}
		base, _ := applyTag(re, row.ModelName)
		if base == "" {
			base = strings.TrimSpace(row.ModelName)
		}
		if strings.EqualFold(base, reqBase) || strings.EqualFold(row.ModelName, modelName) {
			siteRawModels[row.SiteID] = appendUnique(siteRawModels[row.SiteID], row.ModelName)
		}
	}

	out := &PlazaPerfDetailData{
		ModelName: reqBase,
		Groups:    []adapters.PerfGroup{},
		Series:    []adapters.PerfSeriesPoint{},
	}

	type siteDetailRes struct {
		site   model.Site
		detail *adapters.PerfDetailData
	}
	var newapiSites []model.Site
	for _, s := range activeSites {
		if !strings.EqualFold(strings.TrimSpace(s.Adapter), "sub2api") {
			newapiSites = append(newapiSites, s)
		}
	}
	sort.Slice(newapiSites, func(i, j int) bool { return newapiSites[i].ID < newapiSites[j].ID })

	resList := make([]siteDetailRes, len(newapiSites))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, s := range newapiSites {
		wg.Add(1)
		go func(idx int, site model.Site) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			targets := siteRawModels[site.ID]
			if len(targets) == 0 {
				targets = []string{reqBase}
			}
			fetchCtx, cancel := context.WithTimeout(ctx, perfFetchTimeout)
			defer cancel()
			adapter, err := m.buildAdapter(fetchCtx, &site, m.decryptSession(&site))
			if err != nil {
				return
			}
			defer adapter.Close()
			newapiAdapter, ok := adapter.(*adapters.NewAPI)
			if !ok {
				return
			}
			for _, target := range targets {
				d, err := newapiAdapter.FetchPerfMetrics(fetchCtx, target, hours)
				if err == nil && d != nil {
					resList[idx] = siteDetailRes{site: site, detail: d}
					break
				}
			}
		}(i, s)
	}
	wg.Wait()

	hasUpstream := false
	upstreamSites := map[int64]bool{}
	bucketMap := map[int64]struct {
		ttftSum, latSum, rateSum, tpsSum float64
		ttftN, latN, rateN, tpsN         int
	}{}
	var sumLat, sumRate, sumTps float64
	var nLat, nRate, nTps int

	for _, r := range resList {
		if r.detail == nil {
			continue
		}
		d := r.detail
		if d.Summary == nil && len(d.Series) == 0 && len(d.Groups) == 0 {
			continue
		}
		hasUpstream = true
		upstreamSites[r.site.ID] = true
		sName := siteDisplayName(r.site)
		if d.WindowStart > 0 && (out.WindowStart == 0 || d.WindowStart < out.WindowStart) {
			out.WindowStart = d.WindowStart
		}
		if d.WindowEnd > out.WindowEnd {
			out.WindowEnd = d.WindowEnd
		}
		if d.Summary != nil {
			if d.Summary.SuccessRate != nil {
				sumRate += *d.Summary.SuccessRate
				nRate++
			}
			if d.Summary.AvgLatencyMs > 0 {
				sumLat += float64(d.Summary.AvgLatencyMs)
				nLat++
			}
			if d.Summary.AvgTps > 0 {
				sumTps += d.Summary.AvgTps
				nTps++
			}
		}
		for _, pt := range d.Series {
			b := bucketMap[pt.TS]
			if pt.AvgTtftMs > 0 {
				b.ttftSum += float64(pt.AvgTtftMs)
				b.ttftN++
			}
			if pt.AvgLatencyMs > 0 {
				b.latSum += float64(pt.AvgLatencyMs)
				b.latN++
			}
			if pt.SuccessRate != nil {
				b.rateSum += *pt.SuccessRate
				b.rateN++
			}
			if pt.AvgTps > 0 {
				b.tpsSum += pt.AvgTps
				b.tpsN++
			}
			bucketMap[pt.TS] = b
		}
		if len(d.Groups) > 0 {
			for _, g := range d.Groups {
				gCopy := g
				if len(d.Groups) == 1 {
					gCopy.Group = sName
				} else {
					gCopy.Group = sName + " · " + g.Group
				}
				out.Groups = append(out.Groups, gCopy)
			}
		} else if d.Summary != nil {
			out.Groups = append(out.Groups, adapters.PerfGroup{
				Group:        sName,
				AvgLatencyMs: d.Summary.AvgLatencyMs,
				SuccessRate:  d.Summary.SuccessRate,
				AvgTps:       d.Summary.AvgTps,
				Series:       d.Series,
			})
		}
	}

	// Fallback / supplement from local usage_records for sites without upstream detail.
	sinceTS := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
	hourlyRows, _ := m.store.ModelUsageHourlyStats(ctx, sinceTS)
	type siteHourAgg struct {
		latSum, latN   int64
		ttftSum, ttftN int64
		tpsTok, tpsMs  int64
	}
	bySiteHour := map[int64]map[int64]*siteHourAgg{}
	bySiteTotal := map[int64]*siteHourAgg{}
	for _, hr := range hourlyRows {
		if _, ok := activeSites[hr.SiteID]; !ok || upstreamSites[hr.SiteID] {
			continue
		}
		base, _ := applyTag(re, hr.Model)
		if base == "" {
			base = strings.TrimSpace(hr.Model)
		}
		if strings.ToLower(base) != reqKey {
			continue
		}
		if bySiteHour[hr.SiteID] == nil {
			bySiteHour[hr.SiteID] = map[int64]*siteHourAgg{}
		}
		ha := bySiteHour[hr.SiteID][hr.BucketTS]
		if ha == nil {
			ha = &siteHourAgg{}
			bySiteHour[hr.SiteID][hr.BucketTS] = ha
		}
		ha.latSum += hr.LatencySumMs
		ha.latN += hr.LatencySamples
		ha.ttftSum += hr.TtftSumMs
		ha.ttftN += hr.TtftSamples
		ha.tpsTok += hr.TpsOutputTokens
		ha.tpsMs += hr.TpsGenMs

		ta := bySiteTotal[hr.SiteID]
		if ta == nil {
			ta = &siteHourAgg{}
			bySiteTotal[hr.SiteID] = ta
		}
		ta.latSum += hr.LatencySumMs
		ta.latN += hr.LatencySamples
		ta.ttftSum += hr.TtftSumMs
		ta.ttftN += hr.TtftSamples
		ta.tpsTok += hr.TpsOutputTokens
		ta.tpsMs += hr.TpsGenMs
	}

	hasUsage := false
	for siteID, ta := range bySiteTotal {
		if ta.latN == 0 && ta.tpsMs == 0 {
			continue
		}
		hasUsage = true
		site := activeSites[siteID]
		grp := adapters.PerfGroup{
			Group: siteDisplayName(site),
		}
		if ta.latN > 0 {
			grp.AvgLatencyMs = int64(math.Round(float64(ta.latSum) / float64(ta.latN)))
			sumLat += float64(grp.AvgLatencyMs)
			nLat++
		}
		if ta.ttftN > 0 {
			grp.AvgTtftMs = int64(math.Round(float64(ta.ttftSum) / float64(ta.ttftN)))
		}
		if ta.tpsTok > 0 && ta.tpsMs > 0 {
			grp.AvgTps = math.Round(float64(ta.tpsTok)/(float64(ta.tpsMs)/1000.0)*100) / 100
			sumTps += grp.AvgTps
			nTps++
		}
		for ts, ha := range bySiteHour[siteID] {
			pt := adapters.PerfSeriesPoint{TS: ts}
			if ha.latN > 0 {
				pt.AvgLatencyMs = int64(math.Round(float64(ha.latSum) / float64(ha.latN)))
				b := bucketMap[ts]
				b.latSum += float64(pt.AvgLatencyMs)
				b.latN++
				bucketMap[ts] = b
			}
			if ha.ttftN > 0 {
				pt.AvgTtftMs = int64(math.Round(float64(ha.ttftSum) / float64(ha.ttftN)))
				b := bucketMap[ts]
				b.ttftSum += float64(pt.AvgTtftMs)
				b.ttftN++
				bucketMap[ts] = b
			}
			if ha.tpsTok > 0 && ha.tpsMs > 0 {
				pt.AvgTps = math.Round(float64(ha.tpsTok)/(float64(ha.tpsMs)/1000.0)*100) / 100
				b := bucketMap[ts]
				b.tpsSum += pt.AvgTps
				b.tpsN++
				bucketMap[ts] = b
			}
			grp.Series = append(grp.Series, pt)
		}
		sort.Slice(grp.Series, func(i, j int) bool { return grp.Series[i].TS < grp.Series[j].TS })
		out.Groups = append(out.Groups, grp)
	}

	for ts, b := range bucketMap {
		pt := adapters.PerfSeriesPoint{TS: ts}
		if b.ttftN > 0 {
			pt.AvgTtftMs = int64(math.Round(b.ttftSum / float64(b.ttftN)))
		}
		if b.latN > 0 {
			pt.AvgLatencyMs = int64(math.Round(b.latSum / float64(b.latN)))
		}
		if b.rateN > 0 {
			v := math.Round((b.rateSum/float64(b.rateN))*100) / 100
			pt.SuccessRate = &v
		}
		if b.tpsN > 0 {
			pt.AvgTps = math.Round((b.tpsSum/float64(b.tpsN))*100) / 100
		}
		out.Series = append(out.Series, pt)
	}
	sort.Slice(out.Series, func(i, j int) bool { return out.Series[i].TS < out.Series[j].TS })

	if nLat > 0 || nRate > 0 || nTps > 0 {
		s := &adapters.PerfSummaryStats{}
		if nLat > 0 {
			s.AvgLatencyMs = int64(math.Round(sumLat / float64(nLat)))
		}
		if nRate > 0 {
			v := math.Round((sumRate/float64(nRate))*100) / 100
			s.SuccessRate = &v
		}
		if nTps > 0 {
			s.AvgTps = math.Round((sumTps/float64(nTps))*100) / 100
		}
		out.Summary = s
	}

	switch {
	case hasUpstream && hasUsage:
		out.Source = "mixed"
	case hasUpstream:
		out.Source = "upstream"
	case hasUsage:
		out.Source = "usage_records"
	}

	return out, nil
}
