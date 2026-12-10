package model

import "testing"

func TestNotificationDefaultsAndRedaction(t *testing.T) {
	s := DefaultSettings()
	if s.NotifyEnabled || s.SMTPEnabled || s.QQBotEnabled {
		t.Fatal("notifications must default off")
	}
	if s.SMTPPort != 587 || s.SMTPTLSMode != "starttls" || s.NotifyMinLevel != "warning" {
		t.Fatalf("unexpected defaults: %+v", s.NotificationSettings)
	}
	s.SMTPPassword = "secret"
	s.SMTPPasswordEnc = "cipher"
	s.QQBotSecret = "bot-secret"
	s.QQBotSecretEnc = "cipher2"
	s.RedactNotificationSecrets()
	if s.SMTPPassword != "***" || s.QQBotSecret != "***" || s.SMTPPasswordEnc != "" || s.QQBotSecretEnc != "" {
		t.Fatalf("secrets were not redacted: %+v", s.NotificationSettings)
	}
}
