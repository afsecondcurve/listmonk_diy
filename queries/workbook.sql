-- name: workbook-lists
-- 确认时锁定有效名单，防止预检后归档或更换订阅方式。
SELECT id, name, optin FROM lists WHERE id = ANY($1::int[]) AND status='active'
AND type IN ('public','private') ORDER BY id FOR NO KEY UPDATE;

-- name: workbook-existing
SELECT lower(email) FROM subscribers WHERE lower(email)=ANY($1::text[]);

-- name: workbook-insert
-- 仅新建成功的联系人才能写入关联；绝不更新旧资料、旧状态或其他列表关系。
WITH added AS (
    INSERT INTO subscribers(uuid,email,name,attribs)
    SELECT gen_random_uuid(),email,name,attributes FROM jsonb_to_recordset($1::jsonb)
        AS input(email text,name text,attributes jsonb)
    ORDER BY email ON CONFLICT DO NOTHING RETURNING id
), subscriptions AS (
    INSERT INTO subscriber_lists(subscriber_id,list_id,status)
    SELECT added.id,l.id,'unconfirmed' FROM added CROSS JOIN unnest($2::int[]) l(id)
), touched AS (
    UPDATE lists SET updated_at=NOW() WHERE id=ANY($2::int[]) AND EXISTS (SELECT 1 FROM added)
)
SELECT count(*) FROM added;
