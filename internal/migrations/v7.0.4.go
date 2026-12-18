package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_4 新增邮箱质量检测任务、明细和双重确认凭据，不修改联系人或订阅关系。
func V7_0_4(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(emailQualityDDL)
	return err
}

const emailQualityDDL = `
-- 删除操作员或导入批次时保留检测任务，未完成任务按编号恢复。
CREATE TABLE IF NOT EXISTS email_quality_jobs (
    id              BIGSERIAL PRIMARY KEY,
    user_id         INTEGER REFERENCES users(id) ON DELETE SET NULL,
    import_id       BIGINT REFERENCES subscriber_imports(id) ON DELETE SET NULL,
    scope           TEXT NOT NULL,
    total           INTEGER NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at     TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_email_quality_jobs_pending ON email_quality_jobs (id) WHERE finished_at IS NULL;

-- 明细即检测历史；按任务编号而非完成时间取最新结果，防止旧任务晚完成时覆盖新结果。
CREATE TABLE IF NOT EXISTS email_quality_items (
    job_id          BIGINT NOT NULL REFERENCES email_quality_jobs(id) ON DELETE CASCADE,
    subscriber_id   INTEGER NOT NULL REFERENCES subscribers(id) ON DELETE CASCADE,
    email_hash      TEXT NOT NULL,
    result          JSONB,
    checked_at      TIMESTAMPTZ,
    expires_at      TIMESTAMPTZ,
    PRIMARY KEY (job_id, subscriber_id)
);
CREATE INDEX IF NOT EXISTS idx_email_quality_items_latest ON email_quality_items (subscriber_id, job_id DESC) WHERE checked_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_email_quality_items_pending ON email_quality_items (job_id, subscriber_id) WHERE checked_at IS NULL;

-- 双重确认凭据绑定邮箱摘要，仅记录新的确认，不从历史订阅状态推断或回填。
CREATE TABLE IF NOT EXISTS subscriber_email_evidence (
    subscriber_id   INTEGER PRIMARY KEY REFERENCES subscribers(id) ON DELETE CASCADE,
    email_hash      TEXT NOT NULL,
    confirmed_at    TIMESTAMPTZ
);
`
