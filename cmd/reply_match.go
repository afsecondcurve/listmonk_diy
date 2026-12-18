package main

import (
	"context"
	"slices"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/replyimap"
	"github.com/lib/pq"
)

// 仅新增回复返回 true。无关、重复或配置已失效均跳过；数据库错误交给同步器重试。
func (a *App) recordIMAPReply(ctx context.Context, mailboxID int, revision int64, msg replyimap.Message) (bool, error) {
	return insertIMAPReply(ctx, a.db, mailboxID, revision, msg)
}

func insertIMAPReply(ctx context.Context, db sqlx.ExecerContext, mailboxID int, revision int64, msg replyimap.Message) (bool, error) {
	if (msg.Kind != "human" && msg.Kind != "auto") || msg.UID == 0 || msg.Validity == 0 || msg.From == "" || msg.ID == "" {
		return false, nil
	}
	ids := msg.References
	if msg.Parent != "" {
		ids = append([]string{msg.Parent}, ids...)
	}
	if len(ids) == 0 || slices.Contains(ids, msg.ID) {
		return false, nil
	}

	// IMAP 解析层已解码并校验主题，入库前按字符截断，不传输超长部分。
	subject := []rune(msg.Subject)
	if len(subject) > 300 {
		subject = subject[:300]
	}
	if msg.Date.IsZero() {
		msg.Date = time.Now()
	}

	// 未知父信可由 References 补足；同一线程内已记录的回复归回原信。
	// 先对所有已知原信去重判唯一，再校验邮箱和发送时地址，避免过滤掉冲突证据。
	// 配置行共享锁持有到本次写入结束，防止同步途中解绑或换配置后写入旧结果。
	res, err := db.ExecContext(ctx, `
		WITH active AS (
			SELECT mailbox_id FROM reply_imap_settings
			WHERE mailbox_id=$1 AND enabled AND revision=$2 FOR SHARE
		), refs AS (
			SELECT unnest($3::text[]) AS id
		), originals AS (
			SELECT a.message_id FROM refs JOIN reply_attempts a ON a.message_id=refs.id
			UNION
			SELECT r.original_id FROM refs JOIN campaign_replies r
			  ON r.mailbox_id=$1 AND r.reply_hash=encode(sha256(convert_to(refs.id,'UTF8')),'hex')
		)
		INSERT INTO campaign_replies(mailbox_id,original_id,reply_hash,uidvalidity,uid,kind,subject,received_at)
		SELECT a.mailbox_id,a.message_id,encode(sha256(convert_to($5::text,'UTF8')),'hex'),$6,$7,$8,$9,$10
		FROM active JOIN reply_attempts a USING (mailbox_id)
		WHERE a.message_id=(SELECT min(message_id) FROM originals HAVING count(*)=1)
		  AND a.recipient_hash=encode(sha256(convert_to(lower($4::text),'UTF8')),'hex')
		  AND NOT EXISTS (SELECT FROM reply_attempts WHERE message_id=$5)
		ON CONFLICT DO NOTHING`, mailboxID, revision, pq.Array(ids), msg.From, msg.ID,
		int64(msg.Validity), int64(msg.UID), msg.Kind, string(subject), msg.Date)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
