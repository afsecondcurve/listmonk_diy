package main

import (
	"database/sql"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/stuffbin"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func TestCampaignAudienceRejectsInvalidScope(t *testing.T) {
	fs, err := stuffbin.NewLocalFS("/", "../i18n/en.json:/i18n/en.json")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{}
	app.i18n, _, err = getI18nLang("en", fs)
	if err != nil {
		t.Fatal(err)
	}
	user := auth.User{PermissionsMap: map[string]struct{}{auth.PermCampaignsManageAll: {}},
		ListPermissionsMap: map[int]map[string]struct{}{1: {auth.PermListManage: {}}, 2: {auth.PermListGet: {}}}}
	e := echo.New()
	e.POST("/api/campaigns/audience", func(c *echo.Context) error {
		c.Set(auth.UserHTTPCtxKey, user)
		return app.CampaignAudience(c)
	})
	for body, want := range map[string]int{
		`{"lists":[]}`: 400, `{"lists":[0]}`: 400, `{"lists":[-1]}`: 400,
		`{"lists":[1,2]}`: 403, `{"lists":[3]}`: 403,
		`{"lists":[1],"type":"unknown"}`: 400,
	} {
		req := httptest.NewRequest("POST", "/api/campaigns/audience", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: got %d, want %d", body, rec.Code, want)
		}
	}
}

// 匿名事件计入次数，不应被 DISTINCT ON 合并成一位虚构的联系人。
func TestAnalyticsAnonymousEvents(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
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
	if _, err := tx.Exec(`SET LOCAL search_path TO pg_temp;
		CREATE TEMP TABLE campaign_lists(campaign_id int, list_id int);
		INSERT INTO campaign_lists VALUES(1, 1);
		CREATE TEMP TABLE events(campaign_id int, subscriber_id int, created_at timestamptz default now());
		INSERT INTO events(campaign_id,subscriber_id) VALUES (1,1),(1,1),(1,NULL),(1,NULL);`); err != nil {
		t.Fatal(err)
	}
	for _, resource := range []string{"campaign", "list"} {
		queries, err := goyesql.ParseFile("../queries/" + resource + "s.sql")
		if err != nil {
			t.Fatal(err)
		}
		q := queries["get-"+resource+"-analytics-unique-counts"].Query
		var n int
		if err := tx.QueryRow("SELECT sum(count) FROM ("+strings.TrimSuffix(strings.TrimSpace(fmt.Sprintf(q, "events")), ";")+") counts", pq.Array([]int{1}), "-infinity", "infinity", "day").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s unique: got %d, want 1", resource, n)
		}
	}
}

// 仅在显式指定的隔离测试库中运行；同一事务内用临时表对照实际领取 SQL，不触发任务。
func TestCampaignAudienceSQL(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("set LISTMONK_AUDIENCE_TEST_DSN to an isolated PostgreSQL database")
	}
	q, err := goyesql.ParseFile("../queries/campaigns.sql")
	if err != nil {
		t.Fatal(err)
	}
	if q["campaign-audience"] == nil {
		t.Fatal("missing campaign-audience query")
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
	if _, err := tx.Exec(`SET LOCAL search_path TO pg_temp;
		CREATE TEMP TABLE lists (id int, optin text, uuid uuid, name text, type text);
		CREATE TEMP TABLE campaigns(id int PRIMARY KEY,status text,type text, messenger text, last_subscriber_id int default 0, sent int default 0, to_send int, max_subscriber_id int, started_at timestamptz, send_at timestamptz, updated_at timestamptz, template_id int, delivery_initialized bool default false);
		CREATE TEMP TABLE templates(id int,body text,is_default bool);
		CREATE TEMP TABLE campaign_media(campaign_id int,media_id int);
		CREATE TEMP TABLE campaign_deliveries(campaign_id int,subscriber_id int,status text default 'pending',messenger text,primary key (campaign_id,subscriber_id));
		CREATE TEMP TABLE subscribers (id int, status text);
		CREATE TEMP TABLE subscriber_lists (subscriber_id int, list_id int, status text, created_at timestamptz, updated_at timestamptz);
		CREATE TEMP TABLE campaign_lists (campaign_id int, list_id int);
		INSERT INTO lists VALUES (1,'single'), (2,'double'), (3,'single');
		INSERT INTO subscribers VALUES (1,'enabled'),(2,'enabled'),(3,'enabled'),(4,'enabled'),(5,'blocklisted'),(6,'disabled'),(7,'disabled');
		INSERT INTO subscriber_lists VALUES (1,1,'confirmed'),(1,2,'confirmed'),(2,1,'unconfirmed'),
			(3,2,'unconfirmed'),(4,1,'unsubscribed'),(5,2,'confirmed'),(6,2,'confirmed'),(7,2,'unconfirmed');`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		typ  string
		ids  []int
		want int
	}{
		{"regular", []int{1, 2}, 2}, {"regular", []int{2}, 1}, {"regular", []int{3}, 0},
		{"optin", []int{1, 2}, 1}, {"optin", []int{1}, 0},
	} {
		ids := pq.Array(tc.ids)
		var got int
		if err := tx.QueryRow(q["campaign-audience"].Query, ids, tc.typ).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`TRUNCATE campaigns,campaign_lists,campaign_deliveries`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO campaigns(id,status,type,messenger) VALUES(1,'running',$1,'email')`, tc.typ); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO campaign_lists SELECT 1,unnest($1::int[])`, ids); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(q["next-campaigns"].Query, pq.Array([]int{})); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(q["next-campaign-subscribers"].Query, 1, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		actual := 0
		for rows.Next() {
			actual++
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if got != actual || got != tc.want {
			t.Errorf("%s %v: estimate %d, batch %d, want %d", tc.typ, tc.ids, got, actual, tc.want)
		}
	}
}
