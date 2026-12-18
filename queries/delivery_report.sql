-- name: delivery-report
-- 同一快照内读取状态分布和当前页。各状态统计受邮箱搜索限制，切换状态不改变各组人数。
-- $1 任务，$2 当前邮箱字面子串，$3 状态，$4 每页条数，$5 偏移量。
WITH counts AS (
    SELECT d.status, count(*) AS n
    FROM campaign_deliveries d
    WHERE d.campaign_id = $1 AND ($2::text = '' OR EXISTS (
        SELECT 1 FROM subscribers s
        WHERE s.id = d.subscriber_id AND strpos(lower(s.email), lower($2)) > 0
    ))
    GROUP BY d.status
), page AS (
    SELECT s.email, d.status, d.attempt_count, d.messenger, d.message_id,
        d.smtp_code, d.error_message, d.created_at, d.claimed_at, d.accepted_at, d.updated_at,
        d.subscriber_id
    FROM campaign_deliveries d JOIN subscribers s ON s.id = d.subscriber_id
    WHERE d.campaign_id = $1 AND ($3::text = '' OR d.status = $3)
        AND ($2 = '' OR strpos(lower(s.email), lower($2)) > 0)
    ORDER BY d.subscriber_id
    LIMIT $4 OFFSET $5
)
SELECT c.name,
    EXISTS (SELECT 1 FROM campaign_deliveries WHERE campaign_id = $1),
    COALESCE((SELECT json_object_agg(status, n) FROM counts), '{}'),
    COALESCE((SELECT json_agg(page ORDER BY subscriber_id) FROM page), '[]')
FROM campaigns c WHERE c.id = $1;
