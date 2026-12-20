-- campaigns
-- name: create-campaign
-- This creates the campaign and inserts campaign_lists relationships.
WITH tpl AS (
    -- Select the template for the given template ID or use the default template.
    SELECT
        -- If the template is a visual template, then use it's HTML body as the campaign
        -- body and its block source as the campaign's block source,
        -- and don't set a template_id in the campaigns table, as it's essentially an
        -- HTML template body "import" during creation.
        (CASE WHEN type = 'campaign_visual' THEN NULL ELSE id END) AS id,
        (CASE WHEN type = 'campaign_visual' THEN body ELSE '' END) AS body,
        (CASE WHEN type = 'campaign_visual' THEN body_source ELSE NULL END) AS body_source,
        (CASE WHEN type = 'campaign_visual' THEN 'visual' ELSE 'richtext' END) AS content_type
    FROM templates
    WHERE
        CASE
            -- If a template ID is present, use it. If not, use the default template only if
            -- it's not a visual template.
            WHEN $14::INT IS NOT NULL THEN id = $14::INT
            ELSE $8 != 'visual' AND is_default = TRUE
        END
    LIMIT 1
),
camp AS (
    INSERT INTO campaigns (uuid, type, name, subject, from_email, body, altbody,
        content_type, send_at, headers, attribs, tags, messenger, template_id, to_send,
        max_subscriber_id, archive, archive_slug, archive_template_id, archive_meta, body_source, reply_mailbox_id)
        SELECT $1, $2, $3, $4, $5,
            -- body
            COALESCE(NULLIF($6, ''), (SELECT body FROM tpl), ''),
            $7,
            $8::content_type,
            $9, $10, $11, $12, $13,
            (SELECT id FROM tpl),
            0,
            0,
            $16, $17,
            -- archive_template_id
            $18,
            $19,
            -- body_source
            COALESCE($21, (SELECT body_source FROM tpl)), $22
        RETURNING id
),
med AS (
    INSERT INTO campaign_media (campaign_id, media_id, filename)
        (SELECT (SELECT id FROM camp), id, filename FROM media WHERE id=ANY($20::INT[]))
),
insLists AS (
    INSERT INTO campaign_lists (campaign_id, list_id, list_name)
        SELECT (SELECT id FROM camp), id, name FROM lists WHERE id=ANY($15::INT[])
)
SELECT id FROM camp;

-- name: query-campaigns
-- Here, 'lists' is returned as an aggregated JSON array from campaign_lists because
-- the list reference may have been deleted.
-- While the results are sliced using offset+limit,
-- there's a COUNT() OVER() that still returns the total result count
-- for pagination in the frontend, albeit being a field that'll repeat
-- with every resultant row.
SELECT  c.*,
        COUNT(*) OVER () AS total,
        (
            SELECT COALESCE(ARRAY_TO_JSON(ARRAY_AGG(l)), '[]') FROM (
                SELECT COALESCE(campaign_lists.list_id, 0) AS id,
                campaign_lists.list_name AS name
                FROM campaign_lists WHERE campaign_lists.campaign_id = c.id
        ) l
    ) AS lists
FROM campaigns c
WHERE ($1 = 0 OR id = $1)
    AND (CARDINALITY($2::campaign_status[]) = 0 OR status = ANY($2))
    AND (CARDINALITY($3::VARCHAR(100)[]) = 0 OR $3 <@ tags)
    AND ($4 = '' OR TO_TSVECTOR(CONCAT(name, ' ', subject)) @@ PLAINTO_TSQUERY($4) OR CONCAT(c.name, ' ', c.subject) ILIKE ('%' || $4 || '%'))
    AND ($5 = '' OR type = $5::campaign_type)
    -- Get all campaigns or filter by list IDs.
    AND (
        $6 OR EXISTS (
            SELECT 1 FROM campaign_lists WHERE campaign_id = c.id AND list_id = ANY($7::INT[])
        )
    )
ORDER BY %order% OFFSET $8 LIMIT (CASE WHEN $9 < 1 THEN NULL ELSE $9 END);

-- name: get-campaign
SELECT campaigns.*,
    ARRAY(SELECT lists.uuid FROM campaign_lists JOIN lists ON lists.id = campaign_lists.list_id
          WHERE campaign_lists.campaign_id = campaigns.id ORDER BY lists.id) AS list_uuids,
    COALESCE(templates.body, (SELECT body FROM templates WHERE is_default = true LIMIT 1), '') AS template_body
    FROM campaigns
    LEFT JOIN templates ON (
        CASE WHEN $4 = 'default' THEN templates.id = campaigns.template_id
        ELSE templates.id = campaigns.archive_template_id END
    )
    WHERE CASE
            WHEN $1 > 0 THEN campaigns.id = $1
            WHEN $3 != '' THEN campaigns.archive_slug = $3
            ELSE uuid = $2
          END;

-- name: get-archived-campaigns
SELECT COUNT(*) OVER () AS total, campaigns.*,
    ARRAY(SELECT lists.uuid FROM campaign_lists JOIN lists ON lists.id = campaign_lists.list_id
          WHERE campaign_lists.campaign_id = campaigns.id ORDER BY lists.id) AS list_uuids,
    COALESCE(templates.body, (SELECT body FROM templates WHERE is_default = true LIMIT 1), '') AS template_body
    FROM campaigns
    LEFT JOIN templates ON (
        CASE WHEN $3 = 'default' THEN templates.id = campaigns.template_id
        ELSE templates.id = campaigns.archive_template_id END
    )
    WHERE campaigns.archive=true AND campaigns.type='regular' AND campaigns.status=ANY('{running, paused, finished}')
    AND ($4 = '' OR EXISTS (
        SELECT 1 FROM campaign_lists
        JOIN lists ON lists.id = campaign_lists.list_id
        WHERE campaign_lists.campaign_id = campaigns.id AND lists.uuid = NULLIF($4, '')::UUID AND lists.type = 'public'
    ))
    ORDER by campaigns.started_at DESC NULLS LAST, campaigns.id DESC OFFSET $1 LIMIT $2;

-- name: get-campaign-stats
-- This query is used to lazy load campaign stats (views, counts, list of lists) given a list of campaign IDs.
-- The query returns results in the same order as the given campaign IDs, and for non-existent campaign IDs,
-- the query still returns a row with 0 values. Thus, for lazy loading, the application simply iterate on the results in
-- the same order as the list of campaigns it would've queried and attach the results.
WITH lists AS (
    SELECT campaign_id, JSON_AGG(JSON_BUILD_OBJECT('id', list_id, 'name', list_name)) AS lists FROM campaign_lists
    WHERE campaign_id = ANY($1) GROUP BY campaign_id
),
media AS (
    SELECT campaign_id, JSON_AGG(JSON_BUILD_OBJECT('id', media_id, 'filename', filename)) AS media FROM campaign_media
    WHERE campaign_id = ANY($1) GROUP BY campaign_id
),
views AS (
    SELECT campaign_id, COUNT(campaign_id) as num FROM campaign_views
    WHERE campaign_id = ANY($1)
    GROUP BY campaign_id
),
clicks AS (
    SELECT campaign_id, COUNT(campaign_id) as num FROM link_clicks
    WHERE campaign_id = ANY($1)
    GROUP BY campaign_id
),
bounces AS (
    SELECT campaign_id, COUNT(campaign_id) as num FROM bounces
    WHERE campaign_id = ANY($1)
    GROUP BY campaign_id
)
SELECT id as campaign_id,
    COALESCE(v.num, 0) AS views,
    COALESCE(c.num, 0) AS clicks,
    COALESCE(b.num, 0) AS bounces,
    COALESCE(l.lists, '[]') AS lists,
    COALESCE(m.media, '[]') AS media
FROM (SELECT id FROM UNNEST($1) AS id) x
LEFT JOIN lists AS l ON (l.campaign_id = id)
LEFT JOIN media AS m ON (m.campaign_id = id)
LEFT JOIN views AS v ON (v.campaign_id = id)
LEFT JOIN clicks AS c ON (c.campaign_id = id)
LEFT JOIN bounces AS b ON (b.campaign_id = id)
ORDER BY ARRAY_POSITION($1, id);

-- name: get-campaign-for-preview
SELECT campaigns.*, COALESCE(templates.body, '') AS template_body,
ARRAY(SELECT lists.uuid FROM campaign_lists JOIN lists ON lists.id = campaign_lists.list_id
      WHERE campaign_lists.campaign_id = campaigns.id ORDER BY lists.id) AS list_uuids,
(
	SELECT COALESCE(ARRAY_TO_JSON(ARRAY_AGG(l)), '[]') FROM (
		SELECT COALESCE(campaign_lists.list_id, 0) AS id,
        campaign_lists.list_name AS name
        FROM campaign_lists WHERE campaign_lists.campaign_id = campaigns.id
	) l
) AS lists
FROM campaigns
LEFT JOIN templates ON (templates.id = (CASE WHEN $2=0 THEN campaigns.template_id ELSE $2 END))
WHERE campaigns.id = $1;

-- name: get-campaign-status
SELECT id, status, to_send, sent, started_at, updated_at FROM campaigns
WHERE status=$1
    AND (
        $2 OR EXISTS (
            SELECT 1 FROM campaign_lists WHERE campaign_id = campaigns.id AND list_id = ANY($3::INT[])
        )
    );

-- name: campaign-has-lists
-- Checks for a permitted list; $3 requires all remaining lists to be permitted.
SELECT EXISTS (
    SELECT TRUE FROM campaign_lists WHERE campaign_id = $1 AND list_id = ANY($2::INT[])
) AND (NOT $3 OR NOT EXISTS (
    SELECT 1 FROM campaign_lists WHERE campaign_id = $1 AND NOT (list_id = ANY($2::INT[]))
));

-- name: campaign-audience
-- 只读预估：与 next-campaigns 和 next-campaign-subscribers 的首次领取规则保持一致。
SELECT COUNT(DISTINCT sl.subscriber_id)
FROM subscriber_lists sl
JOIN lists l ON l.id = sl.list_id
JOIN subscribers s ON s.id = sl.subscriber_id
WHERE sl.list_id = ANY($1::INT[]) AND s.status = 'enabled'
    AND CASE
        WHEN $2 = 'optin' THEN sl.status = 'unconfirmed' AND l.optin = 'double'
        WHEN l.optin = 'double' THEN sl.status = 'confirmed'
        ELSE sl.status != 'unsubscribed'
    END;

-- name: next-campaigns
-- 首次扫描冻结名单；旧版启动过的任务没有可信的逐封检查点，隔离等待人工核对。
WITH legacy AS (
    UPDATE campaigns SET status='paused', updated_at=NOW()
    WHERE NOT delivery_initialized AND (started_at IS NOT NULL OR sent>0 OR last_subscriber_id>0)
        AND status IN ('running','scheduled')
    RETURNING id
), invalid AS (
    -- Scheduled campaigns with no valid lists, force-switch to draft.
    UPDATE campaigns SET status = 'draft', updated_at = NOW()
    WHERE status = 'scheduled' AND NOT(id = ANY($1::INT[]))
        AND NOT EXISTS (SELECT 1 FROM legacy WHERE legacy.id=campaigns.id)
        AND NOT EXISTS (SELECT 1 FROM campaign_lists WHERE campaign_id = campaigns.id AND list_id IS NOT NULL)
    RETURNING id
),
camps AS (
    -- Get all running campaigns and their template bodies (if the template's deleted, the default template body instead)
    SELECT campaigns.*, COALESCE(templates.body, (SELECT body FROM templates WHERE is_default = true LIMIT 1), '') AS template_body
    FROM campaigns
    LEFT JOIN templates ON (templates.id = campaigns.template_id)
    WHERE (status='running' OR (
        status='scheduled' AND NOW() >= campaigns.send_at
        AND NOT EXISTS (SELECT 1 FROM invalid WHERE invalid.id = campaigns.id)
    ))
    AND NOT(campaigns.id = ANY($1::INT[]))
    AND NOT EXISTS (SELECT 1 FROM legacy WHERE legacy.id=campaigns.id)
    FOR UPDATE OF campaigns SKIP LOCKED
),
campLists AS (
    -- Get the list_ids and their optin statuses for the campaigns found in the previous step.
    SELECT lists.id AS list_id, campaign_id, optin FROM lists
    INNER JOIN campaign_lists ON (campaign_lists.list_id = lists.id)
    WHERE campaign_lists.campaign_id = ANY(SELECT id FROM camps)
),
campMedia AS (
    -- Get the list_ids and their optin statuses for the campaigns found in the previous step.
    SELECT campaign_id, ARRAY_AGG(campaign_media.media_id)::INT[] AS media_id FROM campaign_media
    WHERE campaign_id = ANY(SELECT id FROM camps) AND media_id IS NOT NULL
    GROUP BY campaign_id
),
recipients AS (
    INSERT INTO campaign_deliveries (campaign_id,subscriber_id,messenger)
    SELECT DISTINCT camps.id, sl.subscriber_id, camps.messenger
    FROM camps
    JOIN campLists cl ON cl.campaign_id = camps.id
    JOIN subscriber_lists sl ON sl.list_id = cl.list_id
        AND (
            CASE
                WHEN camps.type = 'optin' THEN sl.status = 'unconfirmed' AND cl.optin = 'double'
                WHEN cl.optin = 'double' THEN sl.status = 'confirmed'
                ELSE sl.status != 'unsubscribed'
            END
        )
    JOIN subscribers s ON (s.id = sl.subscriber_id AND s.status = 'enabled')
    WHERE NOT camps.delivery_initialized
    ON CONFLICT (campaign_id,subscriber_id) DO NOTHING
    RETURNING campaign_id,subscriber_id
),
counts AS (
    SELECT campaign_id, COUNT(*) AS n, MAX(subscriber_id) AS last_id
    FROM recipients GROUP BY campaign_id
),
u AS (
    UPDATE campaigns AS ca
    SET to_send = CASE WHEN ca.delivery_initialized THEN ca.to_send ELSE ca.sent + COALESCE(co.n,0) END,
        status = 'running', delivery_initialized = true,
        max_subscriber_id = COALESCE(co.last_id,ca.max_subscriber_id),
        started_at=COALESCE(ca.started_at,NOW())
    FROM camps c LEFT JOIN counts co ON co.campaign_id=c.id
    WHERE ca.id = c.id
    RETURNING ca.*
)
SELECT u.*, camps.template_body, campMedia.media_id,
    ARRAY(SELECT lists.uuid FROM campaign_lists JOIN lists ON lists.id = campaign_lists.list_id
          WHERE campaign_lists.campaign_id = camps.id ORDER BY lists.id) AS list_uuids
FROM camps JOIN u ON u.id=camps.id LEFT JOIN campMedia ON (campMedia.campaign_id = camps.id);

-- name: get-campaign-analytics-unique-counts
WITH uniqIDs AS (
    SELECT DISTINCT ON(subscriber_id, campaign_id) subscriber_id, campaign_id, DATE_TRUNC($4::TEXT, created_at) AS "timestamp"
    FROM %s
    WHERE campaign_id=ANY($1) AND created_at >= $2 AND created_at <= $3
        AND subscriber_id IS NOT NULL
    ORDER BY subscriber_id, campaign_id, "timestamp"
)
SELECT COUNT(*) AS "count", campaign_id, "timestamp"
    FROM uniqIDs GROUP BY campaign_id, "timestamp" ORDER BY "timestamp" ASC;

-- name: get-campaign-analytics-counts
-- raw: true
SELECT campaign_id, COUNT(*) AS "count", DATE_TRUNC($4::TEXT, created_at) AS "timestamp"
    FROM %s
    WHERE campaign_id=ANY($1) AND created_at >= $2 AND created_at <= $3
    GROUP BY campaign_id, "timestamp" ORDER BY "timestamp" ASC;

-- name: get-campaign-bounce-counts
SELECT campaign_id, COUNT(*) AS "count", DATE_TRUNC($4::TEXT, created_at) AS "timestamp"
    FROM bounces
    WHERE campaign_id=ANY($1) AND created_at >= $2 AND created_at <= $3
    GROUP BY campaign_id, "timestamp" ORDER BY "timestamp" ASC;

-- name: get-campaign-link-counts
-- raw: true
-- %s = * or DISTINCT subscriber_id (prepared based on based on individual tracking=on/off). Prepared on boot.
SELECT COUNT(%s) AS "count", url
    FROM link_clicks
    LEFT JOIN links ON (link_clicks.link_id = links.id)
    WHERE campaign_id=ANY($1) AND link_clicks.created_at >= $2 AND link_clicks.created_at <= $3
    GROUP BY links.url ORDER BY "count" DESC LIMIT 50;

-- name: export-campaign-views
SELECT campaign_views.campaign_id,
       COALESCE(campaigns.uuid::TEXT, '') AS campaign_uuid,
       COALESCE(campaigns.name, '') AS campaign_name,
       COALESCE(campaign_views.subscriber_id, 0) AS subscriber_id,
       COALESCE(subscribers.uuid::TEXT, '') AS subscriber_uuid,
       COALESCE(subscribers.email, '') AS email,
       COALESCE(subscribers.name, '') AS subscriber_name,
       campaign_views.created_at
    FROM campaign_views
    LEFT JOIN campaigns ON (campaigns.id = campaign_views.campaign_id)
    LEFT JOIN subscribers ON (subscribers.id = campaign_views.subscriber_id)
    WHERE campaign_views.created_at >= $1
    ORDER BY campaign_views.id ASC LIMIT $2 OFFSET $3;

-- name: export-campaign-link-clicks
SELECT COALESCE(link_clicks.campaign_id, 0) AS campaign_id,
       COALESCE(campaigns.uuid::TEXT, '') AS campaign_uuid,
       COALESCE(campaigns.name, '') AS campaign_name,
       COALESCE(link_clicks.subscriber_id, 0) AS subscriber_id,
       COALESCE(subscribers.uuid::TEXT, '') AS subscriber_uuid,
       COALESCE(subscribers.email, '') AS email,
       COALESCE(subscribers.name, '') AS subscriber_name,
       links.url, link_clicks.created_at
    FROM link_clicks
    LEFT JOIN campaigns ON (campaigns.id = link_clicks.campaign_id)
    LEFT JOIN links ON (links.id = link_clicks.link_id)
    LEFT JOIN subscribers ON (subscribers.id = link_clicks.subscriber_id)
    WHERE link_clicks.created_at >= $1
    ORDER BY link_clicks.id ASC LIMIT $2 OFFSET $3;

-- name: next-campaign-subscribers
-- 内存游标只负责一次运行内的翻页，不能代替投递状态；随信附带名单订阅供模板使用（.Subscriber.Lists）。
SELECT s.*, COALESCE(subLists.lists, '[]') AS lists
FROM campaign_deliveries d JOIN subscribers s ON s.id=d.subscriber_id
LEFT JOIN LATERAL (
    SELECT JSON_AGG(JSON_BUILD_OBJECT(
        'id', l.id, 'name', l.name, 'type', l.type, 'optin', l.optin,
        'subscription_status', sl.status,
        'subscription_created_at', sl.created_at,
        'subscription_updated_at', sl.updated_at
    ) ORDER BY sl.created_at, sl.list_id) AS lists
    FROM subscriber_lists sl
    JOIN lists l ON (l.id = sl.list_id)
    WHERE sl.subscriber_id = s.id
) subLists ON TRUE
WHERE d.campaign_id=$1 AND d.status='pending' AND d.subscriber_id>$2
    AND EXISTS (SELECT 1 FROM campaigns WHERE id=$1 AND status='running')
ORDER BY d.subscriber_id LIMIT $3;

-- name: claim-delivery
-- 提交前原子领取，按实际地址和当前订阅再检查一次。暂停时不消耗待处理记录。
WITH candidate AS (
    SELECT c.id, c.messenger, c.reply_mailbox_id, c.headers, EXISTS (
        SELECT 1 FROM subscribers s JOIN subscriber_lists sl ON s.id=sl.subscriber_id
        JOIN lists l ON l.id=sl.list_id JOIN campaign_lists cl ON cl.list_id=l.id
        WHERE cl.campaign_id=c.id AND s.id=$2 AND s.status='enabled' AND s.email=$3
          AND CASE WHEN c.type='optin' THEN l.optin='double' AND sl.status='unconfirmed'
                   WHEN l.optin='double' THEN sl.status='confirmed' ELSE sl.status!='unsubscribed' END
    ) AND (d.retry_email_hash='' OR d.retry_email_hash=encode(sha256(convert_to($3::text,'UTF8')),'hex')) AS eligible
    FROM campaigns c JOIN campaign_deliveries d ON d.campaign_id=c.id AND d.subscriber_id=$2
    WHERE c.id=$1 AND c.status='running' FOR SHARE OF c
), claimed AS (
    UPDATE campaign_deliveries d SET
        status=CASE WHEN NOT c.eligible THEN 'skipped' WHEN $5::text<>'' THEN 'failed' ELSE 'processing' END,
        error_message=CASE WHEN NOT c.eligible THEN 'ineligible' ELSE $5 END,
        attempt_count=d.attempt_count + CASE WHEN c.eligible AND $5='' THEN 1 ELSE 0 END,
        messenger=c.messenger, message_id=CASE WHEN c.eligible THEN $4 ELSE '' END,
        claimed_at=NOW(),updated_at=NOW()
    FROM candidate c WHERE d.campaign_id=c.id AND d.subscriber_id=$2 AND d.status='pending'
    RETURNING d.status,d.campaign_id,d.subscriber_id,d.message_id,d.attempt_count,c.reply_mailbox_id,c.headers
), recorded AS (
    -- 正式 SMTP 领取才带消息 ID。只按任务绑定的主键关联，复核唯一回复头，重试追加而不覆盖历史。
    INSERT INTO reply_attempts(message_id,mailbox_id,campaign_id,subscriber_id,recipient_hash,attempt)
    SELECT d.message_id,m.id,d.campaign_id,d.subscriber_id,
        encode(sha256(convert_to(lower($3::text),'UTF8')),'hex'),d.attempt_count
    FROM claimed d JOIN user_reply_mailboxes m ON m.id=d.reply_mailbox_id
    WHERE d.status='processing' AND d.message_id<>'' AND ARRAY(
        SELECT h.value FROM jsonb_array_elements(d.headers) g(item)
        CROSS JOIN LATERAL jsonb_each_text(CASE WHEN jsonb_typeof(g.item)='object' THEN g.item ELSE '{}'::jsonb END) h
        WHERE lower(btrim(h.key))='reply-to'
    ) = ARRAY[m.email]
)
SELECT status FROM claimed;

-- name: delivery-action
-- 先锁定已结束任务，再锁定目标记录；原始版本和确认地址均须匹配。
WITH locked AS MATERIALIZED (
    SELECT id,type FROM campaigns WHERE id=$1 AND delivery_initialized AND status='finished' FOR UPDATE
), target AS MATERIALIZED (
    SELECT d.* FROM locked c JOIN campaign_deliveries d ON d.campaign_id=c.id
    JOIN subscribers s ON s.id=d.subscriber_id
    WHERE d.subscriber_id=$2 AND d.updated_at=$4::timestamptz AND s.email=$5
    AND ((d.status='unknown' AND $3 IN ('mark_accepted','mark_failed')) OR (
        $3='retry' AND d.status='failed' AND d.error_message IN ('smtp_rejected','render_failed','manual_failed')
        AND s.status='enabled' AND NOT EXISTS (
            SELECT 1 FROM campaign_deliveries WHERE campaign_id=c.id AND status IN ('pending','processing')
        ) AND EXISTS (
            SELECT 1 FROM subscriber_lists sl JOIN lists l ON l.id=sl.list_id
            JOIN campaign_lists cl ON cl.list_id=l.id AND cl.campaign_id=c.id
            WHERE sl.subscriber_id=s.id AND CASE WHEN c.type='optin' THEN l.optin='double' AND sl.status='unconfirmed'
                WHEN l.optin='double' THEN sl.status='confirmed' ELSE sl.status!='unsubscribed' END
        )
    )) FOR UPDATE OF d
), audit AS (
    INSERT INTO campaign_delivery_actions(campaign_id,subscriber_id,action,actor_id,note,previous_status,
        previous_message_id,previous_error,previous_smtp_code,previous_attempt_count,previous_updated_at)
    SELECT campaign_id,subscriber_id,$3,$6,$7,status,message_id,error_message,smtp_code,attempt_count,updated_at FROM target
    RETURNING campaign_id,subscriber_id
), changed AS (
    UPDATE campaign_deliveries d SET
        status=CASE $3 WHEN 'retry' THEN 'pending' WHEN 'mark_accepted' THEN 'accepted' ELSE 'failed' END,
        error_message=CASE $3 WHEN 'retry' THEN '' WHEN 'mark_accepted' THEN 'manual_accepted' ELSE 'manual_failed' END,
        smtp_code=NULL, accepted_at=NULL, updated_at=clock_timestamp(),
        retry_email_hash=CASE WHEN $3='retry' THEN encode(sha256(convert_to($5::text,'UTF8')),'hex') ELSE '' END,
        message_id=CASE WHEN $3='retry' THEN '' ELSE d.message_id END,
        claimed_at=CASE WHEN $3='retry' THEN NULL ELSE d.claimed_at END
    FROM audit a WHERE d.campaign_id=a.campaign_id AND d.subscriber_id=a.subscriber_id RETURNING d.campaign_id
), summary AS (
    UPDATE campaigns c SET sent=sent+CASE WHEN $3='mark_accepted' THEN 1 ELSE 0 END,
        status=CASE WHEN $3='retry' THEN 'running' ELSE c.status END,updated_at=clock_timestamp()
    FROM changed WHERE c.id=changed.campaign_id RETURNING c.id
)
SELECT count(*) FROM summary;

-- name: finish-delivery
-- 结果和累计发送量同一语句提交；重复完成不重复计数。
WITH done AS (
    UPDATE campaign_deliveries SET status=$3, smtp_code=NULLIF($4::int,0), error_message=$5,
        accepted_at=CASE WHEN $3='accepted' THEN NOW() END,updated_at=NOW()
    WHERE campaign_id=$1 AND subscriber_id=$2 AND status='processing'
    RETURNING campaign_id,status
), counted AS (
    UPDATE campaigns SET sent=sent+1,updated_at=NOW() FROM done
    WHERE campaigns.id=done.campaign_id AND done.status='accepted'
)
SELECT COUNT(*) FROM done;

-- name: recover-deliveries
-- 启动时或本任务的全部工作线程已结束后执行。结果不明时禁止自动重投。
UPDATE campaign_deliveries SET status='unknown', error_message='interrupted', updated_at=NOW()
WHERE status='processing' AND ($1::int=0 OR campaign_id=$1);

-- name: delete-campaign-views
DELETE FROM campaign_views WHERE created_at < $1;

-- name: delete-campaign-link-clicks
DELETE FROM link_clicks WHERE created_at < $1;

-- name: get-one-campaign-subscriber
SELECT * FROM subscribers
LEFT JOIN subscriber_lists ON (subscribers.id = subscriber_lists.subscriber_id AND subscriber_lists.status != 'unsubscribed')
WHERE subscriber_lists.list_id=ANY(
    SELECT list_id FROM campaign_lists where campaign_id=$1 AND list_id IS NOT NULL
)
ORDER BY RANDOM() LIMIT 1;

-- name: update-campaign
WITH camp AS (
    UPDATE campaigns SET
        name=$2,
        subject=$3,
        from_email=$4,
        body=$5,
        altbody=(CASE WHEN $6 = '' THEN NULL ELSE $6 END),
        content_type=$7::content_type,
        send_at=$8::TIMESTAMP WITH TIME ZONE,
        status=(
            CASE
                WHEN status = 'scheduled' AND $8 IS NULL THEN 'draft'
                ELSE status
            END
        ),
        headers=$9,
        attribs=$10,
        tags=$11::VARCHAR(100)[],
        messenger=$12,
        -- template_id shouldn't be saved for visual campaigns.
        template_id=(CASE WHEN $7::content_type = 'visual' THEN NULL ELSE $13::INT END),
        archive=$15,
        archive_slug=$16,
        archive_template_id=(CASE WHEN $7::content_type = 'visual' THEN NULL ELSE $17::INT END),
        archive_meta=$18,
        body_source=$20,
        reply_mailbox_id=$21,
        updated_at=NOW()
    WHERE id = $1 AND status IN ('draft','paused','scheduled') AND (
        NOT delivery_initialized OR ARRAY(
            SELECT list_id FROM campaign_lists WHERE campaign_id=$1 AND list_id IS NOT NULL ORDER BY list_id
        ) = ARRAY(SELECT DISTINCT id FROM unnest($14::int[]) AS ids(id) ORDER BY id)
    ) RETURNING id
),
clists AS (
    -- Reset list relationships
    DELETE FROM campaign_lists WHERE campaign_id = (SELECT id FROM camp) AND (list_id IS NULL OR NOT(list_id = ANY($14)))
),
med AS (
    DELETE FROM campaign_media WHERE campaign_id = (SELECT id FROM camp)
    AND ( media_id IS NULL or NOT(media_id = ANY($19))) RETURNING media_id
),
medi AS (
    INSERT INTO campaign_media (campaign_id, media_id, filename)
        (SELECT camp.id, media.id, media.filename FROM media CROSS JOIN camp WHERE media.id=ANY($19::INT[]))
        ON CONFLICT (campaign_id, media_id) DO NOTHING
)
, selected_lists AS (
    INSERT INTO campaign_lists (campaign_id, list_id, list_name)
        SELECT camp.id, lists.id, lists.name FROM lists CROSS JOIN camp WHERE lists.id=ANY($14::INT[])
        ON CONFLICT (campaign_id, list_id) DO UPDATE SET list_name = EXCLUDED.list_name
)
SELECT id FROM camp;

-- name: update-campaign-status
WITH cancelled AS (
    UPDATE campaign_deliveries SET status='skipped',error_message='cancelled',updated_at=NOW()
    WHERE campaign_id=$1 AND $2='cancelled' AND status='pending'
)
UPDATE campaigns SET
    status=(
        CASE
            WHEN send_at IS NOT NULL AND $2 = 'running' THEN 'scheduled'
            ELSE $2::campaign_status
        END
    ),
    updated_at=NOW()
WHERE id=$1
    AND ($2 <> 'paused' OR status='running')
    AND ($2 <> 'finished' OR (status='running' AND NOT EXISTS (
        SELECT 1 FROM campaign_deliveries WHERE campaign_id=$1 AND status IN ('pending','processing')
    )))
    AND ($2 NOT IN ('running','scheduled') OR delivery_initialized OR
        (started_at IS NULL AND sent=0 AND last_subscriber_id=0))
    AND ($2 NOT IN ('running', 'scheduled') OR EXISTS (
        SELECT 1 FROM campaign_lists WHERE campaign_id = campaigns.id AND list_id IS NOT NULL
    )
);

-- name: update-campaign-archive
UPDATE campaigns SET
    archive=$2,
    archive_slug=(CASE WHEN $3::TEXT = '' THEN NULL ELSE $3 END),
    archive_template_id=(CASE WHEN $4 > 0 THEN $4 ELSE archive_template_id END),
    archive_meta=(CASE WHEN $5::TEXT != '' THEN $5::JSONB ELSE archive_meta END),
    updated_at=NOW()
    WHERE id=$1;

-- name: delete-campaign
DELETE FROM campaigns WHERE id=$1;

-- name: delete-campaigns
DELETE FROM campaigns c
WHERE (
    CASE
        WHEN CARDINALITY($1::INT[]) > 0 THEN id = ANY($1)
        ELSE ($2 = '' OR TO_TSVECTOR(CONCAT(name, ' ', subject)) @@ PLAINTO_TSQUERY($2) OR CONCAT(c.name, ' ', c.subject) ILIKE ('%' || $2 || '%'))
            AND (COALESCE(CARDINALITY($5::campaign_status[]), 0) = 0 OR status = ANY($5))
            AND (COALESCE(CARDINALITY($6::VARCHAR(100)[]), 0) = 0 OR $6 <@ tags)
            AND ($7 = '' OR type = $7::campaign_type)
    END
)
-- Get all campaigns or filter by permitted list IDs.
AND (
    $3 OR (EXISTS (
        SELECT 1 FROM campaign_lists WHERE campaign_id = c.id AND list_id = ANY($4::INT[])
    ) AND NOT EXISTS (
        SELECT 1 FROM campaign_lists WHERE campaign_id = c.id AND NOT (list_id = ANY($4::INT[]))
    ))
);

-- name: register-campaign-view
WITH view AS (
    SELECT campaigns.id as campaign_id, subscribers.id AS subscriber_id FROM campaigns
    LEFT JOIN subscribers ON (CASE WHEN $2::TEXT != '' THEN subscribers.uuid = $2::UUID ELSE FALSE END)
    WHERE campaigns.uuid = $1
)
INSERT INTO campaign_views (campaign_id, subscriber_id)
    VALUES((SELECT campaign_id FROM view), (SELECT subscriber_id FROM view));

-- name: get-campaign-analytics-items
SELECT id, name, sent FROM campaigns c
WHERE id = ANY($1::INT[]) AND ($2 OR EXISTS (
    SELECT 1 FROM campaign_lists WHERE campaign_id = c.id AND list_id = ANY($3::INT[])
))
ORDER BY ARRAY_POSITION($1::INT[], id);


-- name: get-campaign-activity
WITH events AS (
    SELECT subscriber_id, 'views' AS type, created_at FROM campaign_views
        WHERE campaign_id = ANY($1::INT[]) AND created_at BETWEEN $2 AND $3 AND subscriber_id IS NOT NULL
    UNION ALL
    SELECT subscriber_id, 'clicks', created_at FROM link_clicks
        WHERE campaign_id = ANY($1::INT[]) AND created_at BETWEEN $2 AND $3 AND subscriber_id IS NOT NULL
)
SELECT s.id, s.email, s.name,
    COUNT(*) FILTER (WHERE e.type = 'views') AS views,
    COUNT(*) FILTER (WHERE e.type = 'clicks') AS clicks,
    MAX(e.created_at) AS last_activity, COUNT(*) OVER() AS total
FROM events e JOIN subscribers s ON s.id = e.subscriber_id
    WHERE ($4 OR EXISTS (
        SELECT 1 FROM subscriber_lists WHERE subscriber_id = s.id AND list_id = ANY($5::INT[])
    ))
    GROUP BY s.id ORDER BY clicks DESC, views DESC, last_activity DESC, s.id
    OFFSET $6 LIMIT $7;

-- name: get-campaign-activity-events
WITH events AS (
    SELECT id, campaign_id, 'views' AS type, '' AS url, created_at
        FROM campaign_views
        WHERE campaign_id = ANY($1::INT[]) AND created_at BETWEEN $2 AND $3 AND subscriber_id = $4
    UNION ALL
    SELECT lc.id, lc.campaign_id, 'clicks', l.url, lc.created_at
        FROM link_clicks lc JOIN links l ON l.id = lc.link_id
        WHERE lc.campaign_id = ANY($1::INT[]) AND lc.created_at BETWEEN $2 AND $3 AND lc.subscriber_id = $4
)
SELECT c.id AS campaign_id, c.name AS campaign, c.subject AS campaign_subject,
    e.type, e.url, e.created_at, COUNT(*) OVER() AS total
    FROM events e JOIN campaigns c ON c.id = e.campaign_id
    ORDER BY e.created_at DESC, e.type, e.id DESC
    OFFSET $5 LIMIT $6;

-- name: preview-subscribers
-- 搜索和单条渲染共用交集。只允许已保存的任务名单，编辑中移除的名单也应排除。
WITH targets AS (
    SELECT cl.list_id FROM campaign_lists cl
    WHERE cl.campaign_id=$1 AND cl.list_id IS NOT NULL
      AND ($2::boolean OR cl.list_id=ANY($3::int[]))
      AND ($4::int[] IS NULL OR cl.list_id=ANY($4))
), candidates AS (
    SELECT s.id, s.name, s.email, s.status,
           CASE WHEN $5::int>0 THEN s.attribs ELSE '{}'::jsonb END AS attribs
    FROM subscribers s
    WHERE ($5=0 OR s.id=$5) AND s.id>$6
      AND ($7='' OR s.name ~* ('***=' || $7) OR s.email ~* ('***=' || $7))
      AND EXISTS (SELECT 1 FROM subscriber_lists sl JOIN targets t ON t.list_id=sl.list_id WHERE sl.subscriber_id=s.id)
    ORDER BY s.id LIMIT 11
)
SELECT s.*, (
    SELECT json_agg(json_build_object('id', l.id, 'name', l.name, 'type', l.type, 'optin', l.optin,
        'subscription_status', sl.status, 'subscription_created_at', sl.created_at, 'subscription_updated_at', sl.updated_at)
        ORDER BY sl.created_at,sl.list_id)
    FROM subscriber_lists sl JOIN lists l ON l.id=sl.list_id JOIN targets t ON t.list_id=l.id
    WHERE sl.subscriber_id=s.id
) AS lists
FROM candidates s ORDER BY s.id;
