-- Older releases may lack notification tables; existing tables are untouched.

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

-- Conditional legacy columns are added by the SQLite upgrade hook.
