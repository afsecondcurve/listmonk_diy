package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/core"
	"github.com/knadh/listmonk/internal/manager"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

func TestTemplateHistoryPermission(t *testing.T) {
	for _, perm := range []string{auth.PermTemplatesGet, auth.PermTemplatesManage} {
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
		c.Set(auth.UserHTTPCtxKey, auth.User{PermissionsMap: map[string]struct{}{perm: {}}})
		if !errors.Is((&App{}).RestoreTemplateVersion(c), auth.ErrPermDenied) {
			t.Fatal("both permissions required")
		}
	}
}

// 在同一个隔离会话用两份缓存验证跨实例更新。不启动发送器。
func TestTemplateHistoryCache(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db, err := sqlx.Connect("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`SET search_path TO pg_temp;
	CREATE TYPE pg_temp.template_type AS ENUM ('campaign','campaign_visual','tx');
	CREATE TEMP TABLE templates(id serial PRIMARY KEY,name text,type template_type,subject text,body text,body_source text,version int DEFAULT 1,is_default boolean DEFAULT false,created_at timestamptz DEFAULT NOW(),updated_at timestamptz DEFAULT NOW());
	CREATE TEMP TABLE template_versions(template_id int,version int,name text,type template_type,subject text,body text,body_source text,created_by int,created_at timestamptz DEFAULT NOW(),note text,restored_from int,UNIQUE(template_id,version));`); err != nil {
		t.Fatal(err)
	}
	q, err := goyesql.ParseFile("../queries/templates.sql")
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(name string) *sqlx.Stmt {
		st, err := db.PreparexContext(context.Background(), q[name].Query)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	queries := &models.Queries{CreateTemplate: prepare("create-template"), UpdateTemplate: prepare("update-template"),
		TemplateVersion: prepare("template-version"), TxTemplateVersion: prepare("tx-template-version"), GetTemplates: q["get-templates"].Query}
	newApp := func() *App {
		a := settingsTestApp(t)
		a.queries = queries
		a.manager = manager.New(manager.Config{}, nil, a.i18n, nil, lo)
		a.core = core.New(&core.Opt{DB: db, Queries: queries, Log: lo, I18n: a.i18n}, nil)
		return a
	}
	a, b := newApp(), newApp()
	ctx := func(body string) *echo.Context {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c := echo.New().NewContext(req, httptest.NewRecorder())
		c.Set("id", 1)
		c.Set(auth.UserHTTPCtxKey, auth.User{Base: auth.Base{ID: 1}, UserRoleID: auth.SuperAdminRoleID})
		return c
	}
	verify := func(n int, body string) {
		t.Helper()
		for _, app := range []*App{a, b} {
			got, err := app.currentTxTemplate(ctx(""), 1)
			if err != nil || got.Version != n || got.Body != body || got.Tpl == nil {
				t.Fatalf("cache mismatch at v%d: %v", n, err)
			}
		}
	}
	tpl := models.Template{Name: "test", Type: "tx", Subject: "subject", Body: "original"}
	save := func(tpl models.Template) error { return a.saveTemplate(ctx(""), templateRequest{Template: tpl}, 0) }
	if err := save(tpl); err != nil {
		t.Fatal(err)
	}
	verify(1, "original")
	tpl.ID, tpl.Version = 1, 1
	if err := save(tpl); err != nil {
		t.Fatal(err)
	}
	verify(1, "original")
	tpl.Body = "second"
	if err := save(tpl); err != nil {
		t.Fatal(err)
	}
	verify(2, "second")
	if err := save(tpl); echo.StatusCode(err) != http.StatusConflict {
		t.Fatalf("missing conflict: %v", err)
	}
	raw, _ := json.Marshal(map[string]any{"version": 2, "confirmed": true})
	c := ctx(string(raw))
	c.SetPathValues(echo.PathValues{{Name: "version", Value: "1"}})
	if err := a.RestoreTemplateVersion(c); err != nil {
		t.Fatal(err)
	}
	verify(3, "original")
}
