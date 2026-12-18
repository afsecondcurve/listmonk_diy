package main

import (
	"database/sql"
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

func TestDeliveryReportTemplate(t *testing.T) {
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("../i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		l, err := i18n.New(b)
		if err != nil {
			t.Fatal(err)
		}
		views := template.New("admin").Funcs(initTplFuncs(l, &UrlConfig{RootPath: "/mail/"}))
		template.Must(views.Parse(`{{define "admin-header"}}{{end}}{{define "admin-footer"}}{{end}}`))
		if _, err := views.ParseFiles("../static/admin/views/deliveries.html", "../static/admin/partials/breadcrumbs.html", "../static/admin/partials/pagination.html", "../static/admin/partials/empty-state.html"); err != nil {
			t.Fatal(err)
		}
		data := deliveriesView{CampaignID: 7, CampaignName: "test", Statuses: deliveryStatuses, HasHistory: true, Counts: map[string]int{"unknown": 21}, Total: 21,
			Page: models.NewPageProps(url.Values{"query": {"a+b"}, "per_page": {"20"}, "status": {"unknown"}}, 21, 1, 20),
			Rows: []deliveryRow{{Email: "a+b@example.invalid", Status: "unknown", Reason: "secret-token", UpdatedAt: time.Now(), MessageID: "<escaped>"}}}
		for _, history := range []bool{true, false} {
			if !history {
				data = deliveriesView{CampaignID: 7}
			}
			var out strings.Builder
			if err := views.ExecuteTemplate(&out, "admin-deliveries", adminTplData{Data: data, L: l}); err != nil {
				t.Fatal(err)
			}
			html := out.String()
			if strings.Contains(html, "secret-token") || strings.Contains(html, "deliveries.") || strings.Contains(html, "<escaped>") {
				t.Fatalf("unsafe or untranslated report: %s", html)
			}
			if history {
				for _, want := range []string{"/mail/admin/campaigns/7/deliveries?status=failed&amp;per_page=20&amp;query=a%2Bb", l.T("deliveries.warning"), "page=2", "&lt;escaped&gt;"} {
					if !strings.Contains(html, want) {
						t.Errorf("%s missing %s", lang, want)
					}
				}
			} else if !strings.Contains(html, l.T("deliveries.noHistory")) {
				t.Error("missing no history explanation")
			}
		}
	}
}

func TestDeliveryReportAccess(t *testing.T) {
	b, err := os.ReadFile("../i18n/en.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := i18n.New(b)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{adminLanguages: map[string]adminLocale{"en": {L: l}}}
	for _, tc := range []struct {
		perms   []string
		allowed bool
	}{
		{nil, false},
		{[]string{auth.PermCampaignsGetAll, auth.PermSubscribersGet}, false},
		{[]string{auth.PermCampaignsGet, auth.PermSubscribersGetAll}, false},
		{[]string{auth.PermCampaignsGetAll, auth.PermSubscribersGetAll}, true},
	} {
		u := auth.User{PermissionsMap: map[string]struct{}{}}
		for _, p := range tc.perms {
			u.PermissionsMap[p] = struct{}{}
		}
		view := adminView{Profile: u}
		if view.CanViewDeliveries() != tc.allowed {
			t.Fatalf("wrong link visibility for %v", tc.perms)
		}
		if tc.allowed {
			for _, qs := range []string{"?per_page=all", "?per_page=0", "?per_page=51", "?status=bad", "?page=-1", "?page=9999999999999999999"} {
				c := echo.New().NewContext(httptest.NewRequest("GET", "/admin/campaigns/1/deliveries"+qs, nil), httptest.NewRecorder())
				c.Set(auth.UserHTTPCtxKey, u)
				c.Set("id", 1)
				if err := app.ViewDeliveries(c); echo.StatusCode(err) != 400 {
					t.Errorf("%s: %v", qs, err)
				}
			}
			continue
		}
		// 没有数据库连接；若权限判断晚于搜索、汇总或任务查询，此测试将失败。
		for _, qs := range []string{"", "?status=unknown&query=a&page=2", "?status=invalid&per_page=all"} {
			c := echo.New().NewContext(httptest.NewRequest("GET", "/admin/campaigns/1/deliveries"+qs, nil), httptest.NewRecorder())
			c.Set(auth.UserHTTPCtxKey, u)
			c.Set("id", 1)
			if err := app.ViewDeliveries(c); echo.StatusCode(err) != 403 {
				t.Fatalf("%v: %v", tc.perms, err)
			}
		}
	}
}

func TestDeliveryReportQueryRegistration(t *testing.T) {
	q, err := goyesql.ParseFile("../queries/delivery_report.sql")
	if err != nil {
		t.Fatal(err)
	}
	field, ok := reflect.TypeOf(models.Queries{}).FieldByName("DeliveryReport")
	if !ok || q[field.Tag.Get("query")] == nil {
		t.Fatal("missing prepared delivery report query")
	}
}

func TestDeliveryReportSQL(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	q, err := goyesql.ParseFile("../queries/delivery_report.sql")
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
	// 使用临时视图提供合成记录，不依赖已有任务、不写入真实投递表。
	if _, err := tx.Exec(`SET LOCAL search_path TO pg_temp;
		CREATE TEMP VIEW campaigns(id,name) AS VALUES (1,'test'),(2,'other'),(3,'empty');
		CREATE TEMP VIEW subscribers(id,email) AS VALUES (1,'a_b@example.invalid'),(2,'axb@example.invalid'),(3,'A_B+tag@example.invalid');
		CREATE TEMP VIEW campaign_deliveries AS SELECT *, 1 AS attempt_count, 'email' AS messenger, '' AS message_id,
			NULL::int AS smtp_code, '' AS error_message, now() AS created_at, NULL::timestamptz AS claimed_at,
			NULL::timestamptz AS accepted_at, now() AS updated_at
			FROM (VALUES (1,1,'unknown'),(1,2,'failed'),(1,3,'unknown'),(2,1,'failed')) d(campaign_id,subscriber_id,status);`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id             int
		search, status string
		offset         int
		counts         map[string]int
		email          string
	}{
		{1, "a_b", "unknown", 1, map[string]int{"unknown": 2}, "A_B+tag@example.invalid"},
		{1, "", "failed", 0, map[string]int{"unknown": 2, "failed": 1}, "axb@example.invalid"},
		{1, "%", "", 0, map[string]int{}, ""},
		{3, "", "", 0, map[string]int{}, ""},
	} {
		var name string
		var history bool
		var countsJSON, rowsJSON []byte
		if err := tx.QueryRow(q["delivery-report"].Query, tc.id, tc.search, tc.status, 1, tc.offset).Scan(&name, &history, &countsJSON, &rowsJSON); err != nil {
			t.Fatal(err)
		}
		var counts map[string]int
		var rows []deliveryRow
		if err := json.Unmarshal(countsJSON, &counts); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rowsJSON, &rows); err != nil {
			t.Fatal(err)
		}
		if history != (tc.id != 3) || !reflect.DeepEqual(counts, tc.counts) || (tc.email == "" && len(rows) != 0) || (tc.email != "" && (len(rows) != 1 || rows[0].Email != tc.email)) {
			t.Errorf("%+v: history=%t, counts=%v rows=%v", tc, history, counts, rows)
		}
	}
}
