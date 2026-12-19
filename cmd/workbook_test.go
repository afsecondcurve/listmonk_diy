package main

import (
	"bytes"
	"database/sql"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/internal/subimporter"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func TestWorkbookPermission(t *testing.T) {
	u := auth.User{Base: auth.Base{ID: 1}, PermissionsMap: map[string]struct{}{auth.PermSubscribersImport: {}}}
	if canImportWorkbook(u) {
		t.Fatal("global duplicate checks must require global contact read permission")
	}
	u.PermissionsMap[auth.PermSubscribersGetAll] = struct{}{}
	if !canImportWorkbook(u) {
		t.Fatal("authorized operator denied")
	}
	delete(u.PermissionsMap, auth.PermSubscribersImport)
	if canImportWorkbook(u) {
		t.Fatal("read permission alone must not allow import")
	}
}

func TestWorkbookQualityPermission(t *testing.T) {
	l, err := i18n.New([]byte(`{"_.code":"en","_.name":"English","workbook.qualityDenied":"denied"}`))
	if err != nil {
		t.Fatal(err)
	}
	a := App{adminLanguages: map[string]adminLocale{"en": {L: l}}}
	u := auth.User{Base: auth.Base{ID: 9}, PermissionsMap: map[string]struct{}{auth.PermSubscribersImport: {}, auth.PermSubscribersGetAll: {}}}
	for _, stage := range []string{"preview", "commit"} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		if err := w.WriteField("params", `{"stage":"`+stage+`","quality":true,"lists":[7]}`); err != nil {
			t.Fatal(err)
		}
		file, err := w.CreateFormFile("file", "fixture.xlsx")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("fixture")); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/admin/subscribers/import/workbook", &body)
		r.Header.Set("Content-Type", w.FormDataContentType())
		r.Header.Set("X-Workbook-Import", "1")
		out := httptest.NewRecorder()
		c := echo.New().NewContext(r, out)
		c.Set(auth.UserHTTPCtxKey, u)
		if err := a.ImportWorkbook(c); err != nil || out.Code != 403 || !strings.Contains(out.Body.String(), "denied") {
			t.Fatalf("%s: %d %s %v", stage, out.Code, out.Body.String(), err)
		}
	}
}

func TestWorkbookMapping(t *testing.T) {
	l, err := i18n.New([]byte(`{"_.code":"en","_.name":"English"}`))
	if err != nil {
		t.Fatal(err)
	}
	im := subimporter.New(subimporter.Options{DomainBlocklist: []string{"*.blocked.invalid"}}, nil, l)
	rows := [][]string{{"邮箱地址", "客户姓名", "公司名称", "等级", "Email"}, {" Alice@Example.invalid ", "张三", "山海", "VIP"}, nil, {"alice@example.invalid"}, {"bad"}, {"u@blocked.invalid"}, {"u@one.two.blocked.invalid"}, {"new@example.invalid"}}
	mapping := suggestWorkbookFields(rows[0])
	if !slices.Equal(mapping, []string{"email", "name", "attr:company", "attr:tier", "ignore"}) {
		t.Fatal(mapping)
	}
	for _, m := range [][]string{{"email"}, {"name", "ignore", "ignore", "ignore", "ignore"}, {"email", "email", "ignore", "ignore", "ignore"}, {"email", "name", "attr:city", "attr:City", "ignore"}, {"email", "name", "attr:__proto__", "ignore", "ignore"}} {
		if validWorkbookFields(m, 5) {
			t.Fatal(m)
		}
	}
	result, contacts := mapWorkbookRows(rows, mapping, im, l)
	if result.Total != 6 || result.Invalid != 3 || result.Duplicates != 1 || len(contacts) != 2 || result.Issues[0].Row != 4 || contacts[0].Email != "alice@example.invalid" || contacts[0].Attributes["company"] != "山海" || contacts[1].Name != "New" {
		t.Fatalf("unexpected mapping: %+v", result)
	}
}

func TestWorkbookConfirmation(t *testing.T) {
	key := []byte("test-only-key")
	now := time.Now()
	req := workbookOptions{Mapping: []string{"email"}, Lists: []int{1}}
	digest := workbookDigest(key, 3, []byte("fixture"), req, []string{"1:single"}, []string{"a@example.invalid"}, now.Unix())
	if !validWorkbookToken(digest, key, 3, []byte("fixture"), req, []string{"1:single"}, []string{"a@example.invalid"}, now) {
		t.Fatal("valid confirmation refused")
	}
	for _, bad := range []string{"", digest + "x", workbookDigest(key, 4, []byte("fixture"), req, []string{"1:single"}, []string{"a@example.invalid"}, now.Unix()), workbookDigest(key, 3, []byte("fixture"), req, []string{"1:double"}, []string{"a@example.invalid"}, now.Unix()), workbookDigest(key, 3, []byte("fixture"), req, []string{"1:single"}, nil, now.Unix())} {
		if validWorkbookToken(bad, key, 3, []byte("fixture"), req, []string{"1:single"}, []string{"a@example.invalid"}, now) {
			t.Fatal("stale confirmation accepted")
		}
	}
	if validWorkbookToken(digest, key, 3, []byte("fixture"), req, []string{"1:single"}, []string{"a@example.invalid"}, now.Add(time.Hour)) {
		t.Fatal("expired")
	}
	req.Quality = true
	if validWorkbookToken(digest, key, 3, []byte("fixture"), req, []string{"1:single"}, []string{"a@example.invalid"}, now) {
		t.Fatal("quality check enabled without a matching preview")
	}
}

func TestWorkbookInsert(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	q, err := goyesql.ParseFile("../queries/workbook.sql")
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
	_, err = tx.Exec(`SET LOCAL search_path TO pg_temp,pg_catalog;
 CREATE TEMP TABLE subscribers(id serial primary key,uuid uuid,email text unique,name text,status text default 'enabled',attribs jsonb);CREATE UNIQUE INDEX ON subscribers(lower(email));
 CREATE TEMP TABLE lists(id int primary key,status text,optin text,updated_at timestamptz);
 CREATE TEMP TABLE subscriber_lists(subscriber_id int,list_id int,status text,primary key(subscriber_id,list_id));
 INSERT INTO lists VALUES(1,'active','single'),(2,'active','double'),(3,'archived','single');
 INSERT INTO subscribers(email,name,status) VALUES('OFF@audit.invalid','off','disabled'),('blocked@audit.invalid','blocked','blocklisted'),('out@audit.invalid','out','enabled');INSERT INTO subscriber_lists VALUES(3,1,'unsubscribed');`)
	if err != nil {
		t.Fatal(err)
	}
	payload := `[{"email":"off@audit.invalid"},{"email":"blocked@audit.invalid"},{"email":"out@audit.invalid"},{"email":"new@audit.invalid","name":"Demo","attributes":{"city":"上海"}}]`
	for _, want := range []int{1, 0} {
		var got int
		if err := tx.QueryRow(q["workbook-insert"].Query, payload, pq.Array([]int{1, 2})).Scan(&got); err != nil || got != want {
			t.Fatalf("insert %v %v", got, err)
		}
	}
	var ok bool
	err = tx.QueryRow(`SELECT (SELECT count(*) FROM subscribers)=4 AND (SELECT count(*) FROM subscriber_lists)=3 AND (SELECT count(*) FROM subscriber_lists WHERE status='unconfirmed')=2 AND (SELECT status='unsubscribed' FROM subscriber_lists WHERE subscriber_id=3) AND (SELECT count(*) FROM subscribers WHERE status IN ('disabled','blocklisted'))=2 AND (SELECT attribs->>'city'='上海' FROM subscribers WHERE name='Demo')`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("safety: %v %v", ok, err)
	}
}
