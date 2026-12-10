package model

import "strings"

// NotificationSettings is embedded in Settings to keep the existing flat JSON API.
type NotificationSettings struct {
	NotifyEnabled       bool   `json:"notify_enabled"`
	SMTPEnabled         bool   `json:"smtp_enabled"`
	SMTPHost            string `json:"smtp_host"`
	SMTPPort            int    `json:"smtp_port"`
	SMTPUsername        string `json:"smtp_username"`
	SMTPPassword        string `json:"smtp_password"`
	SMTPPasswordEnc     string `json:"smtp_password_enc,omitempty"`
	ClearSMTPPassword   bool   `json:"clear_smtp_password,omitempty"`
	SMTPFrom            string `json:"smtp_from"`
	SMTPTLSMode         string `json:"smtp_tls_mode"`
	SMTPTimeoutSeconds  int    `json:"smtp_timeout_seconds"`
	QQBotEnabled        bool   `json:"qq_bot_enabled"`
	QQBotAppID          string `json:"qq_bot_appid"`
	QQBotSecret         string `json:"qq_bot_secret"`
	QQBotSecretEnc      string `json:"qq_bot_secret_enc,omitempty"`
	ClearQQBotSecret    bool   `json:"clear_qq_bot_secret,omitempty"`
	QQBotWSURL          string `json:"qq_bot_ws_url"`
	QQBotSandbox        bool   `json:"qq_bot_sandbox"`
	QQBotTimeoutSeconds int    `json:"qq_bot_timeout_seconds"`
	NotifyMinLevel      string `json:"notify_min_level"`
	NotifyDedupeMinutes int    `json:"notify_dedupe_minutes"`
	NotifyDailyLimit    int    `json:"notify_daily_limit"`
	NotifyRetryCount    int    `json:"notify_retry_count"`
}

func DefaultNotificationSettings() NotificationSettings {
	return NotificationSettings{SMTPPort: 587, SMTPTLSMode: "starttls", SMTPTimeoutSeconds: 15, QQBotTimeoutSeconds: 15, NotifyMinLevel: "warning", NotifyDedupeMinutes: 1440, NotifyDailyLimit: 10, NotifyRetryCount: 3}
}

func (s *Settings) NormalizeNotifications() {
	d := DefaultNotificationSettings()
	s.SMTPHost = strings.TrimSpace(s.SMTPHost)
	s.SMTPFrom = strings.TrimSpace(s.SMTPFrom)
	s.QQBotAppID = strings.TrimSpace(s.QQBotAppID)
	s.QQBotWSURL = strings.TrimSpace(s.QQBotWSURL)
	if s.SMTPPort < 1 || s.SMTPPort > 65535 {
		s.SMTPPort = d.SMTPPort
	}
	s.SMTPTLSMode = strings.ToLower(strings.TrimSpace(s.SMTPTLSMode))
	switch s.SMTPTLSMode {
	case "tls", "starttls", "plain":
	default:
		s.SMTPTLSMode = d.SMTPTLSMode
	}
	if s.SMTPTimeoutSeconds < 1 || s.SMTPTimeoutSeconds > 120 {
		s.SMTPTimeoutSeconds = d.SMTPTimeoutSeconds
	}
	if s.QQBotTimeoutSeconds < 1 || s.QQBotTimeoutSeconds > 120 {
		s.QQBotTimeoutSeconds = d.QQBotTimeoutSeconds
	}
	if s.NotifyMinLevel != "warning" && s.NotifyMinLevel != "critical" {
		s.NotifyMinLevel = d.NotifyMinLevel
	}
	if s.NotifyDedupeMinutes < 1 || s.NotifyDedupeMinutes > 10080 {
		s.NotifyDedupeMinutes = d.NotifyDedupeMinutes
	}
	if s.NotifyDailyLimit < 1 || s.NotifyDailyLimit > 1000 {
		s.NotifyDailyLimit = d.NotifyDailyLimit
	}
	if s.NotifyRetryCount < 0 || s.NotifyRetryCount > 10 {
		s.NotifyRetryCount = d.NotifyRetryCount
	}
}

func (s *Settings) RedactNotificationSecrets() {
	if s.SMTPPassword != "" || s.SMTPPasswordEnc != "" {
		s.SMTPPassword = "***"
	}
	if s.QQBotSecret != "" || s.QQBotSecretEnc != "" {
		s.QQBotSecret = "***"
	}
	s.SMTPPasswordEnc = ""
	s.QQBotSecretEnc = ""
	s.ClearSMTPPassword = false
	s.ClearQQBotSecret = false
}

type NotifyBinding struct {
	UserID     int64  `json:"user_id"`
	Channel    string `json:"channel"`
	Address    string `json:"address"`
	VerifiedAt *int64 `json:"verified_at"`
	CreatedAt  int64  `json:"created_at"`
}

type Notification struct {
	ID     int64        `json:"id"`
	UserID int64        `json:"user_id"`
	SiteID int64        `json:"site_id"`
	Event  ProfileEvent `json:"event"`
}
