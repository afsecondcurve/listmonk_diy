package main

import (
	"encoding/csv"
	"log"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

func TestDeliveryExportQuery(t *testing.T) {
	q, err := goyesql.ParseFile("../queries/delivery_export.sql")
	if err != nil {
		t.Fatal(err)
	}
	if q["delivery-export"] == nil {
		t.Fatal("missing delivery-export query")
	}
}

func TestDeliveryExportSQL(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	q, err := goyesql.ParseFile("../queries/delivery_export.sql")
	if err != nil {
		t.Fatal(err)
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
	if _, err := tx.Exec(`SET LOCAL search_path TO pg_temp;
		CREATE TEMP VIEW campaigns(id,name,subject) AS VALUES (1,'test','First'),(2,'other','Second');
		CREATE TEMP VIEW subscribers(id,email) AS VALUES (1,'a_b@example.invalid'),(2,'axb@example.invalid');
		CREATE TEMP VIEW campaign_deliveries AS SELECT *, 'failed' AS status, 1 AS attempt_count, 'email' AS messenger,
			'msg-'||campaign_id||'-'||subscriber_id AS message_id, NULL::int AS smtp_code, 'manual_failed' AS error_message,
			now() AS created_at,NULL::timestamptz AS claimed_at,NULL::timestamptz AS accepted_at,'2026-02-01 12:00 UTC'::timestamptz AS updated_at
			FROM (VALUES (1,1),(1,2),(2,1)) d(campaign_id,subscriber_id);`); err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Preparex(q["delivery-export"].Query)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	// 用小上限触发与 50001 条相同的分支，超限不得带回任一联系人。
	var count int
	var raw []byte
	if err := stmt.QueryRow("", "", "", 0, nil, nil, "", 2).Scan(&count, &raw); err != nil || count != 3 || len(raw) != 0 {
		t.Fatalf("expected only overflow count, got count=%d, bytes=%d, error=%v", count, len(raw), err)
	}
	l, err := i18n.New([]byte(`{"_.code":"en","_.name":"English","deliveries.reason.manual_failed":"Marked failed"}`))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{queries: &models.Queries{DeliveryExport: stmt}, log: log.Default(), adminLanguages: map[string]adminLocale{"en": {L: l}}}
	for qs, want := range map[string]string{
		"page=2&per_page=1": "211211", "query=A_B": "2111", "query=msg-1-2": "12", "query=second": "21", "query=%25": "",
		"subscriber_id=1&status=failed&reason=manual_failed&messenger=email&from=2026-01-15&to=2026-02-15": "2111",
		"status=accepted": "", "reason=manual_accepted": "", "messenger=other": "", "to=2026-01-20": "", "from=2026-02-10": "",
	} {
		out := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest("GET", "/admin/campaigns/deliveries/export?"+qs, nil), out)
		c.Set(auth.UserHTTPCtxKey, auth.User{PermissionsMap: map[string]struct{}{auth.PermCampaignsGetAll: {}, auth.PermSubscribersGetAll: {}}})
		if err := a.ExportDeliveries(c); err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(out.Body.String(), "\ufeff"))).ReadAll()
		if err != nil || len(rows) == 0 || !strings.Contains(out.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: invalid download: %v", qs, err)
		}
		var got string
		for _, row := range rows[1:] {
			got += row[0] + row[1]
			if row[10] != "Marked failed" {
				t.Errorf("unexpected reason: %s", row[10])
			}
		}
		if got != want {
			t.Errorf("%s: ordered campaign/subscriber pairs %q, want %q", qs, got, want)
		}
	}
}

func TestDeliveryExportAccess(t *testing.T) {
	l, err := i18n.New([]byte(`{"_.code":"en","_.name":"English","deliveries.invalidFilters":"Invalid filters"}`))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{adminLanguages: map[string]adminLocale{"en": {L: l}}}
	for _, perms := range [][]string{nil, {auth.PermCampaignsGetAll}, {auth.PermSubscribersGetAll}, {auth.PermCampaignsGetAll, auth.PermSubscribersGetAll}} {
		u := auth.User{PermissionsMap: map[string]struct{}{}}
		for _, p := range perms {
			u.PermissionsMap[p] = struct{}{}
		}
		c := echo.New().NewContext(httptest.NewRequest("GET", "/admin/campaigns/deliveries/export?reason=invalid", nil), httptest.NewRecorder())
		c.Set(auth.UserHTTPCtxKey, u)
		want := 403
		if len(perms) == 2 {
			want = 400
		}
		if err := a.ExportDeliveries(c); echo.StatusCode(err) != want {
			t.Fatalf("%v: got %v, want %d", perms, err, want)
		}
	}
}

func TestDeliveryExportCSV(t *testing.T) {
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("../i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		l, err := i18n.New(b)
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		if _, err := startDeliveryCSV(out, 50001, l); echo.StatusCode(err) != 413 || out.Body.Len() != 0 || out.Header().Get("Content-Disposition") != "" {
			t.Fatalf("overflow must fail before download: %v", err)
		}
		w, err := startDeliveryCSV(out, 50000, l)
		if err != nil {
			t.Fatal(err)
		}
		r := deliveryRow{CampaignName: "\t=1+1", Subject: "中文,\"测试\"\n第二行", Email: "+a@example.invalid", Messenger: " -1", MessageID: "@msg", Reason: "secret-token"}
		if err := w.Write(deliveryCSVRecord(r, l)); err != nil {
			t.Fatal(err)
		}
		w.Flush()
		if !strings.HasPrefix(out.Body.String(), "\ufeff") || strings.Contains(out.Body.String(), r.Reason) || !strings.Contains(out.Header().Get("Content-Disposition"), "attachment") {
			t.Fatal("missing BOM or attachment, or leaked unrecognized error")
		}
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(out.Body.String(), "\ufeff"))).ReadAll()
		if err != nil || len(rows) != 2 {
			t.Fatalf("invalid CSV: %v", err)
		}
		fields := map[string]string{}
		for i, name := range rows[0] {
			fields[name] = rows[1][i]
		}
		for name, want := range map[string]string{"campaign_name": "'" + r.CampaignName, "subject": r.Subject, "email": "'" + r.Email, "messenger": "'" + r.Messenger, "message_id": "'" + r.MessageID, "reason": l.T("deliveries.reason.other"), "smtp_code": "", "accepted_at": ""} {
			if v, ok := fields[name]; !ok || v != want {
				t.Errorf("%s = %q, want %q", name, v, want)
			}
		}
	}
}
