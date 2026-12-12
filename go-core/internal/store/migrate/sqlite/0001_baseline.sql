
CREATE TABLE IF NOT EXISTS sites (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL DEFAULT '',
    remark TEXT NOT NULL DEFAULT '',
    avatar TEXT NOT NULL DEFAULT '',
    base_url TEXT NOT NULL,
    domain TEXT NOT NULL DEFAULT '',
    adapter TEXT NOT NULL DEFAULT 'auto',
    account TEXT NOT NULL,
    password_enc TEXT NOT NULL DEFAULT '',
    currency_rate REAL NOT NULL DEFAULT 1.0,
    quota_per_unit REAL NOT NULL DEFAULT 500000,
    session_enc TEXT NOT NULL DEFAULT '',
    access_token TEXT NOT NULL DEFAULT '',
    token_type TEXT NOT NULL DEFAULT 'Bearer',
    use_proxy INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active',
    last_error TEXT NOT NULL DEFAULT '',
    checkin_enabled INTEGER NOT NULL DEFAULT 0,
    checked_in_today INTEGER NOT NULL DEFAULT 0,
    last_checkin_date TEXT NOT NULL DEFAULT '',
    last_login_at TEXT,
    last_sync_at TEXT,
    last_log_ts INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    meta_json TEXT NOT NULL DEFAULT '{}',
    UNIQUE(base_url, account)
);
CREATE TABLE IF NOT EXISTS snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    ts TEXT NOT NULL,
    balance REAL NOT NULL DEFAULT 0,
    balance_cny REAL NOT NULL DEFAULT 0,
    quota REAL NOT NULL DEFAULT 0,
    used_quota REAL NOT NULL DEFAULT 0,
    today_used REAL NOT NULL DEFAULT 0,
    today_used_cny REAL NOT NULL DEFAULT 0,
    week_used REAL NOT NULL DEFAULT 0,
    week_used_cny REAL NOT NULL DEFAULT 0,
    total_used REAL NOT NULL DEFAULT 0,
    total_used_cny REAL NOT NULL DEFAULT 0,
    request_count INTEGER NOT NULL DEFAULT 0,
    checkin_enabled INTEGER NOT NULL DEFAULT 0,
    checked_in_today INTEGER NOT NULL DEFAULT 0,
    raw_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_snapshots_site_ts ON snapshots(site_id, ts);
CREATE INDEX IF NOT EXISTS idx_snapshots_site_id ON snapshots(site_id, id);
CREATE TABLE IF NOT EXISTS usage_records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    ext_id TEXT NOT NULL,
    ts INTEGER NOT NULL,
    day TEXT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    quota REAL NOT NULL DEFAULT 0,
    cost REAL NOT NULL DEFAULT 0,
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    token_name TEXT NOT NULL DEFAULT '',
    request_id TEXT NOT NULL DEFAULT '',
    raw_json TEXT NOT NULL DEFAULT '{}',
    UNIQUE(site_id, ext_id)
);
CREATE INDEX IF NOT EXISTS idx_usage_site_ts ON usage_records(site_id, ts);
CREATE INDEX IF NOT EXISTS idx_usage_site_day ON usage_records(site_id, day);
CREATE INDEX IF NOT EXISTS idx_usage_ts ON usage_records(ts);
CREATE INDEX IF NOT EXISTS idx_usage_site_req ON usage_records(site_id, request_id);
CREATE INDEX IF NOT EXISTS idx_usage_day ON usage_records(day);
CREATE INDEX IF NOT EXISTS idx_usage_model ON usage_records(model);
CREATE TABLE IF NOT EXISTS log_cursors (
    site_id INTEGER PRIMARY KEY REFERENCES sites(id) ON DELETE CASCADE,
    watermark_ts INTEGER NOT NULL DEFAULT 0,
    head_ts INTEGER NOT NULL DEFAULT 0,
    backfill_done INTEGER NOT NULL DEFAULT 0,
    pending_slices_json TEXT NOT NULL DEFAULT '[]',
    cooldown_until INTEGER NOT NULL DEFAULT 0,
    consecutive_429 INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS daily_stats (
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    day TEXT NOT NULL,
    cost REAL NOT NULL DEFAULT 0,
    cost_std REAL NOT NULL DEFAULT 0,
    requests INTEGER NOT NULL DEFAULT 0,
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    source TEXT NOT NULL DEFAULT 'logs',
    PRIMARY KEY (site_id, day)
);
CREATE INDEX IF NOT EXISTS idx_daily_day ON daily_stats(day);
CREATE TABLE IF NOT EXISTS models (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    model_name TEXT NOT NULL,
    base_name TEXT NOT NULL DEFAULT '',
    tag TEXT NOT NULL DEFAULT '',
    quota_type INTEGER NOT NULL DEFAULT 0,
    input_price REAL NOT NULL DEFAULT 0,
    output_price REAL NOT NULL DEFAULT 0,
    per_call_price REAL NOT NULL DEFAULT 0,
    ratio REAL NOT NULL DEFAULT 0,
    completion_ratio REAL NOT NULL DEFAULT 1,
    group_ratio REAL NOT NULL DEFAULT 1,
    raw_json TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    UNIQUE(site_id, model_name)
);
CREATE INDEX IF NOT EXISTS idx_models_base ON models(base_name);
CREATE TABLE IF NOT EXISTS sync_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER,
    kind TEXT NOT NULL,
    status TEXT NOT NULL,
    message TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    finished_at TEXT,
    detail_json TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_sync_runs_started ON sync_runs(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_sync_runs_site ON sync_runs(site_id);
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS profile_days (
    day TEXT PRIMARY KEY,
    cost REAL NOT NULL DEFAULT 0,
    expected REAL NOT NULL DEFAULT 0,
    ratio REAL NOT NULL DEFAULT 0,
    weekday INTEGER NOT NULL DEFAULT 1,
    accepted INTEGER NOT NULL DEFAULT 0,
    evaluated_at TEXT NOT NULL
);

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
