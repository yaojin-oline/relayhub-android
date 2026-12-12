package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"

	"relayhub/internal/model"
	"relayhub/internal/store"
)

type qqBotNotifier struct {
	settings   model.Settings
	store      store.Store
	now        func() time.Time
	httpClient *http.Client
}

func (q *qqBotNotifier) Name() string { return "qq" }
func (q *qqBotNotifier) Send(ctx context.Context, msg NotifyMessage) error {
	if q.settings.QQBotAppID == "" || q.settings.QQBotSecret == "" {
		return errors.New("qq credentials unavailable")
	}
	replyCtx := ctx
	if err := q.store.ReserveQQReply(ctx, &msg.Delivery, q.now()); err != nil {
		return err
	}
	token, err := qqAccessToken(replyCtx, q.settings, q.httpClient)
	if err != nil {
		return fmt.Errorf("qq token: %w", ErrNotifyTransport)
	}
	endpoint := "https://api.bot.qq.com/v2/users/" + url.PathEscape(msg.Delivery.Address) + "/messages"
	if msg.Delivery.GroupID != "" {
		endpoint = "https://api.bot.qq.com/v2/groups/" + url.PathEscape(msg.Delivery.GroupID) + "/messages"
	}
	payload := map[string]any{"content": qqText(msg.Delivery.Notification.Event), "msg_type": 0, "msg_id": msg.Delivery.ReplyID, "msg_seq": msg.Delivery.ReplySeq}
	if msg.Delivery.ReplyID == "" {
		delete(payload, "msg_id")
		delete(payload, "msg_seq")
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(replyCtx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "QQBot "+token)
	req.Header.Set("Content-Type", "application/json")
	client := q.httpClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("qq http status %d", res.StatusCode)
	}
	return nil
}
func qqText(e model.ProfileEvent) string {
	return fmt.Sprintf("RelayHub 异常用量提醒\n日期：%s\n等级：%s\n类别：%s\n实际 %.2f，预期 %.2f，偏离 %.2f", e.Day, e.Level, e.Category, e.Actual, e.Expected, e.Ratio)
}

var qqTokenMu sync.Mutex
var qqTokenCache struct {
	app, token string
	secretHash [32]byte
	expires    time.Time
}

func qqAccessToken(ctx context.Context, s model.Settings, client *http.Client) (string, error) {
	qqTokenMu.Lock()
	defer qqTokenMu.Unlock()
	secretHash := sha256.Sum256([]byte(s.QQBotSecret))
	if qqTokenCache.app == s.QQBotAppID && qqTokenCache.secretHash == secretHash && time.Until(qqTokenCache.expires) > time.Minute {
		return qqTokenCache.token, nil
	}
	body, _ := json.Marshal(map[string]string{"appId": s.QQBotAppID, "clientSecret": s.QQBotSecret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.bot.qq.com/app/getAppAccessToken", strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
	}
	if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", err
	}
	if out.Code != 0 || out.Token == "" {
		return "", errors.New("qq token rejected")
	}
	qqTokenCache.app = s.QQBotAppID
	qqTokenCache.secretHash = secretHash
	qqTokenCache.token = out.Token
	qqTokenCache.expires = time.Now().Add(time.Duration(out.Expires) * time.Second)
	return out.Token, nil
}

// qqBotGateway owns the long-lived Gateway connection and only handles binding
// commands. Business delivery always uses passive HTTP replies with a stored
// event msg_id; this loop never emits unsolicited messages.
type qqBotGateway struct {
	settings  model.Settings
	store     store.Store
	manager   *Manager
	sessionID string
	seq       int
}

func (q *qqBotGateway) run(ctx context.Context) {
	if q.settings.QQBotAppID == "" || q.settings.QQBotSecret == "" {
		return
	}
	backoff := time.Second
	for ctx.Err() == nil {
		err := q.connect(ctx)
		if err == nil {
			backoff = time.Second
		} else {
			msg := err.Error()
			if strings.Contains(msg, "4914") || strings.Contains(msg, "4915") {
				return
			}
			// 4006/4007 and permanent protocol errors require a fresh Identify;
			// 4008/4009 retain the session so the next connection can Resume.
			for _, code := range []string{"4001", "4002", "4006", "4007", "4010", "4011", "4012", "4013", "4014"} {
				if strings.Contains(msg, code) {
					q.sessionID = ""
					q.seq = 0
					break
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < time.Minute {
				backoff *= 2
			}
		}
	}
}
func (q *qqBotGateway) connect(ctx context.Context) error {
	token, err := qqAccessToken(ctx, q.settings, nil)
	if err != nil {
		return err
	}
	gateway := q.settings.QQBotWSURL
	if gateway == "" {
		gateway = "https://api.bot.qq.com/gateway"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gateway, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "QQBot "+token)
	wsAddress := ""
	if strings.HasPrefix(gateway, "ws://") || strings.HasPrefix(gateway, "wss://") {
		wsAddress = gateway
	} else {
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		var g struct {
			URL string `json:"url"`
		}
		if e = json.NewDecoder(res.Body).Decode(&g); e != nil || g.URL == "" {
			return errors.New("qq gateway unavailable")
		}
		wsAddress = g.URL
	}
	if strings.HasPrefix(wsAddress, "http://") {
		wsAddress = "ws://" + strings.TrimPrefix(wsAddress, "http://")
	}
	if strings.HasPrefix(wsAddress, "https://") {
		wsAddress = "wss://" + strings.TrimPrefix(wsAddress, "https://")
	}
	cfg, err := websocket.NewConfig(wsAddress, "https://relayhub.local")
	if err != nil {
		return err
	}
	conn, err := cfg.DialContext(ctx)
	if err != nil {
		return err
	}
	// Closing the socket interrupts Hello, writes, and the receive worker.
	connectionCtx, cancel := context.WithCancel(ctx)
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		<-connectionCtx.Done()
		_ = conn.SetDeadline(time.Now())
		_ = conn.Close()
	}()
	defer func() { cancel(); <-watcherDone }()
	conn.PayloadType = websocket.TextFrame
	var hello struct {
		Op int `json:"op"`
		D  struct {
			Heartbeat int `json:"heartbeat_interval"`
		} `json:"d"`
	}
	if err = websocket.JSON.Receive(conn, &hello); err != nil {
		return err
	}
	if hello.Op != 10 || hello.D.Heartbeat <= 0 {
		return errors.New("qq invalid Hello")
	}
	var auth map[string]any
	if q.sessionID != "" && q.seq > 0 {
		auth = map[string]any{"op": 6, "d": map[string]any{"token": "QQBot " + token, "session_id": q.sessionID, "seq": q.seq}}
	} else {
		auth = map[string]any{"op": 2, "d": map[string]any{"token": "QQBot " + token, "intents": 1 << 25, "shard": []int{0, 1}, "properties": map[string]string{"$os": "linux", "$browser": "relayhub", "$device": "relayhub"}}}
	}
	if err = websocket.JSON.Send(conn, auth); err != nil {
		return err
	}
	hb := time.NewTicker(time.Duration(hello.D.Heartbeat) * time.Millisecond)
	defer hb.Stop()
	events := make(chan []byte, 8)
	errs := make(chan error, 1)
	receiverDone := make(chan struct{})
	defer func() { cancel(); <-watcherDone; <-receiverDone }()
	go func() {
		defer close(receiverDone)
		for {
			var raw json.RawMessage
			if e := websocket.JSON.Receive(conn, &raw); e != nil {
				errs <- e
				return
			}
			select {
			case events <- raw:
			case <-connectionCtx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-hb.C:
			if err := websocket.JSON.Send(conn, map[string]any{"op": 1, "d": q.seq}); err != nil {
				return err
			}
		case err := <-errs:
			return err
		case raw := <-events:
			var envelope struct {
				Op int             `json:"op"`
				S  int             `json:"s"`
				T  string          `json:"t"`
				D  json.RawMessage `json:"d"`
			}
			if json.Unmarshal(raw, &envelope) == nil {
				if envelope.S > 0 {
					q.seq = envelope.S
				}
				if envelope.T == "READY" {
					var ready struct {
						SessionID string `json:"session_id"`
					}
					if json.Unmarshal(envelope.D, &ready) == nil {
						q.sessionID = ready.SessionID
					}
				}
				if envelope.Op == 9 {
					q.sessionID = ""
					q.seq = 0
					return errors.New("qq invalid session")
				}
			}
			q.handleEvent(ctx, conn, raw)
		}
	}
}
func (q *qqBotGateway) handleEvent(ctx context.Context, conn *websocket.Conn, raw []byte) {
	var e struct {
		Op int             `json:"op"`
		T  string          `json:"t"`
		D  json.RawMessage `json:"d"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	if e.Op != 0 {
		return
	}
	switch e.T {
	case "C2C_MESSAGE_CREATE":
		var m struct {
			ID      string `json:"id"`
			Content string `json:"content"`
			Author  struct {
				OpenID string `json:"user_openid"`
			} `json:"author"`
		}
		if json.Unmarshal(e.D, &m) == nil {
			q.handleBinding(ctx, conn, m.ID, m.Author.OpenID, "", m.Content)
		}
	case "GROUP_AT_MESSAGE_CREATE":
		var m struct {
			ID      string `json:"id"`
			Content string `json:"content"`
			Group   string `json:"group_openid"`
			Author  struct {
				OpenID string `json:"member_openid"`
			} `json:"author"`
		}
		if json.Unmarshal(e.D, &m) == nil {
			q.handleBinding(ctx, conn, m.ID, m.Author.OpenID, m.Group, m.Content)
		}
	}
}
func (q *qqBotGateway) handleBinding(ctx context.Context, conn *websocket.Conn, msgID, address, group, content string) {
	parts := strings.Fields(strings.TrimSpace(content))
	if len(parts) != 2 || strings.ToLower(parts[0]) != "绑定" {
		return
	}
	uid, err := q.store.VerifyNotifyCode(ctx, "qq", "", parts[1], address, group, address, 1, time.Now())
	if err != nil {
		return
	}
	_ = q.store.RememberQQReply(ctx, address, group, msgID, time.Now().Add(time.Hour))
	_ = q.reply(ctx, address, group, msgID, "绑定成功，异常用量通知已启用。")
	_ = uid
	_ = conn
}

func (q *qqBotGateway) reply(ctx context.Context, address, group, msgID, content string) error {
	token, err := qqAccessToken(ctx, q.settings, nil)
	if err != nil {
		return err
	}
	endpoint := "https://api.bot.qq.com/v2/users/" + url.PathEscape(address) + "/messages"
	if group != "" {
		endpoint = "https://api.bot.qq.com/v2/groups/" + url.PathEscape(group) + "/messages"
	}
	body, _ := json.Marshal(map[string]any{"content": content, "msg_type": 0, "msg_id": msgID, "msg_seq": 1})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "QQBot "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("qq reply status %d", res.StatusCode)
	}
	return nil
}
