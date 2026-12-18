package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
)

func TestQualityDefaultPageQuery(t *testing.T) {
	query, args := (qualityFilter{Page: 3}).pageQuery(20)
	if len(args) != 2 || args[0] != 20 || args[1] != int64(40) {
		t.Fatalf("unexpected pagination: %v", args)
	}
	before, after, ok := strings.Cut(query, "LIMIT $1 OFFSET $2")
	if !ok || strings.Contains(before, "LATERAL") || !strings.Contains(after, "LATERAL") {
		t.Error("detail lookup must run only after paging subscribers")
	}
	if strings.Contains(before, "DISTINCT ON") || !strings.Contains(before, "newer.job_id>it.job_id") || !strings.Contains(before, "newer.checked_at IS NOT NULL") {
		t.Error("summary must exclude superseded items without serializing all completed results")
	}
	if strings.Contains(query, "count(*) FROM selected") || !strings.Contains(query, "sum(n)") {
		t.Error("total must reuse status counts")
	}
}

func TestQualityFilteredPageQuery(t *testing.T) {
	for _, f := range []qualityFilter{{ListID: 3}, {SubscriberID: 2}, {JobID: 4}, {Kind: "free"}, {Status: "unchecked"}, {Search: "example"}} {
		f.Page = 2
		query, args := f.pageQuery(20)
		before, after, ok := strings.Cut(query, "LIMIT $7 OFFSET $8")
		if !ok || strings.Contains(before, "LATERAL") || !strings.Contains(after, "i.result") || !reflect.DeepEqual(args, append(f.args(), 20, int64(20))) {
			t.Errorf("filter not applied before pagination: %+v", f)
		}
		if strings.Contains(before, "SELECT * FROM filtered") || !strings.Contains(query, "sum(n)") {
			t.Error("status counts must supply the total without materializing selected details")
		}
		filtered, _, _ := strings.Cut(before, "), counts AS")
		if strings.Contains(filtered, "ORDER BY s.id DESC") || !strings.Contains(before, "WHERE $6::text='' OR status=$6 ORDER BY id DESC") {
			t.Error("order only the requested page, not every key shared with counts")
		}
	}
}

// 用只读合成数据对照导出和人工检测使用的 selected，避免两种查询口径漂移。
func TestQualityPageMatchesSelected(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db, err := sqlx.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const fixture = `WITH subscribers(id,email,name) AS (
 SELECT id,id||'@example.invalid','Demo' FROM generate_series(1,5) id
), subscriber_lists(subscriber_id,list_id) AS (VALUES (2,3),(3,3),(4,3)),
email_quality_items(job_id,subscriber_id,email_hash,checked_at,expires_at,result) AS (
 SELECT j::bigint,id,encode(sha256(convert_to(CASE WHEN id=2 AND j=2 THEN 'old' ELSE email END,'UTF8')),'hex'),
 CASE WHEN j<3 THEN now()-j*interval '1 hour' END,
 CASE WHEN id=3 AND j=2 THEN now() ELSE now()+interval '1 day' END,
 CASE WHEN j=1 THEN '{"quality":"safe"}'::jsonb WHEN j=2 THEN '{"quality":"risky","role":true}'::jsonb END
 FROM subscribers CROSS JOIN generate_series(1,3) j WHERE id>1 AND (j<3 OR id=4)
) `
	for _, f := range []qualityFilter{{}, {ListID: 3}, {SubscriberID: 2}, {Status: "unchecked"}, {Kind: "role"}, {Status: "safe"}, {Search: "DEMO", Status: "risky"}, {JobID: 3}, {JobID: 2, Kind: "role", ListID: 3}, {JobID: 1, Status: "safe"}} {
		for page := 1; page <= 4; page++ {
			f.Page = page
			query, args := f.pageQuery(2)
			// 默认页只有两个分页参数，对照查询统一使用最后两个参数。
			if len(args) == 2 {
				query = strings.NewReplacer("$1", "$7", "$2", "$8").Replace(query)
				args = append(f.args(), args...)
			}
			var match bool
			err := db.Get(&match, fixture+`, `+strings.TrimPrefix(qualitySQL, "WITH ")+`SELECT total=(SELECT count(*) FROM selected)
 AND counts::jsonb=coalesce((SELECT jsonb_object_agg(status,n) FROM (SELECT status,count(*) n FROM filtered GROUP BY status)x),'{}')
 AND rows::jsonb=coalesce((SELECT jsonb_agg(p ORDER BY id DESC) FROM (SELECT * FROM selected ORDER BY id DESC LIMIT $7 OFFSET $8)p),'[]')
 FROM (`+query+`) actual(total,counts,rows)`, args...)
			if err != nil || !match {
				t.Fatalf("%+v: mismatch with selection: %v", f, err)
			}
		}
	}
}

func TestQualityDefaultPageSnapshots(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db, err := sqlx.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Beginx()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	tx.MustExec(`SET LOCAL search_path TO pg_temp;
 CREATE TEMP TABLE subscribers(id int primary key,email text,name text);
 CREATE TEMP TABLE email_quality_items(job_id bigint,subscriber_id int,email_hash text,checked_at timestamptz,expires_at timestamptz,result jsonb)`)
	check := func(page, wantTotal int, wantCounts map[string]int, ids ...int) {
		t.Helper()
		query, args := (qualityFilter{Page: page}).pageQuery(2)
		var total int
		var countsJSON, rowsJSON []byte
		if err := tx.QueryRow(query, args...).Scan(&total, &countsJSON, &rowsJSON); err != nil {
			t.Fatal(err)
		}
		var counts map[string]int
		var rows []qualityRow
		if json.Unmarshal(countsJSON, &counts) != nil || json.Unmarshal(rowsJSON, &rows) != nil || total != wantTotal || !reflect.DeepEqual(counts, wantCounts) || len(rows) != len(ids) {
			t.Fatalf("page %d: total=%d counts=%s rows=%s", page, total, countsJSON, rowsJSON)
		}
		for n, id := range ids {
			r := rows[n]
			if r.ID != id || (id == 4 && (r.JobID != 2 || r.Status != "risky" || r.Result == nil || !r.Result.Role)) || (id != 4 && (r.Status != "unchecked" || r.Result != nil)) {
				t.Fatalf("page %d: expected subscriber %d, got %+v", page, id, r)
			}
		}
	}
	check(1, 0, map[string]int{})
	// 1 未检测，2 已换址，3 最新已过期，4 最新完成项之后有待检测任务。
	tx.MustExec(`INSERT INTO subscribers SELECT id,id||'@example.invalid','Demo' FROM generate_series(1,4) id;
 INSERT INTO email_quality_items
 SELECT j,id,encode(sha256(convert_to(email,'UTF8')),'hex'),now()-j*interval '1 hour',now()+interval '1 day',
 CASE WHEN j=1 THEN '{"quality":"safe"}'::jsonb ELSE '{"quality":"risky","role":true}'::jsonb END
 FROM subscribers CROSS JOIN generate_series(1,2) j WHERE id>1;
 UPDATE subscribers SET email='changed@example.invalid' WHERE id=2;
 UPDATE email_quality_items SET expires_at=now() WHERE subscriber_id=3 AND job_id=2;
 INSERT INTO email_quality_items(job_id,subscriber_id) VALUES(3,4)`)
	want := map[string]int{"unchecked": 3, "risky": 1}
	check(1, 4, want, 4, 3)
	check(2, 4, want, 2, 1)
	check(3, 4, want)
}
