package main

import (
	"html/template"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

func TestImportHistoryAccess(t *testing.T) {
	u := auth.User{PermissionsMap: map[string]struct{}{auth.PermListManageAll: {}}}
	u.ID = 9
	c := echo.New().NewContext(httptest.NewRequest("GET", "/admin/subscribers/import/history", nil), httptest.NewRecorder())
	c.Set(auth.UserHTTPCtxKey, u)
	if err := (&App{}).ViewImportHistory(c); err != auth.ErrPermDenied {
		t.Fatalf("unexpected access: %v", err)
	}
	if got := importFilename(`C:\folder\name` + "\n\x00.csv"); got != "name.csv" {
		t.Fatalf("filename: %q", got)
	}
}

func TestImportHistoryTemplate(t *testing.T) {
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
		template.Must(views.ParseFiles("../static/admin/views/import-history.html", "../static/admin/partials/breadcrumbs.html", "../static/admin/partials/pagination.html"))
		data := importHistoryView{Page: models.NewPageProps(url.Values{}, 21, 1, 20), Rows: []importHistoryRow{
			{Filename: "<file>.csv", Username: "<user>", Format: "csv", Status: "failed", Imported: 71, CreatedAt: time.Now()},
			{Filename: "input.xlsx", Format: "xlsx", Status: "finished", Imported: 52, Total: 68, CreatedAt: time.Now()},
		}}
		for _, empty := range []bool{false, true} {
			if empty {
				data = importHistoryView{}
			}
			var out strings.Builder
			if err := views.ExecuteTemplate(&out, "admin-import-history", adminTplData{Data: data, L: l}); err != nil {
				t.Fatal(err)
			}
			html := out.String()
			if strings.Contains(html, "importHistory.") || strings.Contains(html, "<file>") || strings.Contains(html, "<user>") {
				t.Fatalf("unsafe or untranslated: %s", html)
			}
			want := []string{"/mail/admin/subscribers/import"}
			if empty {
				want = append(want, l.T("importHistory.empty"))
			} else {
				want = append(want, "&lt;file&gt;.csv", "&lt;user&gt;", "page=2", ">71<", ">52<", l.T("importHistory.failed"))
			}
			for _, v := range want {
				if !strings.Contains(html, v) {
					t.Fatalf("missing %q: %s", v, html)
				}
			}
		}
	}
}

func TestImportHistorySQL(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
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
	CREATE TEMP VIEW users(id,username) AS VALUES (9,'owner'),(8,'other');
	CREATE TEMP TABLE subscriber_imports(id bigserial,user_id int,filename text,format text,status text,total int default 0,imported int default 0,invalid int default 0,duplicates int default 0,existing int default 0,created_at timestamptz default now());
	INSERT INTO subscriber_imports(user_id,filename,format,status) VALUES (9,'a.csv','csv','finished'),(8,'b.zip','zip','failed'),(NULL,'c.csv','csv','importing');
	SAVEPOINT workbook`); err != nil {
		t.Fatal(err)
	}
	importID, err := recordWorkbookImport(t.Context(), tx, 9, "d.xlsx", workbookResult{Total: 10, Imported: 4, Invalid: 1, Duplicates: 3, Existing: 2})
	if err != nil || importID != 4 {
		t.Fatalf("workbook import ID: %d %v", importID, err)
	}
	u := auth.User{PermissionsMap: map[string]struct{}{auth.PermListManageAll: {}, auth.PermSubscribersImport: {}}}
	u.ID = 9
	rows, err := listImportHistory(t.Context(), tx, u, 1, 0)
	if err != nil || len(rows) != 1 || rows[0].Matches != 2 || rows[0].Imported != 4 || rows[0].Duplicates != 3 || rows[0].Existing != 2 || rows[0].Invalid != 1 || rows[0].Username != "owner" {
		t.Fatalf("own page: %+v %v", rows, err)
	}
	rows, err = listImportHistory(t.Context(), tx, u, 1, 1)
	if err != nil || len(rows) != 1 || rows[0].Filename != "a.csv" {
		t.Fatalf("second page: %+v %v", rows, err)
	}
	if _, err := tx.Exec(`ROLLBACK TO workbook`); err != nil {
		t.Fatal(err)
	}
	u.UserRoleID = auth.SuperAdminRoleID
	rows, err = listImportHistory(t.Context(), tx, u, 20, 0)
	if err != nil || len(rows) != 3 || rows[0].Username != "" || rows[1].Username != "other" {
		t.Fatalf("superadmin: %+v %v", rows, err)
	}
}
