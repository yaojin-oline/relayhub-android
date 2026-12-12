package store

import "relayhub/internal/model"

type NotifyDelivery struct {
	ID                        int64
	Notification              model.Notification
	Channel, Address, GroupID string
	Attempts                  int
	ReplyID                   string
	ReplySeq                  int
}

type ModelRow struct {
	model.ModelPrice
	SiteName     string  `json:"site_name"`
	SiteAvatar   string  `json:"site_avatar"`
	SiteDomain   string  `json:"site_domain"`
	CurrencyRate float64 `json:"currency_rate"`
}

type ModelPerfRow struct {
	SiteID               int64
	SiteAdapter          string
	Model                string
	Requests30d          int64
	CompletionTokens30d  int64
	CompletionSamples30d int64
	LastUsedAt           int64
	LatencySumMs30d      int64
	LatencySamples30d    int64
	TpsOutputTokens30d   int64
	TpsGenMs30d          int64
	LatencySumMs24h      int64
	LatencySamples24h    int64
	TpsOutputTokens24h   int64
	TpsGenMs24h          int64
}

type ModelHourlyPerfRow struct {
	SiteID          int64
	SiteAdapter     string
	Model           string
	BucketTS        int64
	Requests        int64
	LatencySumMs    int64
	LatencySamples  int64
	TtftSumMs       int64
	TtftSamples     int64
	TpsOutputTokens int64
	TpsGenMs        int64
}
