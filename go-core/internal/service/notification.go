package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/mail"
	"strings"
	"sync"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/secure"
	"relayhub/internal/store"
)

// This application has one aggregate profile and no user/account table. ID 1
// denotes the instance owner; never infer identity from a relay site's account.
const NotifyOwnerID int64 = 1

var ErrNotifyTransport = errors.New("通知传输失败（远端详情已隐藏）")

type NotifyMessage struct {
	Delivery            store.NotifyDelivery
	Subject, Text, HTML string
}

type Notifier interface {
	Name() string
	Send(context.Context, NotifyMessage) error
}

func decryptNotificationSecrets(s *model.Settings, k *secure.Keyring) error {
	for _, pair := range []struct {
		enc   string
		plain *string
	}{{s.SMTPPasswordEnc, &s.SMTPPassword}, {s.QQBotSecretEnc, &s.QQBotSecret}} {
		if pair.enc != "" {
			v, err := k.Decrypt(pair.enc)
			if err != nil {
				return errors.New("通知密钥解密失败，请重新配置")
			}
			*pair.plain = v
		}
	}
	return nil
}

func (m *Manager) prepareNotificationSecrets(s *model.Settings, old model.Settings) error {
	for _, p := range []struct {
		plain, enc       *string
		oldPlain, oldEnc string
		clear            bool
	}{
		{&s.SMTPPassword, &s.SMTPPasswordEnc, old.SMTPPassword, old.SMTPPasswordEnc, s.ClearSMTPPassword},
		{&s.QQBotSecret, &s.QQBotSecretEnc, old.QQBotSecret, old.QQBotSecretEnc, s.ClearQQBotSecret},
	} {
		if p.clear {
			*p.plain = ""
			*p.enc = ""
			continue
		}
		if *p.plain == "" || *p.plain == "***" {
			*p.plain = p.oldPlain
			*p.enc = p.oldEnc
			continue
		}
		enc, err := m.keyring.Encrypt(*p.plain)
		if err != nil {
			return errors.New("通知密钥加密失败")
		}
		*p.enc = enc
	}
	s.ClearSMTPPassword = false
	s.ClearQQBotSecret = false
	return nil
}

type notificationService struct {
	m                 *Manager
	queue             chan model.Notification
	now               func() time.Time
	makeNotifier      func(string, model.Settings) Notifier
	once              sync.Once
	cancel            context.CancelFunc
	lifecycle         sync.Mutex
	wg                sync.WaitGroup
	qqSettingsChanged chan struct{}
	runGateway        func(context.Context, model.Settings)
}

func newNotificationService(m *Manager) *notificationService {
	n := &notificationService{m: m, queue: make(chan model.Notification, 128), now: time.Now, qqSettingsChanged: make(chan struct{}, 1)}
	n.runGateway = func(ctx context.Context, s model.Settings) {
		(&qqBotGateway{settings: s, store: m.store, manager: m}).run(ctx)
	}
	n.makeNotifier = func(channel string, s model.Settings) Notifier {
		if channel == "email" {
			return &smtpNotifier{settings: s}
		}
		return &qqBotNotifier{settings: s, store: m.store, now: n.now}
	}
	return n
}

func (n *notificationService) start(ctx context.Context) {
	n.lifecycle.Lock()
	defer n.lifecycle.Unlock()
	n.once.Do(func() {
		ctx, n.cancel = context.WithCancel(ctx)
		n.wg.Add(1)
		go func() { defer n.wg.Done(); n.run(ctx) }()
	})
}
func (n *notificationService) close() {
	n.lifecycle.Lock()
	if n.cancel != nil {
		n.cancel()
	}
	n.lifecycle.Unlock()
	n.wg.Wait()
}

func notifyEventAllowed(e model.ProfileEvent, s model.Settings) bool {
	if e.Level != "critical" && (e.Level != "warning" || s.NotifyMinLevel == "critical") {
		return false
	}
	switch e.Category {
	case "spike", "drop", "elevated", "below_expected", "trend_up", "trend_down":
		return true
	}
	return false
}

func (n *notificationService) publish(p model.ProfileState) {
	s := n.m.Settings()
	if !s.NotifyEnabled {
		return
	}
	now := n.now()
	for _, e := range p.Events {
		// Consume only recent events. Enabling notifications never replays months
		// of historical profile anomalies. Event classification is unchanged.
		end, err := time.ParseInLocation("2006-01-02", e.Day, time.Local)
		if err != nil || end.After(now) || now.Sub(end.AddDate(0, 0, 1)) > time.Duration(s.NotifyDedupeMinutes)*time.Minute || !notifyEventAllowed(e, s) {
			continue
		}
		select {
		case n.queue <- model.Notification{UserID: NotifyOwnerID, Event: e}:
		default:
			log.Printf("[scheduler] notify: user=%d skipped=queue_full", NotifyOwnerID)
		}
	}
}

func (n *notificationService) run(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Add(2)
	go func() { defer workers.Done(); n.scan(ctx) }()
	go func() { defer workers.Done(); n.runQQ(ctx) }()
	defer workers.Wait()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-n.queue:
			s := n.m.Settings()
			if !s.NotifyEnabled || !notifyEventAllowed(event.Event, s) {
				continue
			}
			reason, err := n.m.store.ReserveNotification(ctx, event, s, n.now())
			if err != nil {
				log.Printf("[scheduler] notify: user=%d reserve_failed", event.UserID)
			} else if reason != "queued" && reason != "duplicate" {
				log.Printf("[scheduler] notify: user=%d skipped=%s", event.UserID, reason)
			}
		case <-ticker.C:
			n.dispatch(ctx)
		}
	}
}

func (n *notificationService) settingsChanged() {
	select {
	case n.qqSettingsChanged <- struct{}{}:
	default:
	}
}

func (n *notificationService) runQQ(ctx context.Context) {
	var active model.Settings
	var cancel context.CancelFunc
	var done chan struct{}
	stop := func() {
		if cancel != nil {
			cancel()
			<-done
			cancel = nil
		}
	}
	defer stop()
	for {
		s := n.m.Settings()
		if cancel == nil || s.QQBotEnabled != active.QQBotEnabled || s.QQBotAppID != active.QQBotAppID || s.QQBotSecret != active.QQBotSecret || s.QQBotWSURL != active.QQBotWSURL {
			stop()
			active = s
			if ctx.Err() == nil && s.QQBotEnabled && s.QQBotAppID != "" && s.QQBotSecret != "" {
				gatewayCtx, gatewayCancel := context.WithCancel(ctx)
				cancel = gatewayCancel
				done = make(chan struct{})
				go func(done chan struct{}) {
					defer close(done)
					defer gatewayCancel()
					n.runGateway(gatewayCtx, s)
				}(done)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-n.qqSettingsChanged:
		}
	}
}

func (n *notificationService) scan(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if n.m.Settings().NotifyEnabled {
			if _, _, _, err := n.m.computeProfile(ctx); err != nil {
				log.Printf("[scheduler] notify: profile_failed")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func notificationBackoff(failures int) time.Duration {
	d := 5 * time.Second
	for i := 1; i < failures && d < 30*time.Minute; i++ {
		d = min(2*d, 30*time.Minute)
	}
	return d
}

func (n *notificationService) dispatch(ctx context.Context) {
	if !n.m.Settings().NotifyEnabled {
		return
	}
	deliveries, err := n.m.store.DueNotifications(ctx, n.now())
	if err != nil {
		log.Printf("[scheduler] notify: pending_read_failed")
		return
	}
	for _, d := range deliveries {
		if ctx.Err() != nil {
			return
		}
		s := n.m.Settings()
		if !s.NotifyEnabled {
			return
		}
		if d.Channel == "email" && !s.SMTPEnabled || d.Channel == "qq" && !s.QQBotEnabled {
			continue
		}
		bound, err := n.m.store.DeliveryStillBound(ctx, d)
		if err != nil {
			log.Printf("[scheduler] notify: binding_read_failed")
			continue
		}
		if !bound {
			n.finish(ctx, d, "skipped", "unbound", d.Attempts, n.now())
			continue
		}
		if d.Attempts >= s.NotifyRetryCount+1 {
			n.finish(ctx, d, "failed", "retry_exhausted", d.Attempts, n.now())
			continue
		}
		notifier := n.makeNotifier(d.Channel, s)
		seconds := s.SMTPTimeoutSeconds
		if d.Channel == "qq" {
			seconds = s.QQBotTimeoutSeconds
		}
		sendCtx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
		notifyMsg := NotifyMessage{Delivery: d}
		if d.Channel == "email" {
			notifyMsg.HTML = renderNotificationHTML(d.Notification.Event)
		}
		err = notifier.Send(sendCtx, notifyMsg)
		cancel()
		if errors.Is(err, store.ErrQQReplyUnavailable) {
			n.finish(ctx, d, "pending", "waiting_passive_reply", d.Attempts, n.now().Add(30*time.Second))
			continue
		}
		attempts := d.Attempts + 1
		if err == nil {
			n.finish(ctx, d, "sent", "", attempts, n.now())
			continue
		}
		status := "pending"
		if attempts >= s.NotifyRetryCount+1 {
			status = "failed"
		}
		n.finish(ctx, d, status, "transport_failed", attempts, n.now().Add(notificationBackoff(attempts)))
		log.Printf("[scheduler] notify: user=%d channel=%s attempts=%d status=%s", d.Notification.UserID, notifier.Name(), attempts, status)
	}
}
func (n *notificationService) finish(ctx context.Context, d store.NotifyDelivery, status, reason string, attempts int, next time.Time) {
	if err := n.m.store.FinishNotification(ctx, d.ID, status, reason, attempts, next); err != nil {
		log.Printf("[scheduler] notify: delivery=%d persist_failed", d.ID)
	}
}

func randomNotifyCode() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.ToUpper(hex.EncodeToString(b)), nil
}

type NotifyChallenge struct {
	ID        string `json:"id"`
	Code      string `json:"code,omitempty"`
	ExpiresAt int64  `json:"expires_at"`
}

func (m *Manager) CreateNotifyBinding(ctx context.Context, channel, address string) (NotifyChallenge, error) {
	s := m.Settings()
	if !s.NotifyEnabled || channel == "email" && !s.SMTPEnabled || channel == "qq" && !s.QQBotEnabled {
		return NotifyChallenge{}, errors.New("请先启用对应通知渠道与通知总开关")
	}
	if channel != "email" && channel != "qq" {
		return NotifyChallenge{}, errors.New("无效通知渠道")
	}
	if channel == "email" {
		a, err := mail.ParseAddress(address)
		if err != nil || strings.ContainsAny(address, "\r\n") {
			return NotifyChallenge{}, errors.New("无效邮箱")
		}
		address = a.Address
	} else {
		address = ""
	}
	id, err := randomNotifyCode()
	if err != nil {
		return NotifyChallenge{}, err
	}
	code, err := randomNotifyCode()
	if err != nil {
		return NotifyChallenge{}, err
	}
	now := m.notifications.now()
	if err = m.store.CreateNotifyChallenge(ctx, id, NotifyOwnerID, channel, address, code, now); err != nil {
		return NotifyChallenge{}, err
	}
	result := NotifyChallenge{ID: id, ExpiresAt: now.Add(10 * time.Minute).Unix()}
	if channel == "qq" {
		result.Code = code
		return result, nil
	}
	msg := NotifyMessage{Delivery: store.NotifyDelivery{Channel: "email", Address: address}, Subject: "联枢 · RelayHub 邮箱绑定验证", Text: fmt.Sprintf("邮箱验证码：%s\n有效期 10 分钟。请在设置 -> 通知推送页面输入验证码完成绑定。\n如非本人操作请忽略。", code), HTML: renderVerifyEmailHTML(code)}
	notifier := m.notifications.makeNotifier("email", s)
	// Verification uses the same deadline and SMTP implementation; business
	// notifications remain gated on verified_at. No code is returned via API.
	sendCtx, cancel := context.WithTimeout(ctx, time.Duration(s.SMTPTimeoutSeconds)*time.Second)
	defer cancel()
	if err = notifier.Send(sendCtx, msg); err != nil {
		_ = m.store.RevokeNotifyChallenge(ctx, NotifyOwnerID, channel, now)
		return NotifyChallenge{}, fmt.Errorf("email verification: %w", ErrNotifyTransport)
	}
	return result, nil
}
func (m *Manager) VerifyNotifyEmail(ctx context.Context, id, code string) error {
	_, err := m.store.VerifyNotifyCode(ctx, "email", id, strings.ToUpper(strings.TrimSpace(code)), "", "", "owner-email", NotifyOwnerID, time.Now())
	return err
}
