package sqlite

import "context"

import (
	"encoding/json"
	"math"
	"relayhub/internal/model"
	"relayhub/internal/store"
	"strings"
	"time"
)

func (s *Store) ReplaceModels(ctx context.Context, siteID int64, models []model.ModelPrice) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	tx, err := s.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM models WHERE site_id=?`, siteID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO models(site_id,model_name,base_name,tag,quota_type,
		input_price,output_price,per_call_price,ratio,completion_ratio,group_ratio,raw_json,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := NowISO()
	for _, m := range models {
		if m.ModelName == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, siteID, m.ModelName, m.BaseName, m.Tag, m.QuotaType,
			m.InputPrice, m.OutputPrice, m.PerCallPrice, m.Ratio, m.CompletionRatio,
			m.GroupRatio, m.RawJSON, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) CountModels(ctx context.Context) (int, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	var n int
	err := s.executor().QueryRowContext(ctx, `SELECT COUNT(*) FROM models`).Scan(&n)
	return n, err
}

func (s *Store) HasSiteModels(ctx context.Context, siteID int64) (bool, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	var exists int
	err := s.executor().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM models WHERE site_id=?)`, siteID).Scan(&exists)
	return exists != 0, err
}

type ModelRow = store.ModelRow

func (s *Store) ListModels(ctx context.Context) ([]ModelRow, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT m.site_id,m.model_name,m.base_name,m.tag,m.quota_type,
		m.input_price,m.output_price,m.per_call_price,m.ratio,m.completion_ratio,
		m.group_ratio,m.raw_json,m.updated_at,s.name,s.avatar,s.domain,s.currency_rate
		FROM models m JOIN sites s ON s.id=m.site_id
		WHERE s.status <> 'disabled' ORDER BY m.model_name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelRow
	for rows.Next() {
		var r ModelRow
		if err := rows.Scan(&r.SiteID, &r.ModelName, &r.BaseName, &r.Tag, &r.QuotaType,
			&r.InputPrice, &r.OutputPrice, &r.PerCallPrice, &r.Ratio, &r.CompletionRatio,
			&r.GroupRatio, &r.RawJSON, &r.UpdatedAt, &r.SiteName, &r.SiteAvatar,
			&r.SiteDomain, &r.CurrencyRate); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type ModelPerfRow = store.ModelPerfRow

type ModelHourlyPerfRow = store.ModelHourlyPerfRow

type usageTiming struct {
	LatencyMs int64
	TtftMs    int64
}

func jsonFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

func parseUsageTiming(adapter, rawJSON string) usageTiming {
	if rawJSON == "" || rawJSON == "{}" {
		return usageTiming{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &m); err != nil {
		return usageTiming{}
	}
	var out usageTiming
	if strings.EqualFold(strings.TrimSpace(adapter), "sub2api") {
		if d := jsonFloat(m["duration_ms"]); d > 0 {
			out.LatencyMs = int64(math.Round(d))
		}
		if ft := jsonFloat(m["first_token_ms"]); ft > 0 {
			out.TtftMs = int64(math.Round(ft))
		}
		return out
	}
	// NewAPI / OneAPI: use_time is in seconds; other.frt (when > 0) is TTFT in ms.
	if ut := jsonFloat(m["use_time"]); ut > 0 {
		out.LatencyMs = int64(math.Round(ut * 1000))
	} else if d := jsonFloat(m["duration_ms"]); d > 0 {
		out.LatencyMs = int64(math.Round(d))
	}
	if otherRaw, ok := m["other"]; ok && otherRaw != nil {
		var otherMap map[string]any
		switch v := otherRaw.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				_ = json.Unmarshal([]byte(v), &otherMap)
			}
		case map[string]any:
			otherMap = v
		}
		if frt := jsonFloat(otherMap["frt"]); frt > 0 {
			out.TtftMs = int64(math.Round(frt))
		}
	}
	return out
}

func (s *Store) ModelPerfStats(ctx context.Context, sinceTS int64) ([]ModelPerfRow, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	since24h := time.Now().Add(-24 * time.Hour).Unix()
	if sinceTS > since24h {
		since24h = sinceTS
	}
	rows, err := s.executor().QueryContext(ctx, `SELECT u.site_id, s.adapter, u.model, u.ts, u.completion_tokens,
		CASE WHEN u.ts >= ? THEN u.raw_json ELSE '' END
		FROM usage_records u
		JOIN sites s ON s.id = u.site_id
		WHERE s.status <> 'disabled' AND u.model <> ''`, sinceTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rowKey struct {
		siteID int64
		model  string
	}
	agg := map[rowKey]*ModelPerfRow{}
	order := make([]rowKey, 0)
	for rows.Next() {
		var siteID, ts, compTokens int64
		var adapter, modelName, rawJSON string
		if err := rows.Scan(&siteID, &adapter, &modelName, &ts, &compTokens, &rawJSON); err != nil {
			return nil, err
		}
		k := rowKey{siteID: siteID, model: modelName}
		r := agg[k]
		if r == nil {
			r = &ModelPerfRow{SiteID: siteID, SiteAdapter: adapter, Model: modelName}
			agg[k] = r
			order = append(order, k)
		}
		if ts > r.LastUsedAt {
			r.LastUsedAt = ts
		}
		if ts < sinceTS {
			continue
		}
		r.Requests30d++
		if compTokens > 0 {
			r.CompletionTokens30d += compTokens
			r.CompletionSamples30d++
		}
		timing := parseUsageTiming(adapter, rawJSON)
		if timing.LatencyMs > 0 {
			r.LatencySumMs30d += timing.LatencyMs
			r.LatencySamples30d++
			genMs := timing.LatencyMs
			if timing.TtftMs > 0 && timing.TtftMs < timing.LatencyMs {
				genMs = timing.LatencyMs - timing.TtftMs
			}
			if compTokens > 0 && genMs > 0 {
				r.TpsOutputTokens30d += compTokens
				r.TpsGenMs30d += genMs
			}
			if ts >= since24h {
				r.LatencySumMs24h += timing.LatencyMs
				r.LatencySamples24h++
				if compTokens > 0 && genMs > 0 {
					r.TpsOutputTokens24h += compTokens
					r.TpsGenMs24h += genMs
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ModelPerfRow, 0, len(order))
	for _, k := range order {
		out = append(out, *agg[k])
	}
	return out, nil
}

func (s *Store) ModelUsageHourlyStats(ctx context.Context, sinceTS int64) ([]ModelHourlyPerfRow, error) {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	rows, err := s.executor().QueryContext(ctx, `SELECT u.site_id, s.adapter, u.model, u.ts, u.completion_tokens, u.raw_json
		FROM usage_records u
		JOIN sites s ON s.id = u.site_id
		WHERE s.status <> 'disabled' AND u.model <> '' AND u.ts >= ?`, sinceTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rowKey struct {
		siteID   int64
		model    string
		bucketTS int64
	}
	agg := map[rowKey]*ModelHourlyPerfRow{}
	order := make([]rowKey, 0)
	for rows.Next() {
		var siteID, ts, compTokens int64
		var adapter, modelName, rawJSON string
		if err := rows.Scan(&siteID, &adapter, &modelName, &ts, &compTokens, &rawJSON); err != nil {
			return nil, err
		}
		bucketTS := ts - (ts % 3600)
		k := rowKey{siteID: siteID, model: modelName, bucketTS: bucketTS}
		r := agg[k]
		if r == nil {
			r = &ModelHourlyPerfRow{
				SiteID:      siteID,
				SiteAdapter: adapter,
				Model:       modelName,
				BucketTS:    bucketTS,
			}
			agg[k] = r
			order = append(order, k)
		}
		r.Requests++
		timing := parseUsageTiming(adapter, rawJSON)
		if timing.LatencyMs > 0 {
			r.LatencySumMs += timing.LatencyMs
			r.LatencySamples++
			if timing.TtftMs > 0 {
				r.TtftSumMs += timing.TtftMs
				r.TtftSamples++
			}
			genMs := timing.LatencyMs
			if timing.TtftMs > 0 && timing.TtftMs < timing.LatencyMs {
				genMs = timing.LatencyMs - timing.TtftMs
			}
			if compTokens > 0 && genMs > 0 {
				r.TpsOutputTokens += compTokens
				r.TpsGenMs += genMs
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ModelHourlyPerfRow, 0, len(order))
	for _, k := range order {
		out = append(out, *agg[k])
	}
	return out, nil
}
