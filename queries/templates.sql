-- templates
-- name: get-templates
-- Only if the second param ($2 - noBody) is true, body and body_source is returned.
SELECT id, version, name, type, subject,
    (CASE WHEN $2 = false THEN body ELSE '' END) as body,
    (CASE WHEN $2 = false THEN body_source ELSE NULL END) as body_source,
    is_default, created_at, updated_at
    FROM templates WHERE ($1 = 0 OR id = $1) AND ($3 = '' OR type = $3::template_type)
    AND ($4 = '' OR TO_TSVECTOR(name) @@ PLAINTO_TSQUERY($4) OR name ILIKE ('%' || $4 || '%'))
    ORDER BY %order%;

-- name: create-template
-- 创建和首个快照同一条语句提交，系统初始模板没有操作者。
WITH saved AS (
    INSERT INTO templates(name, type, subject, body, body_source)
    VALUES($1, $2, $3, $4, $5) RETURNING *
)
INSERT INTO template_versions(template_id, version, name, type, subject, body, body_source, created_by, note)
SELECT id, version, name, type, subject, body, body_source, $6, $7 FROM saved
RETURNING template_id;

-- name: update-template
-- 并发更新时最多一方能匹配旧版本；快照插入失败则整条语句回滚。
WITH saved AS (
    UPDATE templates SET name=$2, subject=$3, body=$4, body_source=$5, version=version+1, updated_at=NOW()
    WHERE id=$1 AND version=$6 RETURNING *
), snapshot AS (
    INSERT INTO template_versions(template_id, version, name, type, subject, body, body_source, created_by, note, restored_from)
    SELECT id, version, name, type, subject, body, body_source, $7, $8, NULLIF($9::int,0) FROM saved
)
SELECT * FROM saved;

-- name: template-versions
SELECT v.version, v.created_at, v.note, v.restored_from, v.created_by,
       CASE WHEN $3 THEN COALESCE(u.name,'') ELSE '' END AS author
FROM template_versions v LEFT JOIN users u ON u.id=v.created_by
WHERE v.template_id=$1 AND ($2::int=0 OR v.version<$2)
ORDER BY v.version DESC LIMIT 21;

-- name: template-version
SELECT template_id AS id, version, name, type, subject, body, body_source, created_at
FROM template_versions WHERE template_id=$1 AND version=$2;

-- name: template-impact
-- 仅统计有权看到的直接引用，不向模板管理员泄露无权访问的任务。
WITH visible AS (
    SELECT c.id, c.name, c.status
    FROM campaigns c
    WHERE (c.template_id=$1 OR c.archive_template_id=$1)
      AND ($2::boolean OR EXISTS (SELECT FROM campaign_lists WHERE campaign_id=c.id AND list_id=ANY($3::int[])))
)
SELECT count(*) AS campaigns, count(*) FILTER (WHERE status IN ('scheduled','running','paused')) AS active,
       COALESCE((SELECT json_agg(recent) FROM (
           SELECT id, name FROM visible ORDER BY id DESC LIMIT 5
       ) recent), '[]') AS recent
FROM visible;

-- name: tx-template-version
SELECT version FROM templates WHERE id=$1 AND type='tx';

-- name: set-default-template
WITH u AS (
    UPDATE templates SET is_default=true WHERE id=$1 AND type='campaign' RETURNING id
)
UPDATE templates SET is_default=false WHERE id != $1;

-- name: delete-template
-- Delete a template as long as there's more than one. On deletion, set all campaigns
-- with that template to the default template instead.
WITH tpl AS (
    DELETE FROM templates WHERE id = $1 AND ($2::int=0 OR version=$2) AND (SELECT COUNT(id) FROM templates) > 1 AND is_default = false RETURNING id
),
def AS (
    SELECT id FROM templates WHERE is_default = true AND (type='campaign' OR type='campaign_visual') LIMIT 1
),
up AS (
    UPDATE campaigns SET template_id = (SELECT id FROM def) WHERE (SELECT id FROM tpl) > 0 AND template_id = $1
)
SELECT id FROM tpl;

