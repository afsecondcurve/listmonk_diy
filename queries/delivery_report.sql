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

-- name: delivery-center
-- 按更新时间筛选；先汇总窄列，再为当前页取消息详情。状态切换不改变其余状态的基数。
WITH scoped AS NOT MATERIALIZED (
    SELECT d.campaign_id, d.subscriber_id, d.status, d.updated_at, d.error_message, d.messenger, d.message_id
    FROM campaign_deliveries d
    WHERE ($4::int = 0 OR d.subscriber_id = $4)
        AND ($5::timestamptz IS NULL OR d.updated_at >= $5)
        AND ($6::timestamptz IS NULL OR d.updated_at < $6)
        AND ($3::text = '' OR d.messenger = $3)
), pattern AS NOT MATERIALIZED (
    -- 指定 ! 为转义符，反斜杠本身即为字面量；先转义 ! 再处理通配符。
    SELECT '%' || replace(replace(replace(lower($1::text), '!', '!!'), '%', '!%'), '_', '!_') || '%' AS term
), searched AS MATERIALIZED (
    -- 分支各自使用索引。同一快照内任务与联系人唯一确定一条记录，UNION 消除多字段命中。
    SELECT d.campaign_id, d.subscriber_id, d.status, d.updated_at, d.error_message, d.messenger
    FROM scoped d JOIN subscribers s ON s.id=d.subscriber_id CROSS JOIN pattern p
    WHERE $1 <> '' AND lower(s.email) LIKE p.term ESCAPE '!'
    UNION
    SELECT d.campaign_id, d.subscriber_id, d.status, d.updated_at, d.error_message, d.messenger
    FROM scoped d CROSS JOIN pattern p
    WHERE $1 <> '' AND lower(d.message_id) LIKE p.term ESCAPE '!'
    UNION
    SELECT d.campaign_id, d.subscriber_id, d.status, d.updated_at, d.error_message, d.messenger
    FROM scoped d JOIN campaigns c ON c.id=d.campaign_id CROSS JOIN pattern p
    WHERE $1 <> '' AND (lower(c.name) LIKE p.term ESCAPE '!' OR lower(c.subject) LIKE p.term ESCAPE '!')
), breakdown AS (
    -- 在互斥分支内聚合，无关键词时可直接利用基表的列统计及并行聚合。
    SELECT status,error_message,messenger,count(*) AS n FROM scoped WHERE $1 = '' GROUP BY status,error_message,messenger
    UNION ALL
    SELECT status,error_message,messenger,count(*) AS n FROM searched WHERE $1 <> '' GROUP BY status,error_message,messenger
), counts AS (
    SELECT status, sum(n) AS n FROM breakdown WHERE $9::text='' OR error_message=$9 GROUP BY status
), reasons AS (
    SELECT error_message,sum(n) AS n FROM breakdown
    WHERE error_message<>'' AND ($2::text='' OR status=$2) GROUP BY error_message
), channels AS (
    SELECT messenger,sum(n) AS total,coalesce(sum(n) FILTER (WHERE status='accepted'),0) AS accepted,
        coalesce(sum(n) FILTER (WHERE status='failed'),0) AS failed,coalesce(sum(n) FILTER (WHERE status='unknown'),0) AS unknown,
        coalesce(sum(n) FILTER (WHERE status='skipped'),0) AS skipped,coalesce(sum(n) FILTER (WHERE status='pending'),0) AS pending,
        coalesce(sum(n) FILTER (WHERE status='processing'),0) AS processing
    FROM breakdown WHERE ($2='' OR status=$2) AND ($9='' OR error_message=$9) GROUP BY messenger
), page_bounds AS (
    -- counts 已按原因过滤；补上状态即为当前筛选总数。尾页不足一页或越界时只取剩余条数。
    SELECT coalesce(sum(n),0)::bigint - $8::bigint AS remaining FROM counts WHERE $2='' OR status=$2
), selected AS (
    -- 无搜索时从时间索引较近的一端读取，最终 JSON 统一降序，避免跳到尾页仍跳过整表。
    (SELECT campaign_id,subscriber_id FROM scoped WHERE $1='' AND ($2='' OR status=$2) AND ($9='' OR error_message=$9)
        AND $8 <= (SELECT remaining FROM page_bounds) - $7::bigint
     ORDER BY updated_at DESC, campaign_id DESC, subscriber_id DESC LIMIT $7 OFFSET $8)
    UNION ALL
    (SELECT campaign_id,subscriber_id FROM scoped WHERE $1='' AND ($2='' OR status=$2) AND ($9='' OR error_message=$9)
        AND $8 > (SELECT remaining FROM page_bounds) - $7
     ORDER BY updated_at ASC, campaign_id ASC, subscriber_id ASC
     LIMIT (SELECT greatest(0,least($7,remaining)) FROM page_bounds)
     OFFSET (SELECT greatest(0,remaining-$7) FROM page_bounds))
    UNION ALL
    (SELECT campaign_id,subscriber_id FROM searched WHERE $1<>'' AND ($2::text='' OR status=$2) AND ($9='' OR error_message=$9)
     ORDER BY updated_at DESC, campaign_id DESC, subscriber_id DESC LIMIT $7 OFFSET $8)
    -- 互斥分支至多返回一页；显式上限避免动态 LIMIT 高估行数，导致详情关联扫描整表。
    LIMIT $7
), page AS (
    SELECT d.campaign_id,d.subscriber_id,c.name AS campaign_name,c.subject,c.status AS campaign_status,s.email,d.status,
        (SELECT json_agg(a ORDER BY a.id DESC) FROM (
            SELECT id,actor_id,action,note,previous_message_id,created_at FROM campaign_delivery_actions
            WHERE campaign_id=d.campaign_id AND subscriber_id=d.subscriber_id ORDER BY id DESC LIMIT 5
        ) a) AS actions,
        d.attempt_count,d.messenger,d.message_id,d.smtp_code,d.error_message,
        d.created_at,d.claimed_at,d.accepted_at,d.updated_at
    FROM selected JOIN campaign_deliveries d USING(campaign_id,subscriber_id)
    JOIN campaigns c ON c.id=d.campaign_id JOIN subscribers s ON s.id=d.subscriber_id
)
SELECT COALESCE((SELECT json_object_agg(status,n) FROM counts),'{}'),
       COALESCE((SELECT json_agg(page ORDER BY updated_at DESC,campaign_id DESC,subscriber_id DESC) FROM page),'[]'),
       COALESCE((SELECT json_object_agg(error_message,n) FROM reasons),'{}'),
       COALESCE((SELECT json_agg(channels ORDER BY total DESC,messenger) FROM channels),'[]');
