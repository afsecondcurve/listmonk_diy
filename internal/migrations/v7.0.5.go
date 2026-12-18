package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V7_0_5 新增个人回复地址，不修改已有邮件任务。
func V7_0_5(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf, _ *log.Logger) error {
	_, err := db.Exec(replyMailboxDDL)
	return err
}

const replyMailboxDDL = `
-- 仅保存各账号的回复地址，不保存邮箱凭据。部分唯一索引保证每个账号至多一个默认地址。
CREATE TABLE IF NOT EXISTS user_reply_mailboxes (
    id              SERIAL PRIMARY KEY,
    user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email           TEXT NOT NULL,
    is_default      BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (user_id, email)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_user_reply_mailboxes_default ON user_reply_mailboxes (user_id) WHERE is_default;
`
