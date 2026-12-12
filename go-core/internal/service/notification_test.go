package service

import (
	"context"
	_ "relayhub/internal/store/sqlite"
	"strings"
	"testing"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/store"
)

func TestNotificationBackoff(t *testing.T) {
	if notificationBackoff(1) != 5*time.Second || notificationBackoff(2) != 10*time.Second || notificationBackoff(20) > 30*time.Minute {
		t.Fatal("unexpected backoff")
	}
}
func TestBuildNotificationMailNoNetwork(t *testing.T) {
	raw, err := buildNotificationMail("RelayHub <from@example.com>", "to@example.com", NotifyMessage{Subject: "[RelayHub] warning", Text: "hello"}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "Content-Type: text/plain") || !strings.Contains(s, "aGVsbG8=") {
		t.Fatalf("bad mail: %s", s)
	}
}
func TestNotificationReserveDedupLimitAndUnbound(t *testing.T) {
	st, err := store.Open(context.Background(), store.Options{Path: t.TempDir() + "/n.db"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	cfg := model.DefaultSettings()
	cfg.NotifyDailyLimit = 1
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)
	ev := model.Notification{UserID: 1, Event: model.ProfileEvent{Day: "2026-12-09", Level: "warning", Category: "spike"}}
	reason, err := st.ReserveNotification(context.Background(), ev, cfg, now)
	if err != nil || reason != "unbound" {
		t.Fatalf("want unbound, got %q %v", reason, err)
	}
	if _, err = st.ReserveNotification(context.Background(), ev, cfg, now); err != nil {
		t.Fatal(err)
	}
}
func TestNotificationBindingCode(t *testing.T) {
	st, err := store.Open(context.Background(), store.Options{Path: t.TempDir() + "/b.db"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	now := time.Now()
	if err = st.CreateNotifyChallenge(context.Background(), "x", 1, "qq", "open", "CODE", now); err != nil {
		t.Fatal(err)
	}
	if _, err = st.VerifyNotifyCode(context.Background(), "qq", "", "bad", "open", "", "open", 1, now); err == nil {
		t.Fatal("wrong code accepted")
	}
	if _, err = st.VerifyNotifyCode(context.Background(), "qq", "", "CODE", "open", "", "open", 1, now); err != nil {
		t.Fatal(err)
	}
	if _, err = st.VerifyNotifyCode(context.Background(), "qq", "", "CODE", "open", "", "open", 1, now); err != nil {
		t.Fatal("idempotency failed")
	}
	if err = st.CreateNotifyChallenge(context.Background(), "expired", 1, "qq", "open2", "OLD", now.Add(-11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err = st.VerifyNotifyCode(context.Background(), "qq", "", "OLD", "open2", "", "open2", 1, now); err == nil {
		t.Fatal("expired code accepted")
	}
}

var _ = context.Background

func TestSMTPNotifierUsesInjectedFake(t *testing.T) {
	s := model.DefaultSettings()
	s.SMTPTimeoutSeconds = 2
	s.SMTPFrom = "from@example.com"
	called := false
	n := &smtpNotifier{settings: s, deliver: func(ctx context.Context, got model.Settings, to string, raw []byte) error {
		called = true
		if to != "to@example.com" || !strings.Contains(string(raw), "Content-Type: text/plain") {
			t.Fatal("unexpected fake SMTP message")
		}
		return nil
	}}
	err := n.Send(context.Background(), NotifyMessage{Delivery: store.NotifyDelivery{Address: "to@example.com"}, Text: "fake"})
	if err != nil || !called {
		t.Fatalf("fake SMTP failed: %v called=%v", err, called)
	}
}
