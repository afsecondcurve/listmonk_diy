package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_3 新增联系人标签、个人分群和导入记录，不改写既有联系人或订阅关系。
func V7_0_3(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(subscriberToolsDDL)
	return err
}

const subscriberToolsDDL = `
-- 联系人擦除时同步清除标签。联合主键防止重复，反向索引用于按标签查找联系人。
CREATE TABLE IF NOT EXISTS subscriber_tags (
    subscriber_id   INTEGER NOT NULL REFERENCES subscribers(id) ON DELETE CASCADE,
    tag             TEXT NOT NULL CHECK (char_length(tag) BETWEEN 1 AND 40 AND tag ~ '[^[:space:]]'),
    created_at      TIMESTAMPTZ DEFAULT NOW(),
    PRIMARY KEY (subscriber_id, tag)
);
CREATE INDEX IF NOT EXISTS idx_subscriber_tags_tag ON subscriber_tags (tag, subscriber_id);

-- 分群只保存筛选条件，不复制联系人；名称在同一用户下唯一。
CREATE TABLE IF NOT EXISTS subscriber_segments (
    id              SERIAL PRIMARY KEY,
    user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name            TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    filters         JSONB NOT NULL,
    created_at      TIMESTAMPTZ DEFAULT NOW(),
    updated_at      TIMESTAMPTZ DEFAULT NOW(),
    UNIQUE (user_id, name)
);

-- 导入记录只保存文件信息和汇总计数，删除操作员后仍保留历史记录。
CREATE TABLE IF NOT EXISTS subscriber_imports (
    id              BIGSERIAL PRIMARY KEY,
    user_id         INTEGER REFERENCES users(id) ON DELETE SET NULL,
    filename        TEXT NOT NULL,
    format          TEXT NOT NULL,
    status          TEXT NOT NULL,
    total           INTEGER DEFAULT 0,
    imported        INTEGER DEFAULT 0,
    invalid         INTEGER DEFAULT 0,
    duplicates      INTEGER DEFAULT 0,
    existing        INTEGER DEFAULT 0,
    created_at      TIMESTAMPTZ DEFAULT NOW(),
    updated_at      TIMESTAMPTZ DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_subscriber_imports_user ON subscriber_imports (user_id, id DESC);
`
