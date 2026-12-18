package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_6 将收信配置与个人回复地址分开保存，不回填历史投递。
func V7_0_6(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(campaignRepliesDDL)
	return err
}

const campaignRepliesDDL = `
-- 仅显式选择的个人邮箱参与回复归因，不从旧任务的 Reply-To 推断归属。
ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS reply_mailbox_id INTEGER REFERENCES user_reply_mailboxes(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_campaigns_reply_mailbox ON campaigns (reply_mailbox_id) WHERE reply_mailbox_id IS NOT NULL;

-- 配置清除后重建仍分配新版本，防止旧同步任务覆盖新游标。
CREATE SEQUENCE IF NOT EXISTS reply_imap_revisions;
-- 收信默认关闭，凭据只存密文。
CREATE TABLE IF NOT EXISTS reply_imap_settings (
    mailbox_id      INTEGER PRIMARY KEY REFERENCES user_reply_mailboxes(id) ON DELETE CASCADE,
    host            TEXT NOT NULL,
    secret          BYTEA NOT NULL,
    enabled         BOOLEAN NOT NULL DEFAULT FALSE,
    uidvalidity     BIGINT NOT NULL DEFAULT 0,
    last_uid        BIGINT NOT NULL DEFAULT 0,
    last_sync       TIMESTAMPTZ,
    last_error      TEXT NOT NULL DEFAULT '',
    next_sync       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revision        BIGINT NOT NULL DEFAULT nextval('reply_imap_revisions')
);
CREATE INDEX IF NOT EXISTS idx_reply_imap_settings_due ON reply_imap_settings (next_sync, mailbox_id) WHERE enabled;

-- 每次提交保留独立消息标识和收件地址摘要；删除邮箱解除关联，擦除投递记录则一并删除。
CREATE TABLE IF NOT EXISTS reply_attempts (
    message_id      TEXT PRIMARY KEY,
    mailbox_id      INTEGER REFERENCES user_reply_mailboxes(id) ON DELETE SET NULL,
    campaign_id     INTEGER NOT NULL,
    subscriber_id   INTEGER NOT NULL,
    recipient_hash  TEXT NOT NULL,
    attempt         INTEGER NOT NULL,
    sent_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    FOREIGN KEY (campaign_id, subscriber_id) REFERENCES campaign_deliveries(campaign_id, subscriber_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_reply_attempts_delivery ON reply_attempts (campaign_id, subscriber_id, attempt DESC);
CREATE INDEX IF NOT EXISTS idx_reply_attempts_mailbox ON reply_attempts (mailbox_id) WHERE mailbox_id IS NOT NULL;

-- 仅保留回复元数据；同一邮箱按摘要跨游标去重，并防止重复处理同一代的 UID。
CREATE TABLE IF NOT EXISTS campaign_replies (
    id              BIGSERIAL PRIMARY KEY,
    mailbox_id      INTEGER NOT NULL REFERENCES user_reply_mailboxes(id) ON DELETE CASCADE,
    original_id     TEXT NOT NULL REFERENCES reply_attempts(message_id) ON DELETE CASCADE,
    reply_hash      TEXT NOT NULL,
    uidvalidity     BIGINT NOT NULL,
    uid             BIGINT NOT NULL,
    kind            TEXT NOT NULL,
    subject         TEXT NOT NULL DEFAULT '',
    received_at     TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (mailbox_id, reply_hash),
    UNIQUE (mailbox_id, uidvalidity, uid)
);
CREATE INDEX IF NOT EXISTS idx_campaign_replies_original ON campaign_replies (original_id, received_at DESC, id DESC);
`
