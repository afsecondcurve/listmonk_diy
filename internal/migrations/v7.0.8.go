package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_8 为三类模板建立可恢复的编辑历史。
func V7_0_8(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(templateVersionsDDL)
	return err
}

const templateVersionsDDL = `
-- 模板历史只保存编辑数据，模板类型固定。版本号是同一模板内的并发写入条件。
ALTER TABLE templates ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1;
CREATE TABLE IF NOT EXISTS template_versions (
    id BIGSERIAL PRIMARY KEY,
    template_id INTEGER NOT NULL REFERENCES templates(id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version > 0),
    name TEXT NOT NULL,
    type template_type NOT NULL,
    subject TEXT NOT NULL,
    body TEXT NOT NULL,
    body_source TEXT,
    created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    note TEXT NOT NULL DEFAULT '' CHECK (char_length(note) <= 240),
    restored_from INTEGER,
    UNIQUE (template_id, version),
    CHECK (restored_from IS NULL OR (restored_from > 0 AND restored_from < version))
);
CREATE INDEX IF NOT EXISTS idx_template_versions_author ON template_versions(created_by) WHERE created_by IS NOT NULL;

-- 只对升级时的现存内容建立基线，不推断更早的版本或操作者。重复运行不生成额外快照。
INSERT INTO template_versions(template_id, version, name, type, subject, body, body_source)
SELECT id, version, name, type, subject, body, body_source FROM templates
ON CONFLICT (template_id, version) DO NOTHING;
`
