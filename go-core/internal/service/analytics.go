package service

import "context"

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/store"
)

type TrendPoint struct {
	Day  string  `json:"day"`
	Cost float64 `json:"cost"`
}

type TrendSeries struct {
	SiteID int64     `json:"site_id"`
	Name   string    `json:"name"`
	Avatar string    `json:"avatar"`
	Data   []float64 `json:"data"`
}

type TopSiteView struct {
	SiteID   int64   `json:"site_id"`
	Name     string  `json:"name"`
	Avatar   string  `json:"avatar"`
	Domain   string  `json:"domain"`
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
	Balance  float64 `json:"balance"`
}

type CheckinSummary struct {
	Available int `json:"available"`
	Done      int `json:"done"`
}

type Dashboard struct {
	TodayCost    float64            `json:"today_cost"`
	WeekCost     float64            `json:"week_cost"`
	TotalBalance float64            `json:"total_balance"`
	TotalUsed    float64            `json:"total_used"`
	SiteCount    int                `json:"site_count"`
	HealthySites int                `json:"healthy_sites"`
	ErrorSites   int                `json:"error_sites"`
	Days         []string           `json:"days"`
	Series       []TrendSeries      `json:"series"`
	TopModels    []model.ModelUsage `json:"top_models"`
	TopSites     []TopSiteView      `json:"top_sites"`
	Profile      model.ProfileState `json:"profile"`
	Checkin      CheckinSummary     `json:"checkin"`
	UpdatedAt    string             `json:"updated_at"`
}

type ProfileDay struct {
	Day      string  `json:"day"`
	Cost     float64 `json:"cost"`
	Expected float64 `json:"expected"`
	Ratio    float64 `json:"ratio"`
	Weekend  bool    `json:"weekend"`
	Accepted bool    `json:"accepted"`
	Baseline bool    `json:"baseline"`
	NoData   bool    `json:"no_data"`
}

type Analysis struct {
	Profile         model.ProfileState `json:"profile"`
	Daily           []ProfileDay       `json:"daily"`
	TopModels       []model.ModelUsage `json:"top_models"`
	SiteShare       []TopSiteView      `json:"site_share"`
	WeekdayAvg      float64            `json:"weekday_avg"`
	WeekendAvg      float64            `json:"weekend_avg"`
	WeekdayBaseline float64            `json:"weekday_baseline"`
	WeekendBaseline float64            `json:"weekend_baseline"`
	Deviation       float64            `json:"deviation"`
}

type ModelOffer struct {
	SiteID          int64    `json:"site_id"`
	SiteName        string   `json:"site_name"`
	SiteAvatar      string   `json:"site_avatar"`
	SiteDomain      string   `json:"site_domain"`
	InputCNY        float64  `json:"input_cny"`
	OutputCNY       float64  `json:"output_cny"`
	PerCallCNY      float64  `json:"per_call_cny"`
	InputRaw        float64  `json:"input_raw"`
	OutputRaw       float64  `json:"output_raw"`
	PerCallRaw      float64  `json:"per_call_raw"`
	CurrencyRate    float64  `json:"currency_rate"`
	QuotaType       int      `json:"quota_type"`
	GroupRatio      float64  `json:"group_ratio"`
	Requests30d     int64    `json:"requests_30d,omitempty"`
	AvgOutputTokens *int64   `json:"avg_output_tokens,omitempty"`
	AvgLatencyMs    *int64   `json:"avg_latency_ms,omitempty"`
	AvgTps          *float64 `json:"avg_tps,omitempty"`
	AvgLatencyMs24h *int64   `json:"avg_latency_ms_24h,omitempty"`
	AvgTps24h       *float64 `json:"avg_tps_24h,omitempty"`
	LastUsedAt      int64    `json:"last_used_at,omitempty"`
	UpdatedAt       string   `json:"updated_at"`
}

type ModelGroup struct {
	BaseName    string       `json:"base_name"`
	DisplayName string       `json:"display_name"`
	Tag         string       `json:"tag"`
	Tags        []string     `json:"tags"`
	SiteCount   int          `json:"site_count"`
	MinInput    float64      `json:"min_input"`
	MinOutput   float64      `json:"min_output"`
	Offers      []ModelOffer `json:"offers"`
}

type ModelPlaza struct {
	Groups      []ModelGroup `json:"groups"`
	Tags        []string     `json:"tags"`
	TotalModels int          `json:"total_models"`
	TotalOffers int          `json:"total_offers"`
	SiteCount   int          `json:"site_count"`
}

// AvatarURL turns a stored `data:image/...;base64,...` icon into a short,
// cacheable URL.
//
// A site favicon costs ~96 KB once base64-encoded, and it used to be inlined
// into every /api/sites and /api/dashboard response. Those payloads were 99%
// repeated image data, which is exactly what made the skeleton screen sit
// there: the browser had to receive nearly 200 KB before anything could be
// painted. The bytes are now fetched once from /api/avatar/{id}.
func AvatarURL(id int64, raw string) string {
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(raw, "data:") {
		return raw
	}
	sum := md5.Sum([]byte(raw))
	return fmt.Sprintf("/api/avatar/%d?v=%x", id, sum[:4])
}

func (m *Manager) Dashboard(ctx context.Context, days int, topN int) (*Dashboard, error) {
	if days <= 0 {
		days = 14
	}
	if days > 365 {
		days = 365
	}
	if topN <= 0 {
		topN = 10
	}
	if topN > 100 {
		topN = 100
	}
	now := time.Now()
	startDay := now.AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	endDay := now.Format("2006-01-02")
	weekStart := now.AddDate(0, 0, -6).Format("2006-01-02")

	sites, err := m.store.ListSites(ctx)
	if err != nil {
		return nil, err
	}
	latest, err := m.store.LatestSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	d := &Dashboard{
		SiteCount: len(sites),
		UpdatedAt: store.NowISO(),
	}
	siteWeekRows, err := m.store.DailyBySite(ctx, weekStart, endDay)
	if err != nil {
		return nil, err
	}
	todayBySite := map[int64]float64{}
	weekBySite := map[int64]float64{}
	for _, row := range siteWeekRows {
		weekBySite[row.SiteID] += row.Cost
		if row.Day == endDay {
			todayBySite[row.SiteID] += row.Cost
		}
	}
	for _, site := range sites {
		if site.Status == "error" {
			d.ErrorSites++
		} else if site.Status == "active" {
			d.HealthySites++
		}
		today := todayBySite[site.ID]
		week := weekBySite[site.ID]
		if snap, ok := latest[site.ID]; ok {
			d.TotalBalance += snap.BalanceCNY
			d.TotalUsed += snap.TotalUsedCNY
			if snap.TodayUsedCNY > today {
				today = snap.TodayUsedCNY
			}
			if snap.WeekUsedCNY > week {
				week = snap.WeekUsedCNY
			}
		}
		if site.CheckinEnabled {
			d.Checkin.Available++
			if site.CheckedInToday {
				d.Checkin.Done++
			}
		}
		d.TodayCost += today
		d.WeekCost += week
	}

	for i := 0; i < days; i++ {
		day := now.AddDate(0, 0, -(days - 1 - i)).Format("2006-01-02")
		d.Days = append(d.Days, day)
	}
	siteDaily, err := m.store.DailyBySite(ctx, startDay, endDay)
	if err != nil {
		return nil, err
	}
	costMap := map[int64]map[string]float64{}
	for _, row := range siteDaily {
		if costMap[row.SiteID] == nil {
			costMap[row.SiteID] = map[string]float64{}
		}
		costMap[row.SiteID][row.Day] = row.Cost
	}
	siteByID := map[int64]model.Site{}
	for _, site := range sites {
		siteByID[site.ID] = site
	}
	for siteID, byDay := range costMap {
		site, ok := siteByID[siteID]
		if !ok {
			continue
		}
		series := TrendSeries{SiteID: siteID, Name: site.Name, Avatar: AvatarURL(siteID, site.Avatar)}
		if series.Name == "" {
			series.Name = site.Domain
		}
		for _, day := range d.Days {
			series.Data = append(series.Data, round2(byDay[day]))
		}
		d.Series = append(d.Series, series)
	}
	sort.Slice(d.Series, func(i, j int) bool {
		return sumFloats(d.Series[i].Data) > sumFloats(d.Series[j].Data)
	})

	d.TopModels, _ = m.store.TopModels(ctx, weekStart, endDay, topN)
	siteUsage, _ := m.store.TopSites(ctx, weekStart, endDay, len(sites))
	usageBySite := map[int64]model.SiteUsage{}
	for _, usage := range siteUsage {
		usageBySite[usage.SiteID] = usage
	}
	topSites := make([]TopSiteView, 0, len(sites))
	for _, site := range sites {
		if site.Status == "disabled" {
			continue
		}
		usage := usageBySite[site.ID]
		view := TopSiteView{
			SiteID: site.ID, Name: site.Name, Avatar: AvatarURL(site.ID, site.Avatar), Domain: site.Domain,
			Cost: usage.Cost, Requests: usage.Requests,
		}
		if view.Name == "" {
			view.Name = site.Domain
		}
		if snap, ok := latest[site.ID]; ok {
			view.Balance = snap.BalanceCNY
			// If the log API is disabled or failed, fall back to the site-side
			// snapshot instead of dropping the site from the ranking.
			if view.Cost <= 0 && snap.WeekUsedCNY > 0 {
				view.Cost = snap.WeekUsedCNY
				view.Requests = 0
			}
		}
		if view.Cost > 0 {
			topSites = append(topSites, view)
		}
	}
	sort.Slice(topSites, func(i, j int) bool {
		if topSites[i].Cost != topSites[j].Cost {
			return topSites[i].Cost > topSites[j].Cost
		}
		return topSites[i].SiteID < topSites[j].SiteID
	})
	if len(topSites) > 5 {
		topSites = topSites[:5]
	}
	d.TopSites = topSites
	profile, _, _, err := m.computeProfile(ctx)
	if err != nil {
		return nil, err
	}
	d.Profile = profile
	return d, nil
}

func sumFloats(v []float64) float64 {
	var total float64
	for _, x := range v {
		total += x
	}
	return total
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func (m *Manager) computeProfile(ctx context.Context) (model.ProfileState, []ProfileDay, []model.DailyTotal, error) {
	all, err := m.store.AllDailyTotals(ctx)
	if err != nil {
		return model.ProfileState{}, nil, nil, err
	}
	settings := m.Settings()
	threshold := settings.ProfileThreshold
	if threshold <= 0 {
		threshold = model.DefaultProfileThreshold
	}
	warningThreshold := settings.ProfileWarningThreshold
	if warningThreshold <= 0 || warningThreshold >= threshold {
		warningThreshold = 1.3
	}
	minSamples := settings.ProfileMinSamples
	if minSamples <= 0 {
		minSamples = 3
	}
	baselineDays := settings.ProfileBaselineDays
	if baselineDays <= 0 {
		baselineDays = 7
	}
	trendWindow := settings.ProfileTrendWindowDays
	if trendWindow <= 0 {
		trendWindow = 3
	}

	state := model.ProfileState{
		Version:          2,
		Threshold:        threshold,
		WarningThreshold: warningThreshold,
		UpdatedAt:        store.NowISO(),
	}
	if len(all) == 0 {
		state.WarmingUp = true
		return state, nil, all, nil
	}
	start := model.DayStart(all[0].Day)
	last := model.DayStart(all[len(all)-1].Day)
	costByDay := map[string]float64{}
	observed := map[string]bool{}
	for _, row := range all {
		costByDay[row.Day] = row.Cost
		observed[row.Day] = true
	}
	var days []string
	for d := start; !d.After(last); d = d.AddDate(0, 0, 1) {
		days = append(days, d.Format("2006-01-02"))
	}
	baselineEnd := start.AddDate(0, 0, baselineDays-1)
	if baselineEnd.After(last) {
		baselineEnd = last
		state.WarmingUp = true
	}
	state.BaselineStart = start.Format("2006-01-02")
	state.BaselineEnd = baselineEnd.Format("2006-01-02")

	var weekdaySum, weekendSum float64
	var weekdayN, weekendN int
	var baselineCosts []float64
	for _, day := range days {
		t := model.DayStart(day)
		if t.After(baselineEnd) {
			break
		}
		if !observed[day] {
			continue
		}
		cost := costByDay[day]
		baselineCosts = append(baselineCosts, cost)
		if isWeekend(t) {
			weekendSum += cost
			weekendN++
		} else {
			weekdaySum += cost
			weekdayN++
		}
	}
	if weekdayN > 0 {
		state.BaselineWeekday = weekdaySum / float64(weekdayN)
	}
	if weekendN > 0 {
		state.BaselineWeekend = weekendSum / float64(weekendN)
	}

	if len(baselineCosts) > 1 {
		state.BaselineStdDev = stdDev(baselineCosts)
		avgBaseline := (weekdaySum + weekendSum) / float64(weekdayN+weekendN)
		if avgBaseline > 0 {
			cv := state.BaselineStdDev / avgBaseline
			state.BaselineVolatile = cv > 0.5
		}
	}

	state.WeekdayAvg = state.BaselineWeekday
	state.WeekendAvg = state.BaselineWeekend
	state.WeekdaySamples = weekdayN
	state.WeekendSamples = weekendN
	if weekdayN+weekendN == 0 || weekdayN+weekendN < minSamples {
		state.WarmingUp = true
	}

	var out []ProfileDay
	var recentTrends []float64
	for i, day := range days {
		t := model.DayStart(day)
		weekend := isWeekend(t)
		cost, hasData := costByDay[day]
		if !hasData {
			out = append(out, ProfileDay{
				Day: day, Weekend: weekend, NoData: true, Baseline: !t.After(baselineEnd),
			})
			continue
		}
		if !t.After(baselineEnd) {
			expected := state.BaselineWeekday
			if weekend {
				expected = state.BaselineWeekend
			}
			if expected == 0 && len(baselineCosts) > 0 {
				expected = estimateMissing(costByDay, days[:i+1], weekend)
			}
			out = append(out, ProfileDay{
				Day: day, Cost: round2(cost), Expected: round2(expected),
				Ratio: ratioOf(cost, expected), Weekend: weekend, Accepted: true, Baseline: true,
			})
			continue
		}
		expected := state.WeekdayAvg
		if weekend {
			expected = state.WeekendAvg
		}
		if expected == 0 {
			expected = estimateMissing(costByDay, days[:i+1], weekend)
		}

		ratio := 0.0
		level := "normal"
		accepted := true
		category := ""
		if expected > 0 {
			ratio = math.Abs(cost-expected) / expected
			if ratio > threshold {
				accepted = false
				level = "critical"
				if cost > expected {
					category = "spike"
				} else {
					category = "drop"
				}
			} else if ratio > warningThreshold {
				level = "warning"
				if cost > expected {
					category = "elevated"
				} else {
					category = "below_expected"
				}
			}
		}

		recentTrends = append(recentTrends, cost-expected)
		if len(recentTrends) > trendWindow {
			recentTrends = recentTrends[1:]
		}

		if len(recentTrends) == trendWindow {
			trendDir := detectTrend(recentTrends)
			if trendDir == "up" {
				state.ConsecutiveTrendUp++
				state.ConsecutiveTrendDn = 0
				if state.ConsecutiveTrendUp >= trendWindow && category == "" {
					category = "trend_up"
					state.TrendDetected = true
					state.TrendDirection = "up"
				}
			} else if trendDir == "down" {
				state.ConsecutiveTrendDn++
				state.ConsecutiveTrendUp = 0
				if state.ConsecutiveTrendDn >= trendWindow && category == "" {
					category = "trend_down"
					state.TrendDetected = true
					state.TrendDirection = "down"
				}
			} else {
				state.ConsecutiveTrendUp = 0
				state.ConsecutiveTrendDn = 0
			}
		}

		if accepted {
			state.AcceptedDays++
			fastAdapt := (state.ConsecutiveTrendUp >= trendWindow || state.ConsecutiveTrendDn >= trendWindow)
			if weekend {
				state.WeekendSamples++
				alpha := ewmaAlpha(state.WeekendSamples, fastAdapt)
				state.WeekendAvg = state.WeekendAvg + alpha*(cost-state.WeekendAvg)
			} else {
				state.WeekdaySamples++
				alpha := ewmaAlpha(state.WeekdaySamples, fastAdapt)
				state.WeekdayAvg = state.WeekdayAvg + alpha*(cost-state.WeekdayAvg)
			}
		} else {
			state.RejectedDays++
		}
		if level == "warning" {
			state.WarningDays++
		}

		state.Events = append(state.Events, model.ProfileEvent{
			Day: day, Actual: round2(cost), Expected: round2(expected), Ratio: round2(ratio),
			Weekend: weekend, Accepted: accepted, Level: level, Category: category,
		})
		out = append(out, ProfileDay{
			Day: day, Cost: round2(cost), Expected: round2(expected),
			Ratio: round2(ratio), Weekend: weekend, Accepted: accepted,
		})
	}

	if len(state.Events) > 180 {
		state.Events = state.Events[len(state.Events)-180:]
	}

	cutoff := last.AddDate(0, 0, -6)
	for _, row := range out {
		if row.NoData {
			continue
		}
		t := model.DayStart(row.Day)
		if t.Before(cutoff) {
			continue
		}
		state.Recent7Actual += row.Cost
		state.Recent7Expected += row.Expected
	}
	state.WeekdayAvg = round2(state.WeekdayAvg)
	state.WeekendAvg = round2(state.WeekendAvg)
	state.BaselineWeekday = round2(state.BaselineWeekday)
	state.BaselineWeekend = round2(state.BaselineWeekend)
	state.BaselineStdDev = round2(state.BaselineStdDev)
	state.Recent7Actual = round2(state.Recent7Actual)
	state.Recent7Expected = round2(state.Recent7Expected)
	if m.notifications != nil {
		m.notifications.publish(state)
	}
	return state, out, all, nil
}

func isWeekend(t time.Time) bool {
	wd := t.Weekday()
	return wd == time.Saturday || wd == time.Sunday
}

func ratioOf(actual, expected float64) float64 {
	if expected <= 0 {
		return 0
	}
	return math.Abs(actual-expected) / expected
}

func ewmaAlpha(n int, fastAdapt bool) float64 {
	if n <= 1 {
		return 1.0
	}
	alpha := 1.0 / float64(n)
	if alpha < 0.05 {
		alpha = 0.05
	}
	if fastAdapt {
		alpha *= 3
		if alpha > 0.3 {
			alpha = 0.3
		}
	}
	return alpha
}

func stdDev(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	mean := sum / float64(len(values))
	variance := 0.0
	for _, v := range values {
		diff := v - mean
		variance += diff * diff
	}
	variance /= float64(len(values))
	return math.Sqrt(variance)
}

func detectTrend(diffs []float64) string {
	if len(diffs) < 2 {
		return "stable"
	}
	allPositive := true
	allNegative := true
	for _, d := range diffs {
		if d <= 0 {
			allPositive = false
		}
		if d >= 0 {
			allNegative = false
		}
	}
	if allPositive {
		return "up"
	}
	if allNegative {
		return "down"
	}
	return "stable"
}

func estimateMissing(costByDay map[string]float64, days []string, weekend bool) float64 {
	sum := 0.0
	count := 0
	for _, day := range days {
		t := model.DayStart(day)
		if isWeekend(t) != weekend {
			continue
		}
		if cost, ok := costByDay[day]; ok {
			sum += cost
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

func (m *Manager) Analysis(ctx context.Context) (*Analysis, error) {
	profile, days, _, err := m.computeProfile(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	monthStart := now.AddDate(0, 0, -29).Format("2006-01-02")
	endDay := now.Format("2006-01-02")
	a := &Analysis{
		Profile:         profile,
		Daily:           days,
		WeekdayAvg:      profile.WeekdayAvg,
		WeekendAvg:      profile.WeekendAvg,
		WeekdayBaseline: profile.BaselineWeekday,
		WeekendBaseline: profile.BaselineWeekend,
	}
	if len(days) > 60 {
		a.Daily = days[len(days)-60:]
	}
	a.TopModels, err = m.store.TopModels(ctx, monthStart, endDay, 10)
	if err != nil {
		return nil, fmt.Errorf("模型排行查询失败: %w", err)
	}
	siteUsage, err := m.store.TopSites(ctx, monthStart, endDay, 5)
	if err != nil {
		return nil, fmt.Errorf("站点排行查询失败: %w", err)
	}
	sites, err := m.store.ListSites(ctx)
	if err != nil {
		return nil, fmt.Errorf("站点列表查询失败: %w", err)
	}
	siteByID := map[int64]model.Site{}
	for _, site := range sites {
		siteByID[site.ID] = site
	}
	latest, err := m.store.LatestSnapshots(ctx)
	if err != nil {
		return nil, fmt.Errorf("站点快照查询失败: %w", err)
	}
	for _, usage := range siteUsage {
		site, ok := siteByID[usage.SiteID]
		if !ok {
			continue
		}
		view := TopSiteView{
			SiteID: site.ID, Name: site.Name, Avatar: AvatarURL(site.ID, site.Avatar), Domain: site.Domain,
			Cost: usage.Cost, Requests: usage.Requests,
		}
		if view.Name == "" {
			view.Name = site.Domain
		}
		if snap, ok := latest[site.ID]; ok {
			view.Balance = snap.BalanceCNY
		}
		a.SiteShare = append(a.SiteShare, view)
	}
	if profile.Recent7Expected > 0 {
		a.Deviation = (profile.Recent7Actual - profile.Recent7Expected) / profile.Recent7Expected
	}
	return a, nil
}

func (m *Manager) ModelPlaza(ctx context.Context, query, tag string, siteID int64, sortBy string, onlyPriced bool) (*ModelPlaza, error) {
	rows, err := m.store.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	re := m.tagRegex()
	groups := map[string]*ModelGroup{}
	tagSet := map[string]bool{}
	siteSet := map[int64]bool{}
	for _, row := range rows {
		base, modelTag := applyTag(re, row.ModelName)
		if base == "" {
			continue
		}
		if siteID > 0 && row.SiteID != siteID {
			continue
		}
		if tag != "" && !strings.EqualFold(modelTag, tag) {
			continue
		}
		if query != "" {
			q := strings.ToLower(query)
			if !strings.Contains(strings.ToLower(base), q) && !strings.Contains(strings.ToLower(row.ModelName), q) {
				continue
			}
		}
		rate := row.CurrencyRate
		if rate <= 0 {
			rate = 1
		}
		offer := ModelOffer{
			SiteID: row.SiteID, SiteName: row.SiteName, SiteAvatar: AvatarURL(row.SiteID, row.SiteAvatar),
			SiteDomain: row.SiteDomain,
			InputCNY:   round4(row.InputPrice * rate), OutputCNY: round4(row.OutputPrice * rate),
			PerCallCNY: round4(row.PerCallPrice * rate),
			InputRaw:   row.InputPrice, OutputRaw: row.OutputPrice, PerCallRaw: row.PerCallPrice,
			CurrencyRate: rate, QuotaType: row.QuotaType, GroupRatio: row.GroupRatio,
			UpdatedAt: row.UpdatedAt,
		}
		if onlyPriced && offer.InputCNY == 0 && offer.PerCallCNY == 0 {
			continue
		}
		key := strings.ToLower(base)
		g, ok := groups[key]
		if !ok {
			g = &ModelGroup{BaseName: base, DisplayName: base}
			groups[key] = g
		}
		if modelTag != "" {
			g.Tag = modelTag
			g.Tags = appendUnique(g.Tags, modelTag)
			tagSet[modelTag] = true
		}
		g.Offers = append(g.Offers, offer)
		siteSet[row.SiteID] = true
	}
	out := &ModelPlaza{SiteCount: len(siteSet)}
	for _, g := range groups {
		sort.Slice(g.Offers, func(i, j int) bool {
			a, b := g.Offers[i], g.Offers[j]
			if a.InputCNY == 0 {
				return false
			}
			if b.InputCNY == 0 {
				return true
			}
			return a.InputCNY < b.InputCNY
		})
		g.SiteCount = len(g.Offers)
		out.TotalOffers += len(g.Offers)
		g.MinInput = minPositive(g.Offers, func(o ModelOffer) float64 { return o.InputCNY })
		g.MinOutput = minPositive(g.Offers, func(o ModelOffer) float64 { return o.OutputCNY })
		out.Groups = append(out.Groups, *g)
	}
	out.TotalModels = len(out.Groups)
	for tag := range tagSet {
		out.Tags = append(out.Tags, tag)
	}
	sort.Strings(out.Tags)
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		switch sortBy {
		case "price":
			if a.MinInput == 0 {
				return false
			}
			if b.MinInput == 0 {
				return true
			}
			return a.MinInput < b.MinInput
		case "sites":
			return a.SiteCount > b.SiteCount
		default:
			return strings.ToLower(a.BaseName) < strings.ToLower(b.BaseName)
		}
	})
	return out, nil
}

// ---------------------------------------------------------------------------
// New API compatible model plaza (pricing) payload
// ---------------------------------------------------------------------------

type ModelPerf struct {
	Requests30d     int64    `json:"requests_30d"`
	AvgOutputTokens *int64   `json:"avg_output_tokens,omitempty"`
	ActiveSites     int      `json:"active_sites"`
	LastUsedAt      int64    `json:"last_used_at,omitempty"`
	AvgLatencyMs    *int64   `json:"avg_latency_ms,omitempty"`
	AvgTps          *float64 `json:"avg_tps,omitempty"`
	AvgLatencyMs24h *int64   `json:"avg_latency_ms_24h,omitempty"`
	AvgTps24h       *float64 `json:"avg_tps_24h,omitempty"`
	P50LatencyMs    *int64   `json:"p50_latency_ms,omitempty"`
	P95LatencyMs    *int64   `json:"p95_latency_ms,omitempty"`
	BestSite        *int64   `json:"best_site,omitempty"`
}

// siteWeight 计算站点权重，用于聚合算法
type siteWeight struct {
	siteID      int64
	requests    int64   // 该站点该模型的请求数
	weight      float64 // 综合权重
	isTopSite   bool    // 是否为用户常用站点
	isTopModel  bool    // 是否为该模型常用站点
	reliability float64 // 可靠性评分（有数据则为1，否则为0）
}

type usagePerfAgg struct {
	requests30d    int64
	compTokens30d  int64
	compSamples30d int64
	latSumMs30d    int64
	latSamples30d  int64
	tpsTokens30d   int64
	tpsGenMs30d    int64
	latSumMs24h    int64
	latSamples24h  int64
	tpsTokens24h   int64
	tpsGenMs24h    int64
	activeSites    map[int64]bool
	lastUsedAt     int64
}

func (a *usagePerfAgg) add(pr store.ModelPerfRow) {
	a.requests30d += pr.Requests30d
	a.compTokens30d += pr.CompletionTokens30d
	a.compSamples30d += pr.CompletionSamples30d
	a.latSumMs30d += pr.LatencySumMs30d
	a.latSamples30d += pr.LatencySamples30d
	a.tpsTokens30d += pr.TpsOutputTokens30d
	a.tpsGenMs30d += pr.TpsGenMs30d
	a.latSumMs24h += pr.LatencySumMs24h
	a.latSamples24h += pr.LatencySamples24h
	a.tpsTokens24h += pr.TpsOutputTokens24h
	a.tpsGenMs24h += pr.TpsGenMs24h
	if pr.Requests30d > 0 && a.activeSites != nil {
		a.activeSites[pr.SiteID] = true
	}
	if pr.LastUsedAt > a.lastUsedAt {
		a.lastUsedAt = pr.LastUsedAt
	}
}

func (a *usagePerfAgg) derivedValues() (avgOut *int64, lat30d *int64, tps30d *float64, lat24h *int64, tps24h *float64) {
	if a.compSamples30d > 0 {
		v := int64(math.Round(float64(a.compTokens30d) / float64(a.compSamples30d)))
		avgOut = &v
	}
	if a.latSamples30d > 0 {
		v := int64(math.Round(float64(a.latSumMs30d) / float64(a.latSamples30d)))
		lat30d = &v
	}
	if a.tpsTokens30d > 0 && a.tpsGenMs30d > 0 {
		v := math.Round(float64(a.tpsTokens30d)/(float64(a.tpsGenMs30d)/1000.0)*100) / 100
		tps30d = &v
	}
	if a.latSamples24h > 0 {
		v := int64(math.Round(float64(a.latSumMs24h) / float64(a.latSamples24h)))
		lat24h = &v
	}
	if a.tpsTokens24h > 0 && a.tpsGenMs24h > 0 {
		v := math.Round(float64(a.tpsTokens24h)/(float64(a.tpsGenMs24h)/1000.0)*100) / 100
		tps24h = &v
	}
	return
}

// computeSiteWeights 计算每个站点在该模型上的权重
// totalSiteRequests: 每个站点在全平台的总请求数（用于识别用户常用站点）
// modelSiteRequests: 每个站点在该模型上的请求数（用于识别模型常用站点）
func computeSiteWeights(totalSiteRequests map[int64]int64, modelSiteRequests map[int64]int64, topN int) []siteWeight {
	if topN <= 0 {
		topN = 3
	}

	// 找出用户最常用的站点（全局）
	type siteReq struct {
		siteID   int64
		requests int64
	}
	totalList := make([]siteReq, 0, len(totalSiteRequests))
	for sid, req := range totalSiteRequests {
		totalList = append(totalList, siteReq{siteID: sid, requests: req})
	}
	sort.Slice(totalList, func(i, j int) bool {
		return totalList[i].requests > totalList[j].requests
	})
	topSites := map[int64]bool{}
	for i := 0; i < topN && i < len(totalList); i++ {
		topSites[totalList[i].siteID] = true
	}

	// 找出该模型最常用的站点
	modelList := make([]siteReq, 0, len(modelSiteRequests))
	for sid, req := range modelSiteRequests {
		modelList = append(modelList, siteReq{siteID: sid, requests: req})
	}
	sort.Slice(modelList, func(i, j int) bool {
		return modelList[i].requests > modelList[j].requests
	})
	topModelSites := map[int64]bool{}
	for i := 0; i < topN && i < len(modelList); i++ {
		topModelSites[modelList[i].siteID] = true
	}

	// 计算每个站点的权重
	totalReqs := int64(0)
	for _, req := range modelSiteRequests {
		totalReqs += req
	}

	weights := make([]siteWeight, 0, len(modelSiteRequests))
	for sid, req := range modelSiteRequests {
		w := siteWeight{
			siteID:      sid,
			requests:    req,
			isTopSite:   topSites[sid],
			isTopModel:  topModelSites[sid],
			reliability: 1.0, // 有数据即为可靠
		}

		// 基础权重：该站点在该模型上的请求数占比
		if totalReqs > 0 {
			w.weight = float64(req) / float64(totalReqs)
		}

		// 权重加成：用户常用站点 +30%
		if w.isTopSite {
			w.weight *= 1.3
		}

		// 权重加成：模型常用站点 +20%
		if w.isTopModel {
			w.weight *= 1.2
		}

		weights = append(weights, w)
	}

	// 归一化权重
	totalWeight := 0.0
	for _, w := range weights {
		totalWeight += w.weight
	}
	if totalWeight > 0 {
		for i := range weights {
			weights[i].weight /= totalWeight
		}
	}

	return weights
}

// aggregatePerf 聚合多个站点的性能指标
// weights: 各站点权重
// sitePerfs: 各站点性能数据
func aggregatePerf(weights []siteWeight, sitePerfs map[int64]*usagePerfAgg) *ModelPerf {
	if len(weights) == 0 {
		return nil
	}

	perf := &ModelPerf{
		ActiveSites: len(weights),
	}

	// 聚合请求数（总和）
	var maxLastUsed int64
	for _, w := range weights {
		if sp := sitePerfs[w.siteID]; sp != nil {
			perf.Requests30d += sp.requests30d
			if sp.lastUsedAt > maxLastUsed {
				maxLastUsed = sp.lastUsedAt
			}
		}
	}
	perf.LastUsedAt = maxLastUsed

	// 聚合平均输出tokens（加权平均）
	var compTokensSum, compWeightSum float64
	for _, w := range weights {
		if sp := sitePerfs[w.siteID]; sp != nil && sp.compSamples30d > 0 {
			avgComp := float64(sp.compTokens30d) / float64(sp.compSamples30d)
			compTokensSum += avgComp * w.weight
			compWeightSum += w.weight
		}
	}
	if compWeightSum > 0 {
		v := int64(math.Round(compTokensSum / compWeightSum))
		perf.AvgOutputTokens = &v
	}

	// 聚合30天延迟（加权平均）
	var lat30dSum, lat30dWeight float64
	latValues30d := make([]int64, 0, len(weights))
	for _, w := range weights {
		if sp := sitePerfs[w.siteID]; sp != nil && sp.latSamples30d > 0 {
			avgLat := float64(sp.latSumMs30d) / float64(sp.latSamples30d)
			lat30dSum += avgLat * w.weight
			lat30dWeight += w.weight
			latValues30d = append(latValues30d, int64(math.Round(avgLat)))
		}
	}
	if lat30dWeight > 0 {
		v := int64(math.Round(lat30dSum / lat30dWeight))
		perf.AvgLatencyMs = &v
	}

	// 计算P50和P95延迟
	if len(latValues30d) > 0 {
		sort.Slice(latValues30d, func(i, j int) bool {
			return latValues30d[i] < latValues30d[j]
		})
		p50Idx := len(latValues30d) / 2
		p95Idx := int(math.Ceil(float64(len(latValues30d))*0.95)) - 1
		if p95Idx >= len(latValues30d) {
			p95Idx = len(latValues30d) - 1
		}
		perf.P50LatencyMs = &latValues30d[p50Idx]
		perf.P95LatencyMs = &latValues30d[p95Idx]
	}

	// 聚合30天TPS（加权调和平均更合理，但这里用加权平均）
	var tps30dSum, tps30dWeight float64
	for _, w := range weights {
		if sp := sitePerfs[w.siteID]; sp != nil && sp.tpsTokens30d > 0 && sp.tpsGenMs30d > 0 {
			tps := float64(sp.tpsTokens30d) / (float64(sp.tpsGenMs30d) / 1000.0)
			tps30dSum += tps * w.weight
			tps30dWeight += w.weight
		}
	}
	if tps30dWeight > 0 {
		v := math.Round((tps30dSum/tps30dWeight)*100) / 100
		perf.AvgTps = &v
	}

	// 聚合24小时延迟（加权平均，但权重更偏向24小时数据）
	var lat24hSum, lat24hWeight float64
	for _, w := range weights {
		if sp := sitePerfs[w.siteID]; sp != nil && sp.latSamples24h > 0 {
			avgLat := float64(sp.latSumMs24h) / float64(sp.latSamples24h)
			// 24小时数据更新鲜，权重 x1.5
			weight24h := w.weight * 1.5
			lat24hSum += avgLat * weight24h
			lat24hWeight += weight24h
		}
	}
	if lat24hWeight > 0 {
		v := int64(math.Round(lat24hSum / lat24hWeight))
		perf.AvgLatencyMs24h = &v
	}

	// 聚合24小时TPS
	var tps24hSum, tps24hWeight float64
	var bestTps float64
	var bestSite int64
	for _, w := range weights {
		if sp := sitePerfs[w.siteID]; sp != nil && sp.tpsTokens24h > 0 && sp.tpsGenMs24h > 0 {
			tps := float64(sp.tpsTokens24h) / (float64(sp.tpsGenMs24h) / 1000.0)
			weight24h := w.weight * 1.5
			tps24hSum += tps * weight24h
			tps24hWeight += weight24h

			// 找出TPS最佳的站点
			if tps > bestTps {
				bestTps = tps
				bestSite = w.siteID
			}
		}
	}
	if tps24hWeight > 0 {
		v := math.Round((tps24hSum/tps24hWeight)*100) / 100
		perf.AvgTps24h = &v
	}
	if bestSite > 0 {
		perf.BestSite = &bestSite
	}

	return perf
}

type PlazaPricingModel struct {
	ID                     int          `json:"id"`
	ModelName              string       `json:"model_name"`
	Description            string       `json:"description,omitempty"`
	Icon                   string       `json:"icon,omitempty"`
	VendorID               int          `json:"vendor_id,omitempty"`
	VendorName             string       `json:"vendor_name,omitempty"`
	VendorIcon             string       `json:"vendor_icon,omitempty"`
	VendorDescription      string       `json:"vendor_description,omitempty"`
	QuotaType              int          `json:"quota_type"`
	ModelRatio             float64      `json:"model_ratio"`
	CompletionRatio        float64      `json:"completion_ratio"`
	ModelPrice             float64      `json:"model_price,omitempty"`
	CacheRatio             *float64     `json:"cache_ratio,omitempty"`
	EnableGroups           []string     `json:"enable_groups"`
	Tags                   string       `json:"tags,omitempty"`
	SupportedEndpointTypes []string     `json:"supported_endpoint_types"`
	OwnerBy                string       `json:"owner_by,omitempty"`
	SiteOffers             []ModelOffer `json:"site_offers,omitempty"`
	SiteCount              int          `json:"site_count"`
	MinInput               float64      `json:"min_input"`
	MinOutput              float64      `json:"min_output"`
	MinCall                float64      `json:"min_call"`
	Perf                   *ModelPerf   `json:"perf,omitempty"`
}

type PlazaVendor struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Icon        string `json:"icon,omitempty"`
	Description string `json:"description,omitempty"`
}

type PlazaGroupInfo struct {
	Desc  string  `json:"desc"`
	Ratio float64 `json:"ratio"`
}

type PlazaPricing struct {
	Success           bool                      `json:"success"`
	Message           string                    `json:"message,omitempty"`
	Data              []PlazaPricingModel       `json:"data"`
	Vendors           []PlazaVendor             `json:"vendors"`
	GroupRatio        map[string]float64        `json:"group_ratio"`
	UsableGroup       map[string]PlazaGroupInfo `json:"usable_group"`
	SupportedEndpoint map[string]string         `json:"supported_endpoint"`
	AutoGroups        []string                  `json:"auto_groups"`
	ModelOrder        map[string][]string       `json:"model_order,omitempty"`
}

// PlazaPricing aggregates every site offer into the same payload shape used by
// New API's /api/pricing endpoint, so the upstream model square frontend can be
// reused without rewriting its components.
func (m *Manager) PlazaPricing(ctx context.Context) (*PlazaPricing, error) {
	rows, err := m.store.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	re := m.tagRegex()

	type siteModelKey struct {
		siteID   int64
		modelKey string
	}
	modelPerfMap := map[string]*usagePerfAgg{}
	sitePerfMap := map[siteModelKey]*usagePerfAgg{}
	since30d := time.Now().AddDate(0, 0, -30).Unix()

	// 统计全局站点请求数（用于识别用户常用站点）
	totalSiteRequests := map[int64]int64{}
	// 统计每个模型在每个站点的请求数（用于权重计算）
	modelSiteRequestsMap := map[string]map[int64]int64{}

	if perfRows, perfErr := m.store.ModelPerfStats(ctx, since30d); perfErr == nil {
		for _, pr := range perfRows {
			baseName, _ := applyTag(re, pr.Model)
			if baseName == "" {
				baseName = strings.TrimSpace(pr.Model)
			}
			if baseName == "" {
				continue
			}
			mKey := strings.ToLower(baseName)
			mp := modelPerfMap[mKey]
			if mp == nil {
				mp = &usagePerfAgg{activeSites: map[int64]bool{}}
				modelPerfMap[mKey] = mp
			}
			mp.add(pr)

			sKey := siteModelKey{siteID: pr.SiteID, modelKey: mKey}
			sp := sitePerfMap[sKey]
			if sp == nil {
				sp = &usagePerfAgg{}
				sitePerfMap[sKey] = sp
			}
			sp.add(pr)

			// 统计全局请求数
			totalSiteRequests[pr.SiteID] += pr.Requests30d

			// 统计每个模型的站点请求数
			if modelSiteRequestsMap[mKey] == nil {
				modelSiteRequestsMap[mKey] = map[int64]int64{}
			}
			modelSiteRequestsMap[mKey][pr.SiteID] += pr.Requests30d
		}
	}

	type agg struct {
		key         string
		base        string
		tag         string
		rawTags     []string
		description string
		icon        string
		owner       string
		cacheRatio  *float64
		endpoints   []string
		offers      []ModelOffer
	}

	groups := map[string]*agg{}
	for _, row := range rows {
		base, modelTag := applyTag(re, row.ModelName)
		if base == "" {
			continue
		}
		rate := row.CurrencyRate
		if rate <= 0 {
			rate = 1
		}
		groupRatio := row.GroupRatio
		if groupRatio <= 0 {
			groupRatio = 1
		}
		key := strings.ToLower(base)
		offer := ModelOffer{
			SiteID: row.SiteID, SiteName: row.SiteName, SiteAvatar: AvatarURL(row.SiteID, row.SiteAvatar),
			SiteDomain: row.SiteDomain,
			InputCNY:   round4(row.InputPrice * rate), OutputCNY: round4(row.OutputPrice * rate),
			PerCallCNY: round4(row.PerCallPrice * rate),
			InputRaw:   row.InputPrice, OutputRaw: row.OutputPrice, PerCallRaw: row.PerCallPrice,
			CurrencyRate: rate, QuotaType: row.QuotaType, GroupRatio: groupRatio,
			UpdatedAt: row.UpdatedAt,
		}
		if sp := sitePerfMap[siteModelKey{siteID: row.SiteID, modelKey: key}]; sp != nil && (sp.requests30d > 0 || sp.lastUsedAt > 0) {
			offer.Requests30d = sp.requests30d
			offer.LastUsedAt = sp.lastUsedAt
			offer.AvgOutputTokens, offer.AvgLatencyMs, offer.AvgTps, offer.AvgLatencyMs24h, offer.AvgTps24h = sp.derivedValues()
		}

		g := groups[key]
		if g == nil {
			g = &agg{key: key, base: base}
			groups[key] = g
		}
		g.offers = append(g.offers, offer)
		if modelTag != "" && g.tag == "" {
			g.tag = modelTag
		}

		var raw map[string]any
		if row.RawJSON != "" {
			_ = json.Unmarshal([]byte(row.RawJSON), &raw)
		}
		if g.description == "" {
			g.description = rawString(raw, "description")
		}
		if g.icon == "" {
			g.icon = rawString(raw, "icon")
		}
		if g.owner == "" {
			g.owner = rawString(raw, "owner_by")
		}
		if g.cacheRatio == nil {
			g.cacheRatio = rawFloatPtr(raw, "cache_ratio")
		}
		if len(g.rawTags) == 0 {
			g.rawTags = append(g.rawTags, rawStringSliceFromString(rawString(raw, "tags"))...)
			if len(g.rawTags) == 0 {
				g.rawTags = append(g.rawTags, rawStringSlice(raw, "tags")...)
			}
		}
		if len(g.endpoints) == 0 {
			g.endpoints = append(g.endpoints, rawStringSlice(raw, "supported_endpoint_types")...)
		}
	}

	vendors := []PlazaVendor{}
	vendorIndex := map[string]int{}
	out := &PlazaPricing{
		Success:     true,
		Data:        []PlazaPricingModel{},
		Vendors:     vendors,
		GroupRatio:  map[string]float64{},
		UsableGroup: map[string]PlazaGroupInfo{},
		SupportedEndpoint: map[string]string{
			"openai":          "/v1/chat/completions",
			"openai-response": "/v1/responses",
			"anthropic":       "/v1/messages",
			"gemini":          "/v1beta/models/{model}:generateContent",
			"embeddings":      "/v1/embeddings",
		},
		AutoGroups: []string{},
	}

	recommended := make([]PlazaPricingModel, 0, len(groups))
	for _, g := range groups {
		sort.Slice(g.offers, func(i, j int) bool {
			a, b := g.offers[i], g.offers[j]
			av := math.Inf(1)
			bv := math.Inf(1)
			if a.InputCNY > 0 {
				av = a.InputCNY
			}
			if b.InputCNY > 0 {
				bv = b.InputCNY
			}
			if av != bv {
				return av < bv
			}
			ac := math.Inf(1)
			bc := math.Inf(1)
			if a.PerCallCNY > 0 {
				ac = a.PerCallCNY
			}
			if b.PerCallCNY > 0 {
				bc = b.PerCallCNY
			}
			return ac < bc
		})

		var bestToken *ModelOffer
		var bestCall *ModelOffer
		for i := range g.offers {
			o := &g.offers[i]
			if bestToken == nil && o.InputCNY > 0 {
				bestToken = o
			}
			if bestCall == nil && o.PerCallCNY > 0 {
				bestCall = o
			}
		}

		siteNames := make([]string, 0, len(g.offers))
		seenSite := map[int64]bool{}
		for _, o := range g.offers {
			if seenSite[o.SiteID] {
				continue
			}
			seenSite[o.SiteID] = true
			name := o.SiteName
			if name == "" {
				name = o.SiteDomain
			}
			if name == "" {
				name = fmt.Sprintf("站点 %d", o.SiteID)
			}
			siteNames = append(siteNames, name)
			siteGroupRatio := o.GroupRatio
			if siteGroupRatio <= 0 {
				siteGroupRatio = 1
			}
			if _, ok := out.GroupRatio[name]; !ok {
				out.GroupRatio[name] = siteGroupRatio
			}
			if _, ok := out.UsableGroup[name]; !ok {
				out.UsableGroup[name] = PlazaGroupInfo{Desc: o.SiteDomain, Ratio: siteGroupRatio}
			}
		}

		vendorName, vendorIcon := plazaVendor(g.tag, g.owner, g.base)
		vendorID, ok := vendorIndex[vendorName]
		if !ok {
			vendorID = len(out.Vendors) + 1
			vendorIndex[vendorName] = vendorID
			out.Vendors = append(out.Vendors, PlazaVendor{
				ID: vendorID, Name: vendorName, Icon: vendorIcon,
			})
		}

		quotaType := 0
		modelRatio := 0.0
		completion := 1.0
		modelPrice := 0.0
		minInput := 0.0
		minOutput := 0.0
		minCall := 0.0
		if bestToken != nil {
			minInput = bestToken.InputCNY
			minOutput = bestToken.OutputCNY
			modelRatio = bestToken.InputCNY / 2
			if bestToken.InputCNY > 0 && bestToken.OutputCNY > 0 {
				completion = bestToken.OutputCNY / bestToken.InputCNY
			}
		} else if bestCall != nil {
			quotaType = 1
			minCall = bestCall.PerCallCNY
			modelPrice = bestCall.PerCallCNY
		}

		tags := []string{}
		if g.tag != "" {
			tags = append(tags, g.tag)
		}
		for _, t := range g.rawTags {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}
			dup := false
			for _, existing := range tags {
				if strings.EqualFold(existing, t) {
					dup = true
					break
				}
			}
			if !dup {
				tags = append(tags, t)
			}
		}

		desc := strings.TrimSpace(g.description)
		if desc == "" {
			bestSite := ""
			if len(g.offers) > 0 {
				bestSite = g.offers[0].SiteName
				if bestSite == "" {
					bestSite = g.offers[0].SiteDomain
				}
			}
			if bestToken != nil && bestSite != "" {
				desc = fmt.Sprintf("聚合 %d 个中转站的报价，%s 提供最低输入价。", len(siteNames), bestSite)
			} else if bestCall != nil && bestSite != "" {
				desc = fmt.Sprintf("聚合 %d 个中转站的按次报价，最低 ¥%s / 次。", len(siteNames), trimPrice(bestCall.PerCallCNY))
			} else {
				desc = fmt.Sprintf("聚合 %d 个中转站的报价，当前暂无公开价格。", len(siteNames))
			}
		}

		endpoints := g.endpoints
		if len(endpoints) == 0 {
			endpoints = []string{"openai"}
		}

		// 使用聚合算法计算性能指标
		var perf *ModelPerf
		modelSiteReqs := modelSiteRequestsMap[g.key]
		if len(modelSiteReqs) > 0 {
			// 计算站点权重（Top 3）
			weights := computeSiteWeights(totalSiteRequests, modelSiteReqs, 3)

			// 构建站点性能数据映射
			sitePerfsForModel := map[int64]*usagePerfAgg{}
			for _, w := range weights {
				if sp := sitePerfMap[siteModelKey{siteID: w.siteID, modelKey: g.key}]; sp != nil {
					sitePerfsForModel[w.siteID] = sp
				}
			}

			// 聚合性能指标
			perf = aggregatePerf(weights, sitePerfsForModel)
		} else if mp := modelPerfMap[g.key]; mp != nil && (mp.requests30d > 0 || mp.lastUsedAt > 0) {
			// 回退到旧逻辑（无聚合）
			avgOut, lat30d, tps30d, lat24h, tps24h := mp.derivedValues()
			perf = &ModelPerf{
				Requests30d:     mp.requests30d,
				AvgOutputTokens: avgOut,
				ActiveSites:     len(mp.activeSites),
				LastUsedAt:      mp.lastUsedAt,
				AvgLatencyMs:    lat30d,
				AvgTps:          tps30d,
				AvgLatencyMs24h: lat24h,
				AvgTps24h:       tps24h,
			}
		}

		model := PlazaPricingModel{
			ID:                     len(out.Data) + 1,
			ModelName:              g.base,
			Description:            desc,
			Icon:                   g.icon,
			VendorID:               vendorID,
			VendorName:             vendorName,
			VendorIcon:             vendorIcon,
			QuotaType:              quotaType,
			ModelRatio:             modelRatio,
			CompletionRatio:        completion,
			ModelPrice:             modelPrice,
			CacheRatio:             g.cacheRatio,
			EnableGroups:           siteNames,
			Tags:                   strings.Join(tags, ","),
			SupportedEndpointTypes: endpoints,
			OwnerBy:                g.owner,
			SiteOffers:             g.offers,
			SiteCount:              len(siteNames),
			MinInput:               round4(minInput),
			MinOutput:              round4(minOutput),
			MinCall:                round4(minCall),
			Perf:                   perf,
		}
		out.Data = append(out.Data, model)
		recommended = append(recommended, model)
	}

	sort.Slice(out.Data, func(i, j int) bool {
		return strings.ToLower(out.Data[i].ModelName) < strings.ToLower(out.Data[j].ModelName)
	})
	perfRequests := func(m PlazaPricingModel) int64 {
		if m.Perf == nil {
			return 0
		}
		return m.Perf.Requests30d
	}
	perfAvgOutput := func(m PlazaPricingModel) int64 {
		if m.Perf == nil || m.Perf.AvgOutputTokens == nil {
			return 0
		}
		return *m.Perf.AvgOutputTokens
	}
	sort.Slice(recommended, func(i, j int) bool {
		if recommended[i].SiteCount != recommended[j].SiteCount {
			return recommended[i].SiteCount > recommended[j].SiteCount
		}
		if ri, rj := perfRequests(recommended[i]), perfRequests(recommended[j]); ri != rj {
			return ri > rj
		}
		return strings.ToLower(recommended[i].ModelName) < strings.ToLower(recommended[j].ModelName)
	})
	recommendedOrder := make([]string, 0, len(recommended))
	for _, model := range recommended {
		recommendedOrder = append(recommendedOrder, model.ModelName)
	}

	byRequests := append([]PlazaPricingModel(nil), out.Data...)
	sort.Slice(byRequests, func(i, j int) bool {
		if ri, rj := perfRequests(byRequests[i]), perfRequests(byRequests[j]); ri != rj {
			return ri > rj
		}
		if byRequests[i].SiteCount != byRequests[j].SiteCount {
			return byRequests[i].SiteCount > byRequests[j].SiteCount
		}
		return strings.ToLower(byRequests[i].ModelName) < strings.ToLower(byRequests[j].ModelName)
	})
	requestsOrder := make([]string, 0, len(byRequests))
	for _, model := range byRequests {
		requestsOrder = append(requestsOrder, model.ModelName)
	}

	byTokens := append([]PlazaPricingModel(nil), out.Data...)
	sort.Slice(byTokens, func(i, j int) bool {
		if ti, tj := perfAvgOutput(byTokens[i]), perfAvgOutput(byTokens[j]); ti != tj {
			return ti > tj
		}
		if ri, rj := perfRequests(byTokens[i]), perfRequests(byTokens[j]); ri != rj {
			return ri > rj
		}
		return strings.ToLower(byTokens[i].ModelName) < strings.ToLower(byTokens[j].ModelName)
	})
	tokensOrder := make([]string, 0, len(byTokens))
	for _, model := range byTokens {
		tokensOrder = append(tokensOrder, model.ModelName)
	}

	out.ModelOrder = map[string][]string{
		"recommended": recommendedOrder,
		"requests":    requestsOrder,
		"tokens":      tokensOrder,
	}
	if out.Vendors == nil {
		out.Vendors = []PlazaVendor{}
	}
	return out, nil
}

func rawString(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func rawFloatPtr(raw map[string]any, key string) *float64 {
	if raw == nil {
		return nil
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return nil
	}
	switch n := v.(type) {
	case float64:
		return &n
	case int:
		f := float64(n)
		return &f
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return &f
		}
	}
	return nil
}

func rawStringSlice(raw map[string]any, key string) []string {
	if raw == nil {
		return nil
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		if s, ok := v.(string); ok {
			return rawStringSliceFromString(s)
		}
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func rawStringSliceFromString(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

var reOpenAIReasoning = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])o[134](?:[-_.]|$|[^a-z0-9])`)

func plazaVendor(tag, owner, base string) (string, string) {
	name := strings.TrimSpace(tag)
	if name == "" {
		name = strings.TrimSpace(owner)
	}
	text := strings.ToLower(name + " " + owner + " " + base)
	if name == "" {
		switch {
		case strings.Contains(text, "claude") || strings.Contains(text, "anthropic"):
			name = "Claude"
		case strings.Contains(text, "gemini") || strings.Contains(text, "google") || strings.Contains(text, "gemma") || strings.Contains(text, "imagen") || strings.Contains(text, "veo") || strings.Contains(text, "nano-banana"):
			name = "Gemini"
		case strings.Contains(text, "gpt") || strings.Contains(text, "openai") || strings.Contains(text, "chatgpt") || strings.Contains(text, "codex") || strings.Contains(text, "sora") || strings.Contains(text, "dall-e") || strings.Contains(text, "whisper") || strings.Contains(text, "text-embedding") || strings.Contains(text, "tts-") || strings.Contains(text, "omni-moderation") || reOpenAIReasoning.MatchString(text):
			name = "OpenAI"
		case strings.Contains(text, "deepseek"):
			name = "DeepSeek"
		case strings.Contains(text, "qwen") || strings.Contains(text, "qwq") || strings.Contains(text, "qvq") || strings.Contains(text, "通义") || strings.Contains(text, "tongyi") || strings.Contains(text, "dashscope"):
			name = "Qwen"
		case strings.Contains(text, "glm") || strings.Contains(text, "zhipu") || strings.Contains(text, "智谱") || strings.Contains(text, "bigmodel") || strings.Contains(text, "zai-org"):
			name = "Zhipu"
		case strings.Contains(text, "kimi") || strings.Contains(text, "moonshot"):
			name = "Moonshot"
		case strings.Contains(text, "grok") || strings.Contains(text, "xai") || strings.Contains(text, "x-ai"):
			name = "XAI"
		case strings.Contains(text, "llama") || strings.Contains(text, "meta"):
			name = "Meta"
		case strings.Contains(text, "mistral") || strings.Contains(text, "mixtral") || strings.Contains(text, "codestral") || strings.Contains(text, "ministral") || strings.Contains(text, "pixtral") || strings.Contains(text, "magistral"):
			name = "Mistral"
		case strings.Contains(text, "doubao") || strings.Contains(text, "豆包") || strings.Contains(text, "volc") || strings.Contains(text, "seedance") || strings.Contains(text, "seedream"):
			name = "Doubao"
		case strings.Contains(text, "minimax") || strings.Contains(text, "abab") || strings.Contains(text, "hailuo"):
			name = "MiniMax"
		case strings.Contains(text, "ernie") || strings.Contains(text, "wenxin") || strings.Contains(text, "baidu") || strings.Contains(text, "qianfan") || strings.Contains(text, "百度") || strings.Contains(text, "文心"):
			name = "Baidu"
		case strings.Contains(text, "hunyuan") || strings.Contains(text, "tencent") || strings.Contains(text, "混元") || strings.Contains(text, "腾讯"):
			name = "Hunyuan"
		case strings.Contains(text, "stepfun") || strings.Contains(text, "step-"):
			name = "StepFun"
		case strings.Contains(text, "yi-") || strings.Contains(text, "01-ai") || strings.Contains(text, "01ai"):
			name = "Yi"
		case strings.Contains(text, "cohere") || strings.Contains(text, "command-"):
			name = "Cohere"
		case strings.Contains(text, "perplexity") || strings.Contains(text, "sonar"):
			name = "Perplexity"
		case strings.Contains(text, "nvidia") || strings.Contains(text, "nemotron"):
			name = "Nvidia"
		case strings.Contains(text, "flux") || strings.Contains(text, "midjourney") || strings.Contains(text, "suno") || strings.Contains(text, "kling") || strings.Contains(text, "stability") || strings.Contains(text, "sdxl"):
			name = "AIGC"
		default:
			name = "其他"
		}
	}
	icon := plazaVendorIcon(name)
	if icon == "" {
		icon = plazaVendorIcon(owner)
	}
	if icon == "" {
		icon = plazaVendorIcon(base)
	}
	return name, icon
}

func plazaVendorIcon(name string) string {
	l := strings.ToLower(strings.TrimSpace(name))
	if l == "" {
		return ""
	}
	switch {
	case strings.Contains(l, "claude") || strings.Contains(l, "anthropic"):
		return "Claude"
	case strings.Contains(l, "openai") || strings.Contains(l, "gpt") || strings.Contains(l, "chatgpt") || strings.Contains(l, "codex") || strings.Contains(l, "sora") || strings.Contains(l, "dall-e") || strings.Contains(l, "whisper") || strings.Contains(l, "text-embedding") || strings.Contains(l, "tts-") || strings.Contains(l, "omni-moderation") || reOpenAIReasoning.MatchString(l):
		return "OpenAI"
	case strings.Contains(l, "gemini") || strings.Contains(l, "google") || strings.Contains(l, "gemma") || strings.Contains(l, "imagen") || strings.Contains(l, "veo") || strings.Contains(l, "nano-banana"):
		return "Gemini"
	case strings.Contains(l, "deepseek"):
		return "DeepSeek"
	case strings.Contains(l, "qwen") || strings.Contains(l, "qwq") || strings.Contains(l, "qvq") || strings.Contains(l, "通义") || strings.Contains(l, "tongyi") || strings.Contains(l, "alibaba") || strings.Contains(l, "dashscope"):
		return "Qwen"
	case strings.Contains(l, "glm") || strings.Contains(l, "zhipu") || strings.Contains(l, "智谱") || strings.Contains(l, "chatglm") || strings.Contains(l, "bigmodel") || strings.Contains(l, "zai-org"):
		return "Zhipu"
	case strings.Contains(l, "kimi") || strings.Contains(l, "moonshot"):
		return "Moonshot"
	case strings.Contains(l, "grok") || strings.Contains(l, "xai") || strings.Contains(l, "x-ai"):
		return "XAI"
	case strings.Contains(l, "meta") || strings.Contains(l, "llama"):
		return "Meta"
	case strings.Contains(l, "mistral") || strings.Contains(l, "mixtral") || strings.Contains(l, "codestral") || strings.Contains(l, "ministral") || strings.Contains(l, "pixtral") || strings.Contains(l, "magistral"):
		return "Mistral"
	case strings.Contains(l, "doubao") || strings.Contains(l, "豆包") || strings.Contains(l, "volc") || strings.Contains(l, "seedance") || strings.Contains(l, "seedream"):
		return "Doubao"
	case strings.Contains(l, "minimax") || strings.Contains(l, "abab") || strings.Contains(l, "hailuo"):
		return "MiniMax"
	case strings.Contains(l, "baidu") || strings.Contains(l, "ernie") || strings.Contains(l, "wenxin") || strings.Contains(l, "qianfan") || strings.Contains(l, "百度") || strings.Contains(l, "文心"):
		return "Baidu"
	case strings.Contains(l, "hunyuan") || strings.Contains(l, "tencent") || strings.Contains(l, "混元") || strings.Contains(l, "腾讯"):
		return "Hunyuan"
	case strings.Contains(l, "stepfun") || strings.Contains(l, "step-"):
		return "StepFun"
	case l == "yi" || strings.Contains(l, "yi-") || strings.Contains(l, "01-ai") || strings.Contains(l, "01ai"):
		return "Yi"
	case strings.Contains(l, "cohere") || strings.Contains(l, "command-"):
		return "Cohere"
	case strings.Contains(l, "perplexity") || strings.Contains(l, "sonar"):
		return "Perplexity"
	case strings.Contains(l, "nvidia") || strings.Contains(l, "nemotron"):
		return "Nvidia"
	case strings.Contains(l, "groq"):
		return "Groq"
	case strings.Contains(l, "azure"):
		return "Azure"
	case strings.Contains(l, "spark") || strings.Contains(l, "iflytek") || strings.Contains(l, "xunfei") || strings.Contains(l, "星火"):
		return "Spark"
	case strings.Contains(l, "suno"):
		return "Suno"
	case strings.Contains(l, "kling") || strings.Contains(l, "可灵"):
		return "Kling"
	case strings.Contains(l, "flux") || strings.Contains(l, "bfl"):
		return "Flux"
	case strings.Contains(l, "midjourney"):
		return "Midjourney"
	case strings.Contains(l, "stability") || strings.Contains(l, "sdxl"):
		return "Stability"
	}
	return ""
}

func trimPrice(v float64) string {
	s := fmt.Sprintf("%.6f", v)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}

func (m *Manager) tagRegex() *regexp.Regexp {
	re, err := regexp.Compile(m.Settings().ModelTagRegex)
	if err != nil {
		return nil
	}
	return re
}

func applyTag(re *regexp.Regexp, name string) (string, string) {
	if re == nil {
		return name, ""
	}
	match := re.FindStringSubmatch(name)
	if len(match) >= 3 {
		return strings.TrimSpace(match[2]), strings.TrimSpace(match[1])
	}
	return name, ""
}

func appendUnique(list []string, value string) []string {
	for _, v := range list {
		if v == value {
			return list
		}
	}
	return append(list, value)
}

func minPositive(offers []ModelOffer, get func(ModelOffer) float64) float64 {
	min := 0.0
	for _, o := range offers {
		v := get(o)
		if v <= 0 {
			continue
		}
		if min == 0 || v < min {
			min = v
		}
	}
	return min
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func (m *Manager) Logs(ctx context.Context, filter model.LogFilter) ([]model.LogEntry, int, error) {
	return m.store.Logs(ctx, filter)
}
