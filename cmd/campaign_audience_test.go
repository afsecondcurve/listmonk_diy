package main

import (
	"database/sql"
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
		CREATE TEMP TABLE lists (id int, optin text);
		CREATE TEMP TABLE subscribers (id int, status text);
		CREATE TEMP TABLE subscriber_lists (subscriber_id int, list_id int, status text);
		CREATE TEMP TABLE campaign_lists (campaign_id int, list_id int);
		INSERT INTO lists VALUES (1,'single'), (2,'double'), (3,'single');
		INSERT INTO campaign_lists VALUES (1,1),(1,2),(1,3);
		INSERT INTO subscribers VALUES (1,'enabled'),(2,'enabled'),(3,'enabled'),(4,'enabled'),(5,'blocklisted'),(6,'disabled');
		INSERT INTO subscriber_lists VALUES (1,1,'confirmed'),(1,2,'confirmed'),(2,1,'unconfirmed'),
			(3,2,'unconfirmed'),(4,1,'unsubscribed'),(5,2,'confirmed'),(6,2,'confirmed');`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		typ  string
		ids  []int
		want int
	}{
		{"regular", []int{1, 2}, 3}, {"regular", []int{2}, 2}, {"regular", []int{3}, 0},
		{"optin", []int{1, 2}, 1}, {"optin", []int{1}, 0},
	} {
		ids := pq.Array(tc.ids)
		var got int
		if err := tx.QueryRow(q["campaign-audience"].Query, ids, tc.typ).Scan(&got); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(q["next-campaign-subscribers"].Query, 1, tc.typ, 0, 100, ids, 100)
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
