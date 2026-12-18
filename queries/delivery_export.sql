-- name: delivery-export
-- 与 delivery-center 共用筛选和顺序。只保留上限加一条窄键，同一快照内判断超限，避免先查数量再下载时记录变化。
WITH selected AS MATERIALIZED (
    SELECT d.campaign_id, d.subscriber_id, d.updated_at
    FROM campaign_deliveries d
    WHERE ($4::int = 0 OR d.subscriber_id = $4)
        AND ($5::timestamptz IS NULL OR d.updated_at >= $5)
        AND ($6::timestamptz IS NULL OR d.updated_at < $6)
        AND ($3::text = '' OR d.messenger = $3)
        AND ($2::text = '' OR d.status = $2)
        AND ($7::text = '' OR d.error_message = $7)
        AND ($1::text = '' OR strpos(lower(d.message_id), lower($1)) > 0
            OR EXISTS (SELECT 1 FROM subscribers s WHERE s.id=d.subscriber_id AND strpos(lower(s.email),lower($1))>0)
            OR EXISTS (SELECT 1 FROM campaigns c WHERE c.id=d.campaign_id AND
                (strpos(lower(c.name),lower($1))>0 OR strpos(lower(c.subject),lower($1))>0)))
    ORDER BY d.updated_at DESC, d.campaign_id DESC, d.subscriber_id DESC
    LIMIT ($8::int + 1)
), tally AS (
    SELECT count(*) AS n FROM selected
), details AS (
    SELECT d.campaign_id,d.subscriber_id,c.name AS campaign_name,c.subject,s.email,d.status,
        d.attempt_count,d.messenger,d.message_id,d.smtp_code,d.error_message,
        d.created_at,d.claimed_at,d.accepted_at,d.updated_at
    FROM selected JOIN campaign_deliveries d USING(campaign_id,subscriber_id)
    JOIN campaigns c ON c.id=d.campaign_id JOIN subscribers s ON s.id=d.subscriber_id
    WHERE (SELECT n FROM tally) <= $8
)
-- 空集或超限时只返回数量和空记录，其余情况逐行返回，避免整表聚合成一个 JSON。
SELECT tally.n, CASE WHEN details.campaign_id IS NOT NULL THEN row_to_json(details) END
FROM tally LEFT JOIN details ON true
ORDER BY details.updated_at DESC, details.campaign_id DESC, details.subscriber_id DESC;
