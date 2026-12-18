package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_7 为发送记录的两个大表增加子串索引。普通建索引会阻塞写入，请在维护窗口升级。
func V7_0_7(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(`
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE INDEX IF NOT EXISTS idx_subscribers_email_trgm ON subscribers USING gin (lower(email) gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_deliveries_message_trgm ON campaign_deliveries USING gin (lower(message_id) gin_trgm_ops);`)
	return err
}
