package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"

	"github.com/knadh/listmonk/internal/emailquality"
)

// 只在持有主调度器会话锁的实例中启动。数据库异常不记录参数或错误原文，
// 未写回的批次下次重新领取；已写回但未结束的任务也能继续收尾。
func (a *App) runQualityWorker(ctx context.Context) {
	checker := emailquality.New()
	for ctx.Err() == nil {
		worked, err := processQualityBatch(ctx, a.db, checker.Check)
		if err == nil && worked {
			continue
		}
		delay := 3 * time.Second
		if err != nil && ctx.Err() == nil {
			a.log.Print("email quality batch failed; retrying in 15s")
			delay = 15 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

type qualityWorkerDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type qualityWorkItem struct {
	ID       int                  `json:"id"`
	Result   *emailquality.Result `json:"result"`
	email    string
	evidence emailquality.Evidence
	current  bool
}

// 退信元数据可能来自原生 API，包括 source 和 5.1.1，无法证明邮箱不存在。
// 只按同一事件内明确匹配的地址计风险；无地址的历史退信不作推断。
// 普通投递无地址快照，只将联系人最后修改后领取的接受记录作为弱提示；
// 有重试地址摘要时必须匹配。通道接受不代表送达或确认。
const qualityPendingSQL = `
WITH pending AS MATERIALIZED (
    SELECT subscriber_id, email_hash FROM email_quality_items
    WHERE job_id=$1 AND checked_at IS NULL ORDER BY subscriber_id LIMIT 32
)
SELECT s.id, s.email, i.email_hash=encode(sha256(convert_to(s.email,'UTF8')),'hex'),
       e.confirmed_at IS NOT NULL, b.hard, b.soft,
       (SELECT count(*) FROM campaign_deliveries d
        WHERE d.subscriber_id=s.id AND d.status='accepted' AND d.accepted_at IS NOT NULL
          AND (d.retry_email_hash=i.email_hash OR (d.retry_email_hash='' AND d.claimed_at>=s.updated_at)))
FROM pending i JOIN subscribers s ON s.id=i.subscriber_id
LEFT JOIN subscriber_email_evidence e ON e.subscriber_id=s.id AND e.email_hash=i.email_hash
CROSS JOIN LATERAL (
    SELECT count(*) FILTER (WHERE x.type='hard') AS hard, count(*) FILTER (WHERE x.type='soft') AS soft
    FROM bounces x WHERE x.subscriber_id=s.id AND x.type IN ('hard','soft')
    AND CASE x.source
        WHEN 'ses' THEN EXISTS (
            SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(x.meta#>'{bounce,bouncedRecipients}')='array'
                THEN x.meta#>'{bounce,bouncedRecipients}' ELSE '[]'::jsonb END) r
            WHERE lower(r->>'emailAddress')=lower(s.email))
        WHEN 'sendgrid' THEN EXISTS (
            SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(x.meta)='array' THEN x.meta ELSE '[]'::jsonb END) r
            WHERE r->>'event'='bounce' AND lower(r->>'email')=lower(s.email))
        WHEN 'postmark' THEN lower(x.meta->>'Email')=lower(s.email)
        WHEN 'forwardemail' THEN lower(x.meta->>'recipient')=lower(s.email)
        WHEN 'lettermint' THEN lower(x.meta#>>'{data,recipient}')=lower(s.email)
        WHEN 'azure' THEN lower(x.meta#>>'{data,recipient}')=lower(s.email)
        ELSE lower(x.meta->>'email')=lower(s.email)
    END
) b ORDER BY s.id`

// DNS 期间不占连接、不持事务。写入时短暂共享锁定当前地址，并用 checked_at
// 条件防止并发或重试覆盖结果；已变化的地址立即过期，即使改回也不复用。
const qualityWriteSQL = `
WITH checked AS MATERIALIZED (
    SELECT s.id, encode(sha256(convert_to(s.email,'UTF8')),'hex') AS hash, r.result
    FROM jsonb_to_recordset($2::jsonb) r(id int, result jsonb) JOIN subscribers s ON s.id=r.id
    ORDER BY s.id FOR SHARE OF s
)
UPDATE email_quality_items i SET checked_at=now(),
    result=CASE WHEN c.result IS NULL OR i.email_hash<>c.hash
        THEN '{"quality":"unknown","reasons":["address_changed"]}'::jsonb ELSE c.result END,
    expires_at=now()+CASE WHEN c.result IS NULL OR i.email_hash<>c.hash THEN interval '0'
        WHEN c.result->>'quality'='unknown' THEN interval '1 hour' ELSE interval '7 days' END
FROM checked c WHERE i.job_id=$1 AND i.subscriber_id=c.id AND i.checked_at IS NULL`

func processQualityBatch(ctx context.Context, db qualityWorkerDB, check func(context.Context, string, emailquality.Evidence) emailquality.Result) (bool, error) {
	var job int64
	err := db.QueryRowContext(ctx, `SELECT id FROM email_quality_jobs WHERE finished_at IS NULL ORDER BY id LIMIT 1`).Scan(&job)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rows, err := db.QueryContext(ctx, qualityPendingSQL, job)
	if err != nil {
		return false, err
	}
	var items []qualityWorkItem
	for rows.Next() {
		var item qualityWorkItem
		e := &item.evidence
		if err := rows.Scan(&item.ID, &item.email, &item.current, &e.Confirmed, &e.Hard, &e.Soft, &e.Accepted); err != nil {
			rows.Close()
			return false, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(items) > 0 {
		err := runQualityChecks(ctx, len(items), func(i int) {
			item := &items[i]
			if item.current {
				result := qualityForStorage(check(ctx, item.email, item.evidence))
				item.Result = &result
			}
		})
		if err != nil {
			return false, err
		}
		data, err := json.Marshal(items)
		if err != nil {
			return false, err
		}
		if _, err := db.ExecContext(ctx, qualityWriteSQL, job, string(data)); err != nil {
			return false, err
		}
	}
	_, err = db.ExecContext(ctx, `UPDATE email_quality_jobs SET finished_at=now()
		WHERE id=$1 AND finished_at IS NULL AND NOT EXISTS (
			SELECT FROM email_quality_items WHERE job_id=$1 AND checked_at IS NULL)`, job)
	return true, err
}

// 只持久化固定标识及布尔值，不保存邮箱、退信原文或解析器诊断信息。
func qualityForStorage(r emailquality.Result) emailquality.Result {
	out := emailquality.Result{Role: r.Role, Free: r.Free, Disposable: r.Disposable,
		Quality: "unknown", DNS: "unknown", Reasons: []string{}}
	switch r.Quality {
	case "safe", "risky", "invalid", "unknown":
		out.Quality = r.Quality
	}
	switch r.DNS {
	case "skipped", "invalid", "reserved", "null_mx", "implicit_mx", "unknown", "mx_unresolved", "mx":
		out.DNS = r.DNS
	}
	switch r.Suggestion {
	case "gmail.com", "hotmail.com", "outlook.com", "yahoo.com", "qq.com", "163.com", "126.com":
		out.Suggestion = r.Suggestion
	}
	for _, reason := range r.Reasons {
		switch reason {
		case "invalid_syntax", "invalid_domain", "reserved_domain", "null_mx", "implicit_mx",
			"dns_unknown", "mx_unresolved", "role", "disposable", "typo", "bad_mailbox",
			"hard_bounce", "soft_bounce", "accepted", "confirmed", "unconfirmed":
			out.Reasons = append(out.Reasons, reason)
		}
	}
	return out
}

// 每批最多同时检查 4 个地址；每次启动前等待 50ms，避免慢查询释放名额后突发补发。
func runQualityChecks(ctx context.Context, n int, check func(int)) error {
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
launch:
	for i := range n {
		select {
		case <-ctx.Done():
			break launch
		case slots <- struct{}{}:
		}
		select {
		case <-ctx.Done():
			break launch
		case <-time.After(time.Second / 20):
		}
		wg.Go(func() {
			defer func() { <-slots }()
			check(i)
		})
	}
	wg.Wait()
	return ctx.Err()
}
