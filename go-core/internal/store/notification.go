package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"relayhub/internal/model"
)

const notificationSchema = `
CREATE TABLE IF NOT EXISTS user_notify_binding (
 user_id INTEGER NOT NULL, channel TEXT NOT NULL CHECK(channel IN ('email','qq')),
 address TEXT NOT NULL DEFAULT '', verify_code TEXT NOT NULL DEFAULT '',
 verified_at INTEGER, created_at INTEGER NOT NULL, group_id TEXT NOT NULL DEFAULT '', 
 PRIMARY KEY(user_id,channel), UNIQUE(channel,address,group_id)
);
CREATE TABLE IF NOT EXISTS notify_challenge (
 id TEXT PRIMARY KEY, user_id INTEGER NOT NULL, channel TEXT NOT NULL,
 address TEXT NOT NULL, code_hash TEXT NOT NULL UNIQUE, group_id TEXT NOT NULL DEFAULT '',
 expires_at INTEGER NOT NULL, used_at INTEGER, revoked_at INTEGER, attempts INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS notify_attempt_limit (
 actor TEXT PRIMARY KEY, window INTEGER NOT NULL, attempts INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS notify_event (
 id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, day TEXT NOT NULL,
 level TEXT NOT NULL, category TEXT NOT NULL, site_id INTEGER NOT NULL DEFAULT 0,
 payload TEXT NOT NULL, status TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL, quota_day TEXT NOT NULL,
 UNIQUE(user_id,day,level,category,site_id)
);
CREATE INDEX IF NOT EXISTS idx_notify_quota ON notify_event(user_id,quota_day,status);
CREATE TABLE IF NOT EXISTS notify_delivery (
 id INTEGER PRIMARY KEY, event_id INTEGER NOT NULL REFERENCES notify_event(id),
 channel TEXT NOT NULL, address TEXT NOT NULL, group_id TEXT NOT NULL DEFAULT '',
 binding_at INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0,
 next_attempt INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '',
 reply_id TEXT NOT NULL DEFAULT '', reply_seq INTEGER NOT NULL DEFAULT 0,
 UNIQUE(event_id,channel)
);
CREATE INDEX IF NOT EXISTS idx_notify_pending ON notify_delivery(status,next_attempt);
CREATE TABLE IF NOT EXISTS notify_qq_reply (
 address TEXT NOT NULL, group_id TEXT NOT NULL, msg_id TEXT NOT NULL,
 expires_at INTEGER NOT NULL, seq INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(address,group_id)
);
`

var ErrBindingCode = errors.New("绑定码无效、过期、已撤销或尝试过多")
var ErrBindingRate = errors.New("尝试过于频繁，请稍后再试")
var ErrBindingConflict = errors.New("该通知对象已绑定其他用户")

func codeHash(code string) string { h := sha256.Sum256([]byte(code)); return hex.EncodeToString(h[:]) }

// checkNotifyRate runs under the same write transaction as code verification.
func checkNotifyRate(tx *sql.Tx, actor string, now time.Time, limit int) error {
	window := now.Unix() / 60
	var old int64
	var n int
	err := tx.QueryRow(`SELECT window,attempts FROM notify_attempt_limit WHERE actor=?`, actor).Scan(&old, &n)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old != window {
		n = 0
	}
	if n >= limit {
		return ErrBindingRate
	}
	_, err = tx.Exec(`INSERT INTO notify_attempt_limit(actor,window,attempts) VALUES(?,?,?) ON CONFLICT(actor) DO UPDATE SET window=excluded.window,attempts=excluded.attempts`, actor, window, n+1)
	return err
}

func (s *Store) CreateNotifyChallenge(id string, userID int64, channel, address, code string, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkNotifyRate(tx, fmt.Sprintf("issue:%d:%s", userID, channel), now, 3); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE notify_challenge SET revoked_at=? WHERE user_id=? AND channel=? AND used_at IS NULL AND revoked_at IS NULL`, now.Unix(), userID, channel); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO notify_challenge(id,user_id,channel,address,code_hash,expires_at,created_at) VALUES(?,?,?,?,?,?,?)`, id, userID, channel, address, codeHash(code), now.Add(10*time.Minute).Unix(), now.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) RevokeNotifyChallenge(userID int64, channel string, now time.Time) error {
	_, err := s.db.Exec(`UPDATE notify_challenge SET revoked_at=? WHERE user_id=? AND channel=? AND revoked_at IS NULL`, now.Unix(), userID, channel)
	return err
}

// VerifyNotifyCode never persists plaintext codes. Exact repeated submissions by
// the same recipient are idempotent; they cannot move a consumed code elsewhere.
func (s *Store) VerifyNotifyCode(channel, id, code, address, group, actor string, userID int64, now time.Time) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	commitErr := func(e error) (int64, error) {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 0, e
	}
	if err = checkNotifyRate(tx, "verify:"+actor, now, 5); err != nil {
		return commitErr(err)
	}
	if err = checkNotifyRate(tx, "verify:global", now, 100); err != nil {
		return commitErr(err)
	}
	var cid, storedAddress, hash string
	var uid, expires int64
	var used, revoked sql.NullInt64
	var attempts int
	// A repeated QQ submission after a successful binding is idempotent.
	if channel == "qq" {
		var existing int64
		err = tx.QueryRow(`SELECT user_id FROM notify_challenge WHERE channel=? AND code_hash=? AND used_at IS NOT NULL ORDER BY used_at DESC LIMIT 1`, channel, codeHash(code)).Scan(&existing)
		if err == nil {
			if err = tx.Commit(); err != nil {
				return 0, err
			}
			return existing, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	query := `SELECT id,user_id,address,code_hash,expires_at,used_at,revoked_at,attempts FROM notify_challenge WHERE channel=? AND used_at IS NULL AND revoked_at IS NULL ORDER BY created_at DESC LIMIT 1`
	args := []any{channel}
	if channel == "email" {
		query = `SELECT id,user_id,address,code_hash,expires_at,used_at,revoked_at,attempts FROM notify_challenge WHERE channel=? AND id=? AND user_id=?`
		args = []any{channel, id, userID}
	}
	err = tx.QueryRow(query, args...).Scan(&cid, &uid, &storedAddress, &hash, &expires, &used, &revoked, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return commitErr(ErrBindingCode)
	}
	if err != nil {
		return 0, err
	}
	if revoked.Valid || expires <= now.Unix() || attempts >= 5 {
		return commitErr(ErrBindingCode)
	}
	if hash != codeHash(code) {
		_, err = tx.Exec(`UPDATE notify_challenge SET attempts=attempts+1 WHERE id=?`, cid)
		if err != nil {
			return 0, err
		}
		return commitErr(ErrBindingCode)
	}
	if channel == "email" {
		address = storedAddress
		group = ""
	}
	if used.Valid {
		var existing int64
		err = tx.QueryRow(`SELECT user_id FROM user_notify_binding WHERE user_id=? AND channel=? AND address=? AND group_id=? AND verified_at IS NOT NULL`, uid, channel, address, group).Scan(&existing)
		if err != nil {
			return commitErr(ErrBindingCode)
		}
		if err = tx.Commit(); err != nil {
			return 0, err
		}
		return existing, nil
	}
	var other int64
	err = tx.QueryRow(`SELECT user_id FROM user_notify_binding WHERE channel=? AND address=? AND group_id=?`, channel, address, group).Scan(&other)
	if err == nil && other != uid {
		return commitErr(ErrBindingConflict)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	_, err = tx.Exec(`INSERT INTO user_notify_binding(user_id,channel,address,verify_code,verified_at,created_at,group_id) VALUES(?,?,?,?,?,?,?) ON CONFLICT(user_id,channel) DO UPDATE SET address=excluded.address,verify_code=excluded.verify_code,verified_at=excluded.verified_at,group_id=excluded.group_id`, uid, channel, address, codeHash(code), now.Unix(), now.Unix(), group)
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(`UPDATE notify_challenge SET used_at=? WHERE id=?`, now.Unix(), cid); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return uid, nil
}

func (s *Store) NotifyBindings(userID int64) ([]model.NotifyBinding, error) {
	rows, err := s.db.Query(`SELECT user_id,channel,address,verified_at,created_at FROM user_notify_binding WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.NotifyBinding{}
	for rows.Next() {
		var b model.NotifyBinding
		if err = rows.Scan(&b.UserID, &b.Channel, &b.Address, &b.VerifiedAt, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) UnbindNotify(userID int64, channel string, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM user_notify_binding WHERE user_id=? AND channel=?`,
		`UPDATE notify_challenge SET revoked_at=1 WHERE user_id=? AND channel=?`,
		`UPDATE notify_delivery SET status='skipped',reason='unbound' WHERE event_id IN (SELECT id FROM notify_event WHERE user_id=?) AND channel=? AND status='pending'`,
	} {
		if _, err = tx.Exec(q, userID, channel); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReserveNotification atomically performs idempotency, dedupe-window and daily
// quota checks, then snapshots verified destinations into durable deliveries.
func (s *Store) ReserveNotification(n model.Notification, cfg model.Settings, now time.Time) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow(`SELECT count(*) FROM notify_event WHERE user_id=? AND day=? AND level=? AND category=? AND site_id=?`, n.UserID, n.Event.Day, n.Event.Level, n.Event.Category, n.SiteID).Scan(&exists); err != nil {
		return "", err
	}
	if exists > 0 {
		return "duplicate", nil
	}
	status, reason := "queued", ""
	if err = tx.QueryRow(`SELECT count(*) FROM notify_event WHERE user_id=? AND level=? AND category=? AND site_id=? AND status IN ('queued','pending','sent','failed') AND created_at>?`, n.UserID, n.Event.Level, n.Event.Category, n.SiteID, now.Add(-time.Duration(cfg.NotifyDedupeMinutes)*time.Minute).Unix()).Scan(&exists); err != nil {
		return "", err
	}
	if exists > 0 {
		status, reason = "skipped", "dedupe_window"
	}
	if err = tx.QueryRow(`SELECT count(*) FROM notify_event WHERE user_id=? AND quota_day=? AND status IN ('queued','pending','sent','failed')`, n.UserID, model.LocalDay(now)).Scan(&exists); err != nil {
		return "", err
	}
	if exists >= cfg.NotifyDailyLimit {
		status, reason = "skipped", "daily_limit"
	}
	rows, err := tx.Query(`SELECT channel,address,group_id,verified_at FROM user_notify_binding WHERE user_id=? AND verified_at IS NOT NULL`, n.UserID)
	if err != nil {
		return "", err
	}
	type dest struct {
		channel, address, group string
		at                      int64
	}
	var destinations []dest
	for rows.Next() {
		var d dest
		if err = rows.Scan(&d.channel, &d.address, &d.group, &d.at); err != nil {
			rows.Close()
			return "", err
		}
		if d.channel == "email" && cfg.SMTPEnabled || d.channel == "qq" && cfg.QQBotEnabled {
			destinations = append(destinations, d)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", err
	}
	if len(destinations) == 0 && reason == "" {
		status, reason = "skipped", "unbound"
	}
	raw, err := json.Marshal(n.Event)
	if err != nil {
		return "", err
	}
	result, err := tx.Exec(`INSERT INTO notify_event(user_id,day,level,category,site_id,payload,status,reason,created_at,quota_day) VALUES(?,?,?,?,?,?,?,?,?,?)`, n.UserID, n.Event.Day, n.Event.Level, n.Event.Category, n.SiteID, string(raw), status, reason, now.Unix(), model.LocalDay(now))
	if err != nil {
		return "", err
	}
	eventID, err := result.LastInsertId()
	if err != nil {
		return "", err
	}
	if status == "queued" {
		for _, d := range destinations {
			if _, err = tx.Exec(`INSERT INTO notify_delivery(event_id,channel,address,group_id,binding_at) VALUES(?,?,?,?,?)`, eventID, d.channel, d.address, d.group, d.at); err != nil {
				return "", err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if reason != "" {
		return reason, nil
	}
	return status, nil
}

type NotifyDelivery struct {
	ID                        int64
	Notification              model.Notification
	Channel, Address, GroupID string
	Attempts                  int
	ReplyID                   string
	ReplySeq                  int
}

func (s *Store) DueNotifications(now time.Time) ([]NotifyDelivery, error) {
	rows, err := s.db.Query(`SELECT d.id,e.id,e.user_id,e.site_id,e.payload,d.channel,d.address,d.group_id,d.attempts,d.reply_id,d.reply_seq FROM notify_delivery d JOIN notify_event e ON e.id=d.event_id WHERE d.status='pending' AND d.next_attempt<=? ORDER BY d.id LIMIT 64`, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotifyDelivery
	for rows.Next() {
		var d NotifyDelivery
		var raw string
		if err = rows.Scan(&d.ID, &d.Notification.ID, &d.Notification.UserID, &d.Notification.SiteID, &raw, &d.Channel, &d.Address, &d.GroupID, &d.Attempts, &d.ReplyID, &d.ReplySeq); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &d.Notification.Event); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) DeliveryStillBound(d NotifyDelivery) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM user_notify_binding b JOIN notify_delivery d ON d.channel=b.channel AND d.address=b.address AND d.group_id=b.group_id AND d.binding_at=b.verified_at JOIN notify_event e ON e.id=d.event_id AND e.user_id=b.user_id WHERE d.id=?`, d.ID).Scan(&n)
	return n > 0, err
}

func (s *Store) FinishNotification(id int64, status, reason string, attempts int, next time.Time) error {
	_, err := s.db.Exec(`UPDATE notify_delivery SET status=?,reason=?,attempts=?,next_attempt=? WHERE id=? AND status='pending'`, status, reason, attempts, next.Unix(), id)
	return err
}

func (s *Store) RememberQQReply(address, group, msgID string, expires time.Time) error {
	_, err := s.db.Exec(`INSERT INTO notify_qq_reply(address,group_id,msg_id,expires_at) VALUES(?,?,?,?) ON CONFLICT(address,group_id) DO UPDATE SET msg_id=excluded.msg_id,expires_at=excluded.expires_at,seq=0 WHERE excluded.msg_id!=notify_qq_reply.msg_id`, address, group, msgID, expires.Unix())
	return err
}

var ErrQQReplyUnavailable = errors.New("等待用户消息以获得被动回复凭据")

// ReserveQQReply keeps a delivery's msg_id+msg_seq stable across HTTP retries.
func (s *Store) ReserveQQReply(d *NotifyDelivery, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var msg string
	var expires int64
	var seq int
	err = tx.QueryRow(`SELECT msg_id,expires_at,seq FROM notify_qq_reply WHERE address=? AND group_id=?`, d.Address, d.GroupID).Scan(&msg, &expires, &seq)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrQQReplyUnavailable
	}
	if err != nil {
		return err
	}
	if expires <= now.Unix() {
		return ErrQQReplyUnavailable
	}
	if d.ReplyID == msg && d.ReplySeq > 0 {
		return nil
	}
	if seq >= 4 {
		return ErrQQReplyUnavailable
	}
	seq++
	if _, err = tx.Exec(`UPDATE notify_qq_reply SET seq=? WHERE address=? AND group_id=?`, seq, d.Address, d.GroupID); err != nil {
		return err
	}
	if d.ID > 0 {
		if _, err = tx.Exec(`UPDATE notify_delivery SET reply_id=?,reply_seq=? WHERE id=?`, msg, seq, d.ID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	d.ReplyID = msg
	d.ReplySeq = seq
	return nil
}
