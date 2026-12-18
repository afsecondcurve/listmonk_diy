package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_2 建立人工操作记录，不改变既有投递状态。先建索引，避免建索引期间持有加列的排他锁。
func V7_0_2(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(campaignDeliveryActionsDDL)
	return err
}

const campaignDeliveryActionsDDL = `
-- 投递中心按更新时间倒序分页，同一时刻按任务和联系人稳定排序；兼顾指定状态的查询。
CREATE INDEX IF NOT EXISTS idx_campaign_deliveries_updated ON campaign_deliveries (updated_at DESC, campaign_id DESC, subscriber_id DESC);
CREATE INDEX IF NOT EXISTS idx_campaign_deliveries_status_updated ON campaign_deliveries (status, updated_at DESC, campaign_id DESC, subscriber_id DESC);

-- 保存每次人工对账或重试前的快照；删除操作员保留记录，擦除投递明细时一并清除。
CREATE TABLE IF NOT EXISTS campaign_delivery_actions (
    id                     BIGSERIAL PRIMARY KEY,
    campaign_id            INTEGER NOT NULL,
    subscriber_id          INTEGER NOT NULL,
    action                 TEXT NOT NULL CHECK (action IN ('retry', 'mark_accepted', 'mark_failed')),
    actor_id               INTEGER REFERENCES users(id) ON DELETE SET NULL,
    note                   TEXT NOT NULL,
    previous_status        TEXT NOT NULL,
    previous_message_id    TEXT NOT NULL,
    previous_error         TEXT NOT NULL,
    previous_smtp_code     INTEGER,
    previous_attempt_count INTEGER NOT NULL,
    previous_updated_at    TIMESTAMPTZ NOT NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    FOREIGN KEY (campaign_id, subscriber_id) REFERENCES campaign_deliveries(campaign_id, subscriber_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_campaign_delivery_actions_delivery ON campaign_delivery_actions (campaign_id, subscriber_id, id DESC);

-- 人工重试时记录确认邮箱的摘要，领取前核对地址是否变更；普通投递留空。
ALTER TABLE campaign_deliveries ADD COLUMN IF NOT EXISTS retry_email_hash TEXT NOT NULL DEFAULT '';
`
