package model

import "time"

type Site struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	Remark         string  `json:"remark"`
	Avatar         string  `json:"avatar"`
	BaseURL        string  `json:"base_url"`
	Domain         string  `json:"domain"`
	Adapter        string  `json:"adapter"`
	Account        string  `json:"account"`
	PasswordEnc    []byte  `json:"-"`
	CurrencyRate   float64 `json:"currency_rate"`
	QuotaPerUnit   float64 `json:"quota_per_unit"`
	SessionEnc     []byte  `json:"-"`
	AccessToken    []byte  `json:"-"`
	TokenType      string  `json:"token_type"`
	UseProxy       bool    `json:"use_proxy"`
	Status         string  `json:"status"`
	LastError      string  `json:"last_error"`
	CheckinEnabled bool    `json:"checkin_enabled"`
	CheckedInToday bool    `json:"checked_in_today"`
	LastCheckinDay string  `json:"last_checkin_date"`
	LastLoginAt    string  `json:"last_login_at"`
	LastSyncAt     string  `json:"last_sync_at"`
	LastLogTS      int64   `json:"last_log_ts"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	MetaJSON       string  `json:"-"`
}

type Snapshot struct {
	ID             int64   `json:"id"`
	SiteID         int64   `json:"site_id"`
	TS             string  `json:"ts"`
	Balance        float64 `json:"balance"`
	BalanceCNY     float64 `json:"balance_cny"`
	Quota          float64 `json:"quota"`
	UsedQuota      float64 `json:"used_quota"`
	TodayUsed      float64 `json:"today_used"`
	TodayUsedCNY   float64 `json:"today_used_cny"`
	WeekUsed       float64 `json:"week_used"`
	WeekUsedCNY    float64 `json:"week_used_cny"`
	TotalUsed      float64 `json:"total_used"`
	TotalUsedCNY   float64 `json:"total_used_cny"`
	RequestCount   int64   `json:"request_count"`
	CheckinEnabled bool    `json:"checkin_enabled"`
	CheckedInToday bool    `json:"checked_in_today"`
	RawJSON        string  `json:"-"`
}

type UsageRecord struct {
	SiteID           int64
	ExtID            string
	TS               int64
	Day              string
	Model            string
	Quota            float64
	Cost             float64 // CNY
	PromptTokens     int64
	CompletionTokens int64
	TokenName        string
	RequestID        string
	RawJSON          string
}

type ModelPrice struct {
	SiteID          int64   `json:"site_id"`
	ModelName       string  `json:"model_name"`
	BaseName        string  `json:"base_name"`
	Tag             string  `json:"tag"`
	QuotaType       int     `json:"quota_type"`
	InputPrice      float64 `json:"input_price"`  // site currency / 1M tokens
	OutputPrice     float64 `json:"output_price"` // site currency / 1M tokens
	PerCallPrice    float64 `json:"per_call_price"`
	Ratio           float64 `json:"ratio"`
	CompletionRatio float64 `json:"completion_ratio"`
	GroupRatio      float64 `json:"group_ratio"`
	RawJSON         string  `json:"-"`
	UpdatedAt       string  `json:"updated_at"`
}

type DailyTotal struct {
	Day              string  `json:"day"`
	Cost             float64 `json:"cost"`
	Requests         int64   `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
}

type SiteDaily struct {
	SiteID           int64   `json:"site_id"`
	Day              string  `json:"day"`
	Cost             float64 `json:"cost"`
	Requests         int64   `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
}

type ModelUsage struct {
	Model    string  `json:"model"`
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
}

type SiteUsage struct {
	SiteID   int64   `json:"site_id"`
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
}

type LogFilter struct {
	SiteID int64
	Model  string
	From   string
	To     string
	Page   int
	Size   int
}

type LogEntry struct {
	ID               int64   `json:"id"`
	SiteID           int64   `json:"site_id"`
	SiteName         string  `json:"site_name"`
	SiteAvatar       string  `json:"site_avatar"`
	TS               int64   `json:"ts"`
	Day              string  `json:"day"`
	Model            string  `json:"model"`
	Cost             float64 `json:"cost"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	TokenName        string  `json:"token_name"`
	RequestID        string  `json:"request_id"`
}

type Settings struct {
	NotificationSettings

	CFImpersonate              string   `json:"cf_impersonate"`
	Proxy                      string   `json:"proxy"`
	ProxySubscription          string   `json:"proxy_subscription"`
	ProxyNodes                 string   `json:"proxy_nodes"`
	ProxySubContent            string   `json:"proxy_sub_content"`
	ProxySubFetchedAt          string   `json:"proxy_sub_fetched_at"`
	ProxySubError              string   `json:"proxy_sub_error"`
	ProxySubNodeCount          int      `json:"proxy_sub_node_count"`
	ProxyPool                  []string `json:"-"`
	FlareSolverrURL            string   `json:"flaresolverr_url"`
	CaptchaProvider            string   `json:"captcha_provider"`
	CaptchaBaseURL             string   `json:"captcha_base_url"`
	CaptchaAPIKey              string   `json:"-"`
	CaptchaAPIKeyEnc           string   `json:"captcha_api_key_enc,omitempty"`
	CaptchaAPIKeyConfigured    bool     `json:"captcha_api_key_configured"`
	CaptchaTimeout             int      `json:"captcha_timeout"`
	RequestTimeout             int      `json:"request_timeout"`
	VerifyTLS                  bool     `json:"verify_tls"`
	SyncConcurrency            int      `json:"sync_concurrency"`
	AutoCheckin                bool     `json:"auto_checkin"`
	PasswordChangeEnabled      bool     `json:"password_change_enabled"`
	ModelTagRegex              string   `json:"model_tag_regex"`
	ProfileThreshold           float64  `json:"profile_threshold"`
	ProfileWarningThreshold    float64  `json:"profile_warning_threshold"`
	ProfileMinSamples          int      `json:"profile_min_samples"`
	ProfileBaselineDays        int      `json:"profile_baseline_days"`
	ProfileTrendWindowDays     int      `json:"profile_trend_window_days"`
	LogBackfillDays            int      `json:"log_backfill_days"`
	LogPageSize                int      `json:"log_page_size"`
	MaxPagesPerSync            int      `json:"max_pages_per_sync"`
	SyncIntervalMinutes        int      `json:"sync_interval_minutes"`
	ModelSquareIntervalMinutes int      `json:"model_square_interval_minutes"`
	ModelSyncHour              int      `json:"model_sync_hour"`
	TelemetryEnabled           bool     `json:"telemetry_enabled"`
	TelemetryEndpoint          string   `json:"telemetry_endpoint"`
}

const DefaultProfileThreshold = 2.0

// DefaultQuotaPerUnit is the NewAPI quota conversion used when no site override exists.
const DefaultQuotaPerUnit = 500000

func DefaultSettings() Settings {
	return Settings{
		NotificationSettings:       DefaultNotificationSettings(),
		CFImpersonate:              "chrome_131",
		CaptchaTimeout:             120,
		RequestTimeout:             30,
		VerifyTLS:                  true,
		SyncConcurrency:            4,
		AutoCheckin:                false,
		PasswordChangeEnabled:      false,
		ModelTagRegex:              `^\s*\[([^\]]+)\]\s*(.+?)\s*$`,
		ProfileThreshold:           DefaultProfileThreshold,
		ProfileWarningThreshold:    1.3,
		ProfileMinSamples:          3,
		ProfileBaselineDays:        7,
		ProfileTrendWindowDays:     3,
		LogBackfillDays:            30,
		LogPageSize:                100,
		MaxPagesPerSync:            5,
		SyncIntervalMinutes:        5,
		ModelSquareIntervalMinutes: 5,
		ModelSyncHour:              1,
		TelemetryEnabled:           true,
	}
}

func (s Settings) ModelSquareInterval() int {
	if s.ModelSquareIntervalMinutes < 1 {
		return 5
	}
	if s.ModelSquareIntervalMinutes > 1440 {
		return 1440
	}
	return s.ModelSquareIntervalMinutes
}

type SyncRun struct {
	ID         int64  `json:"id"`
	SiteID     *int64 `json:"site_id"`
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type ProfileEvent struct {
	Day      string  `json:"day"`
	Actual   float64 `json:"actual"`
	Expected float64 `json:"expected"`
	Ratio    float64 `json:"ratio"`
	Weekend  bool    `json:"weekend"`
	Accepted bool    `json:"accepted"`
	Level    string  `json:"level"`
	Category string  `json:"category"`
}

type ProfileState struct {
	Version            int            `json:"version"`
	BaselineStart      string         `json:"baseline_start"`
	BaselineEnd        string         `json:"baseline_end"`
	BaselineWeekday    float64        `json:"baseline_weekday"`
	BaselineWeekend    float64        `json:"baseline_weekend"`
	BaselineStdDev     float64        `json:"baseline_std_dev"`
	BaselineVolatile   bool           `json:"baseline_volatile"`
	WeekdayAvg         float64        `json:"weekday_avg"`
	WeekendAvg         float64        `json:"weekend_avg"`
	WeekdaySamples     int            `json:"weekday_samples"`
	WeekendSamples     int            `json:"weekend_samples"`
	WarmingUp          bool           `json:"warming_up"`
	AcceptedDays       int            `json:"accepted_days"`
	RejectedDays       int            `json:"rejected_days"`
	WarningDays        int            `json:"warning_days"`
	UpdatedAt          string         `json:"updated_at"`
	Events             []ProfileEvent `json:"events"`
	Recent7Actual      float64        `json:"recent_7_actual"`
	Recent7Expected    float64        `json:"recent_7_expected"`
	Threshold          float64        `json:"threshold"`
	WarningThreshold   float64        `json:"warning_threshold"`
	TrendDetected      bool           `json:"trend_detected"`
	TrendDirection     string         `json:"trend_direction"`
	ConsecutiveTrendUp int            `json:"consecutive_trend_up"`
	ConsecutiveTrendDn int            `json:"consecutive_trend_dn"`
}

func LocalDay(t time.Time) string {
	return t.Local().Format("2006-01-02")
}

func DayStart(day string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		return time.Now()
	}
	return t
}

func DayEnd(day string) time.Time {
	return DayStart(day).Add(24*time.Hour - time.Second)
}

type LogSlice struct {
	StartTS        int64 `json:"start_ts"`
	EndTS          int64 `json:"end_ts"`
	NextPage       int   `json:"next_page"`
	Partial        bool  `json:"partial,omitempty"`
	ForceZeroSince bool  `json:"force_zero_since,omitempty"`
}

type LogCursor struct {
	SiteID         int64      `json:"site_id"`
	WatermarkTS    int64      `json:"watermark_ts"`
	HeadTS         int64      `json:"head_ts"`
	BackfillDone   bool       `json:"backfill_done"`
	PendingSlices  []LogSlice `json:"pending_slices"`
	CooldownUntil  int64      `json:"cooldown_until"`
	Consecutive429 int        `json:"consecutive_429"`
	LastError      string     `json:"last_error"`
	UpdatedAt      string     `json:"updated_at"`
}
