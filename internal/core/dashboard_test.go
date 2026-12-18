package core

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/jmoiron/sqlx/types"
	"github.com/knadh/listmonk/models"
)

// 只读连接上也必须能查询实时概览；用哨兵区分缓存结果，避免刷新失败后悄悄回退。
func TestDashboardReadOnly(t *testing.T) {
	dsn := os.Getenv("LISTMONK_DASHBOARD_READONLY_DSN")
	if dsn == "" {
		t.Skip("isolated read-only PostgreSQL required")
	}
	db, err := sqlx.Connect("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.Get(&mode, "SHOW default_transaction_read_only"); err != nil || mode != "on" {
		t.Fatal("read-only DSN required")
	}
	cached, err := db.Preparex(`SELECT '{"cached":true}'::json`)
	if err != nil {
		t.Fatal(err)
	}
	defer cached.Close()
	var logs bytes.Buffer
	c := &Core{db: db, log: log.New(&logs, "", 0), q: &models.Queries{GetDashboardCounts: cached, GetDashboardCharts: cached}}
	for name, fetch := range map[string]func() (types.JSONText, error){
		"counts": c.GetDashboardCounts,
		"charts": c.GetDashboardCharts,
	} {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			c.consts.CacheSlowQueries = true
			if got, err := fetch(); err != nil || string(got) != `{"cached":true}` {
				t.Fatalf("cached result: %s, %v", got, err)
			}
			c.consts.CacheSlowQueries = false
			got, err := fetch()
			if err != nil || logs.Len() > 0 || string(got) == `{"cached":true}` {
				t.Fatalf("expected a read-only live query: %v, %s", err, logs.String())
			}
			var view string
			if err := db.Get(&view, `SELECT pg_get_viewdef($1::regclass)`, "mat_dashboard_"+name); err != nil {
				t.Fatal(err)
			}
			var equal bool
			if err := db.Get(&equal, `SELECT data::jsonb = $1::jsonb FROM (`+strings.TrimSuffix(view, ";")+`) expected`, string(got)); err != nil || !equal {
				t.Fatalf("live result differs from view definition: %v", err)
			}
		})
	}
	// 用只读 CTE 覆盖隔离库现有数据未必包含的边界，不建临时表。
	check := func(fixture, query, want string) {
		t.Helper()
		var equal bool
		if err := db.Get(&equal, fixture+` SELECT (`+query+`)::jsonb = $1::jsonb`, want); err != nil || !equal {
			t.Fatalf("expected %s: %v", want, err)
		}
	}
	check(`WITH subscribers(id,status) AS (VALUES (1,'enabled'),(2,'blocklisted'),(3,'disabled')),
		subscriber_lists(subscriber_id) AS (VALUES (1),(1),(2)),
		lists(type,optin) AS (SELECT 'public','single' WHERE false),
		campaigns(status,sent) AS (SELECT 'draft',0 WHERE false)`, dashboardCountsLive,
		`{"subscribers":{"total":3,"blocklisted":1,"orphans":1},
		"lists":{"total":0,"private":0,"public":0,"optin_single":0,"optin_double":0},
		"campaigns":{"total":0,"by_status":null},"messages":null}`)
	check(`WITH campaign_views(id,created_at) AS (SELECT 1,now() WHERE false),
		link_clicks(id,created_at) AS (VALUES (1,'2026-01-01'::timestamptz),(2,'2026-01-02'),
		(3,'2026-02-02'),(4,'2026-02-01 23:59'),(5,'2026-02-01'))`, dashboardChartsLive,
		`{"campaign_views":[],"link_clicks":[{"date":"2026-01-02","count":1},{"date":"2026-02-01","count":2}]}`)
}
