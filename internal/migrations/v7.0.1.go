package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_1 只变更结构；旧任务的汇总计数不能还原逐封结果，不回填历史数据。
func V7_0_1(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(deliverySnapshotDDL + campaignDeliveriesDDL)
	return err
}

// 即使快照为空，也要区分尚未初始化和已冻结，重复迁移不能重置已有标记。
const deliverySnapshotDDL = `
ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS delivery_initialized BOOLEAN NOT NULL DEFAULT false;
`

const campaignDeliveriesDDL = `
-- 每个任务与联系人只保留一条投递状态，删除任务或联系人时一并清除。
CREATE TABLE IF NOT EXISTS campaign_deliveries (
    campaign_id    INTEGER NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE ON UPDATE CASCADE,
    subscriber_id  INTEGER NOT NULL REFERENCES subscribers(id) ON DELETE CASCADE ON UPDATE CASCADE,
    -- accepted 仅表示通道已接受，不代表最终送达；unknown 不可当成明确失败重发。
    status         TEXT NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'processing', 'accepted', 'failed', 'unknown', 'skipped')),
    attempt_count  INTEGER NOT NULL DEFAULT 0,
    messenger      TEXT NOT NULL DEFAULT '',
    message_id     TEXT NOT NULL DEFAULT '',
    smtp_code      INTEGER,
    error_message  TEXT NOT NULL DEFAULT '',
    claimed_at     TIMESTAMPTZ,
    accepted_at    TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (campaign_id, subscriber_id)
);
-- 按状态分页领取或查询；单独索引联系人，避免级联删除时扫描全表。
CREATE INDEX IF NOT EXISTS idx_campaign_deliveries_status ON campaign_deliveries (campaign_id, status, subscriber_id);
CREATE INDEX IF NOT EXISTS idx_campaign_deliveries_subscriber ON campaign_deliveries (subscriber_id);
`
