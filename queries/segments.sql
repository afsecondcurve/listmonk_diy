-- name: segment-members
-- 同一名单关系必须同时满足名单权限、名单和订阅状态；标签及属性均使用绑定参数。
WITH matched AS (
    SELECT s.id FROM subscribers s
    WHERE ($4::text='' OR s.status::text=$4)
      AND ($6::text='' OR EXISTS (SELECT 1 FROM subscriber_tags t WHERE t.subscriber_id=s.id AND t.tag=$6))
      AND NOT EXISTS (SELECT FROM jsonb_each_text($7::jsonb) f WHERE (s.attribs->>f.key) IS DISTINCT FROM f.value)
      AND ($8::text='' OR strpos(lower(s.name),lower($8))>0 OR strpos(lower(s.email),lower($8))>0)
      AND CASE WHEN $5::text='none' THEN $1::boolean AND $3::int=0 AND NOT EXISTS (SELECT FROM subscriber_lists sl WHERE sl.subscriber_id=s.id)
               WHEN $1 AND $3=0 AND $5='' THEN TRUE
               ELSE EXISTS (SELECT FROM subscriber_lists sl WHERE sl.subscriber_id=s.id
                  AND ($1 OR sl.list_id=ANY($2::int[])) AND ($3=0 OR sl.list_id=$3) AND ($5='' OR sl.status::text=$5)) END
), page AS (
    SELECT s.id,s.name,s.email,s.status,
        ARRAY(SELECT t.tag FROM subscriber_tags t WHERE t.subscriber_id=s.id ORDER BY t.tag) AS tags
    FROM (SELECT id FROM matched ORDER BY id DESC LIMIT $9 OFFSET $10) m JOIN subscribers s ON s.id=m.id
)
SELECT (SELECT count(*) FROM matched), COALESCE((SELECT json_agg(page ORDER BY id DESC) FROM page),'[]');
