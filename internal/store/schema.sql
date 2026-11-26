-- notify-hub schema v1 (PRD 10.1)
CREATE TABLE IF NOT EXISTS target_names (
    name       TEXT PRIMARY KEY COLLATE NOCASE,
    kind       TEXT NOT NULL,
    ref_id     TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS channels (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    type              TEXT NOT NULL,
    config_enc        BLOB,
    enabled           INTEGER NOT NULL DEFAULT 1,
    timeout_ms        INTEGER,
    status            TEXT NOT NULL DEFAULT 'ok',
    state             TEXT,
    last_ok_at        INTEGER,
    last_error        TEXT,
    last_error_at     INTEGER,
    probe_last_at     INTEGER,
    probe_last_status TEXT,
    deleted_at        INTEGER,
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_channels_name ON channels(name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_channels_deleted ON channels(deleted_at);

CREATE TABLE IF NOT EXISTS channel_groups (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_groups_name ON channel_groups(name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS group_members (
    group_id   TEXT NOT NULL REFERENCES channel_groups(id) ON DELETE CASCADE,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    sort       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (group_id, channel_id)
);

CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
    id                  TEXT PRIMARY KEY,
    target              TEXT NOT NULL,
    target_type         TEXT,
    wait_level          TEXT,
    wait_applied_ms     INTEGER,
    title               TEXT,
    content             TEXT,
    content_len         INTEGER,
    link                TEXT,
    content_type        TEXT DEFAULT 'text',
    kind                TEXT NOT NULL,
    retry_of            TEXT,
    source              TEXT,
    dedup_hash          TEXT,
    status              TEXT NOT NULL,
    channel_total       INTEGER DEFAULT 0,
    channel_success     INTEGER DEFAULT 0,
    channel_failed      INTEGER DEFAULT 0,
    channel_skipped     INTEGER DEFAULT 0,
    fallback_used       INTEGER DEFAULT 0,
    fallback_channel_id TEXT,
    source_ip           TEXT,
    user_agent          TEXT,
    duration_ms         INTEGER,
    recover_count       INTEGER NOT NULL DEFAULT 0,
    created_at          INTEGER NOT NULL,
    finished_at         INTEGER
);
CREATE INDEX IF NOT EXISTS idx_messages_created ON messages(created_at);
CREATE INDEX IF NOT EXISTS idx_messages_status ON messages(status);
CREATE INDEX IF NOT EXISTS idx_messages_kind_created ON messages(kind, created_at);
CREATE INDEX IF NOT EXISTS idx_messages_dedup ON messages(dedup_hash, created_at);

CREATE TABLE IF NOT EXISTS deliveries (
    id              TEXT PRIMARY KEY,
    message_id      TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    channel_id      TEXT,
    channel_name    TEXT,
    channel_type    TEXT,
    phase           TEXT NOT NULL,
    attempt         INTEGER NOT NULL DEFAULT 1,
    status          TEXT NOT NULL,
    skip_reason     TEXT,
    http_status     INTEGER,
    platform_msg_id TEXT,
    error_code      TEXT,
    error_msg       TEXT,
    latency_ms      INTEGER,
    truncated       INTEGER DEFAULT 0,
    created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_deliveries_message ON deliveries(message_id);
CREATE INDEX IF NOT EXISTS idx_deliveries_created ON deliveries(created_at);
CREATE INDEX IF NOT EXISTS idx_deliveries_channel ON deliveries(channel_id, created_at);

CREATE TABLE IF NOT EXISTS sessions (
    id         TEXT PRIMARY KEY,
    expires_at INTEGER NOT NULL,
    ip         TEXT,
    user_agent TEXT,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS audit_logs (
    id          TEXT PRIMARY KEY,
    actor       TEXT NOT NULL,
    action      TEXT NOT NULL,
    object_type TEXT,
    object_id   TEXT,
    before_json TEXT,
    after_json  TEXT,
    ip          TEXT,
    user_agent  TEXT,
    created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(created_at);

-- schema v2：兜底自检历史（FR-21）。missed 表示进程停机错过，不补发。
CREATE TABLE IF NOT EXISTS probe_history (
    id           TEXT PRIMARY KEY,
    channel_id   TEXT,
    channel_name TEXT,
    trigger      TEXT NOT NULL,   -- schedule / manual / startup
    status       TEXT NOT NULL,   -- ok / failed / skipped / missed
    latency_ms   INTEGER,
    error_code   TEXT,
    error_msg    TEXT,
    message_id   TEXT,
    created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_probe_history_created ON probe_history(created_at);
