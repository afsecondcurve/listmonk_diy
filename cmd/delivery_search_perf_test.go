package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/knadh/goyesql/v2"
)

// 离线检查索引可用的查询形态；实际执行计划仍须在有代表性的数据量下验证。
func TestDeliverySearchIndexPredicates(t *testing.T) {
	queries, err := goyesql.ParseFile("../queries/delivery_report.sql")
	if err != nil {
		t.Fatal(err)
	}
	query := strings.ToLower(strings.Join(strings.Fields(queries["delivery-center"].Query), " "))
	for _, field := range []string{"s.email", "d.message_id"} {
		if strings.Count(query, "lower("+field+") like ") != 1 {
			t.Errorf("expected one trigram-compatible substring predicate for %s", field)
		}
	}
}

func TestDeliveryCenterAggregatesBeforeUnion(t *testing.T) {
	queries, err := goyesql.ParseFile("../queries/delivery_report.sql")
	if err != nil {
		t.Fatal(err)
	}
	query := strings.ToLower(strings.Join(strings.Fields(queries["delivery-center"].Query), " "))
	// 合并原始记录再分组会丢失基表列统计，导致无搜索路径串行处理全部记录。
	beforeUnion, _, _ := strings.Cut(query, "union all")
	if !strings.Contains(beforeUnion, "group by") {
		t.Fatal("expected delivery breakdown to aggregate before combining search branches")
	}
}

func TestDeliveryCenterBidirectionalPaging(t *testing.T) {
	queries, err := goyesql.ParseFile("../queries/delivery_report.sql")
	if err != nil {
		t.Fatal(err)
	}
	query := strings.ToLower(strings.Join(strings.Fields(queries["delivery-center"].Query), " "))
	if !strings.Contains(query, "order by updated_at asc, campaign_id asc, subscriber_id asc") {
		t.Fatal("expected a reverse time-index path for pages closer to the end")
	}
}

func TestDeliverySearchLiteralAndOverlap(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	queries, err := goyesql.ParseFile("../queries/delivery_report.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// 同一条记录同时命中邮箱、消息和任务，另两条各命中一个字段。时间相同，按复合键分页。
	if _, err := tx.Exec(`SET LOCAL search_path TO pg_temp;
		CREATE TEMP VIEW campaigns(id,name,subject,status) AS VALUES
			(1,'Alpha','news','finished'), (2,'other','news','finished');
		CREATE TEMP VIEW subscribers(id,email) AS VALUES (1,'Alpha!_%@example.invalid'), (2,'beta@example.invalid');
		CREATE TEMP TABLE campaign_delivery_actions(id int,campaign_id int,subscriber_id int,actor_id int,action text,note text,previous_message_id text,created_at timestamptz);
		CREATE TEMP VIEW campaign_deliveries AS SELECT *, 1 AS attempt_count, 'email' AS messenger,
			NULL::int AS smtp_code, 'smtp_rejected' AS error_message, now() AS created_at, NULL::timestamptz AS claimed_at,
			NULL::timestamptz AS accepted_at, now() AS updated_at
			FROM (VALUES (1,1,'failed','alpha'||chr(92)||'id'),(1,2,'failed','other'),
				(2,1,'failed','other'),(2,2,'failed','other')) d(campaign_id,subscriber_id,status,message_id);`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		term                                       string
		limit, offset, total, campaign, subscriber int
	}{
		{"ALPHA", 1, 1, 3, 1, 2}, {"!_%", 1, 0, 2, 2, 1}, {`\`, 1, 0, 1, 1, 1}, {`A\ID`, 1, 0, 1, 1, 1},
		// 末页不能向前补齐，越界也要保留完整的筛选统计。
		{"", 1, 0, 4, 2, 2}, {"", 1, 2, 4, 1, 2}, {"", 3, 3, 4, 1, 1}, {"", 3, 6, 4, 0, 0},
	} {
		var counts, rows, reasons, channels []byte
		if err := tx.QueryRow(queries["delivery-center"].Query, tc.term, "failed", "email", 0, nil, nil, tc.limit, tc.offset, "smtp_rejected").Scan(&counts, &rows, &reasons, &channels); err != nil {
			t.Fatal(err)
		}
		var result []deliveryRow
		var summary, breakdown map[string]int
		var stats []channelStats
		for _, item := range []struct {
			raw []byte
			dst any
		}{{counts, &summary}, {rows, &result}, {reasons, &breakdown}, {channels, &stats}} {
			if err := json.Unmarshal(item.raw, item.dst); err != nil {
				t.Fatal(err)
			}
		}
		if len(result) != max(0, min(tc.limit, tc.total-tc.offset)) ||
			(len(result) > 0 && (result[0].CampaignID != tc.campaign || result[0].SubscriberID != tc.subscriber)) ||
			summary["failed"] != tc.total || breakdown["smtp_rejected"] != tc.total || len(stats) != 1 || stats[0].Total != tc.total {
			t.Errorf("%+v: rows=%s counts=%s reasons=%s channels=%s", tc, rows, counts, reasons, channels)
		}
	}
}
