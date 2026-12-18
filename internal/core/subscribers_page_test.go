package core

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/models"
	"github.com/lib/pq"
)

func subscriberPageCore(t *testing.T) Core {
	t.Helper()
	queries, err := goyesql.ParseFile("../../queries/subscribers.sql")
	if err != nil {
		t.Fatal(err)
	}
	return Core{q: &models.Queries{
		QuerySubscribersFiltered: queries["query-subscribers-filtered"].Query,
		QuerySubscribers:         queries["query-subscribers"].Query,
		QuerySubscribersCount:    queries["query-subscribers-count"].Query,
	}}
}

func TestSubscriberPageStatements(t *testing.T) {
	c := subscriberPageCore(t)
	page, count := c.subscriberPageStatements("TRUE", "subscribers.id DESC", true, nil, "", true)
	if !strings.Contains(count, "OFFSET 0") {
		t.Fatal("unfiltered count must avoid parallel aggregate startup")
	}
	if !strings.Contains(page, "ORDER BY subscribers.id DESC OFFSET $4 LIMIT $5") || !strings.Contains(page, "status = $6") || !strings.Contains(count, "status = $4") || strings.Contains(count, "DISTINCT") {
		t.Fatalf("expected narrow page and exact count: %s / %s", page, count)
	}
	for _, tc := range []struct {
		cond      string
		paginated bool
		lists     []int
		sub       string
	}{
		{"TRUE", false, nil, ""}, {"subscriber_lists.list_id = 3", false, nil, ""},
		{"TRUE", true, []int{3, 4}, ""}, {"TRUE", true, nil, "confirmed"},
	} {
		page, count = c.subscriberPageStatements(tc.cond, "name ASC", tc.paginated, tc.lists, tc.sub, false)
		for _, q := range []string{page, count} {
			if !strings.Contains(q, "LEFT JOIN subscriber_lists") || !strings.Contains(q, tc.cond) {
				t.Fatal("advanced or unpaged query lost original join scope")
			}
		}
	}
}

// 在已装好表结构的隔离库只读比对新旧分页，既不建表，也不写入联系人。
func TestSubscriberPageParity(t *testing.T) {
	dsn := os.Getenv("LISTMONK_SUBSCRIBER_PAGE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a populated isolated PostgreSQL database")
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
	tx.MustExec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY")
	c := subscriberPageCore(t)
	for _, tc := range []struct {
		name                                string
		lists                               []int
		subscription, search, status, order string
		offset                              int
	}{
		{"first", []int{}, "", "", "", "subscribers.id DESC", 0},
		{"deep", []int{}, "", "", "", "subscribers.id DESC", 280000},
		{"search", []int{}, "", "@", "enabled", "email ASC", 1},
		{"overlap", []int{3, 4}, "", "", "", "subscribers.id ASC", 30},
		{"restricted", []int{4}, "confirmed", "@", "enabled", "email ASC", 1},
		{"orphans", []int{}, "none", "", "", "subscribers.id ASC", 0},
		{"empty", []int{-1}, "", "", "", "subscribers.id ASC", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cond, sub := models.ApplyOrphanFilter("TRUE", tc.subscription)
			var wantIDs pq.Int64Array
			var wantTotal int
			for _, fast := range []bool{false, true} {
				page, count := c.subscriberPageStatements(cond, tc.order, fast, tc.lists, sub, tc.search == "" && tc.status == "")
				var total int
				var ids pq.Int64Array
				start := time.Now()
				if err := tx.Get(&total, count, pq.Array(tc.lists), sub, tc.search, tc.status); err != nil {
					t.Fatal(err)
				}
				countTime := time.Since(start)
				if err := tx.Get(&ids, "SELECT ARRAY(SELECT id FROM ("+strings.TrimSuffix(page, ";")+") p)", pq.Array(tc.lists), sub, tc.search, tc.offset, 20, tc.status); err != nil {
					t.Fatal(err)
				}
				t.Logf("fast=%t count=%s page=%s total=%d rows=%d", fast, countTime, time.Since(start)-countTime, total, len(ids))
				if fast && (total != wantTotal || !slices.Equal(ids, wantIDs)) {
					t.Fatal("count or ordered subscriber IDs differ")
				}
				wantIDs, wantTotal = ids, total
			}
		})
	}
}

func TestSubscriberPageNarrowFilter(t *testing.T) {
	queries, err := goyesql.ParseFile("../../queries/subscribers.sql")
	if err != nil {
		t.Fatal(err)
	}
	// 深分页只跳过窄 ID，误传名单或订阅状态时不能放宽权限。
	filtered := queries["query-subscribers-filtered"]
	if filtered == nil {
		t.Fatal("missing narrow subscriber query")
	}
	q := strings.ToLower(strings.Join(strings.Fields(filtered.Query), " "))
	if !strings.HasPrefix(q, "select subscribers.id from subscribers ") || strings.Contains(q, "distinct") {
		t.Fatal("expected unique subscriber IDs without full-row deduplication")
	}
	if strings.Contains(q, "subscriber_lists") || !strings.Contains(q, "cardinality($1::int[]) = 0 and $2 = ''") {
		t.Fatal("missing subscription scope")
	}
}
