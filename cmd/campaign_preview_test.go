package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/manager"
	"github.com/knadh/listmonk/internal/urlsign"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	xhtml "golang.org/x/net/html"
)

func TestPrivatePreviewHTML(t *testing.T) {
	s, err := privatePreviewHTML(`<!doctype html><html><head><meta http-equiv="refresh" content="0;url=https://external.invalid"><base href="//external.invalid"><link rel="stylesheet" href="//external.invalid"></head><body>
	<script>secret()</script><iframe srcdoc="bad"></iframe><img src="//external.invalid" srcset="//external.invalid" onerror="bad">
	<form action="bad"></form><svg><a href="bad"></a></svg><a href="https://external.invalid" ping="bad">Visible</a><p style="color:red">ok</p>
	</body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	for _, denied := range []string{"external.invalid", "<script", "<iframe", "<svg", "<form", "srcset", "onerror", "ping="} {
		if strings.Contains(s, denied) {
			t.Errorf("found %s", denied)
		}
	}
	if !strings.Contains(s, "Visible") || !strings.Contains(s, "color:red") {
		t.Fatal("preview lost visible content")
	}
	doc, err := xhtml.Parse(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	for n := range doc.Descendants() {
		if n.Data == "head" {
			if n.FirstChild == nil || n.FirstChild.Data != "meta" || n.FirstChild.Attr[1].Val != privatePreviewPolicy {
				t.Fatal("missing resource policy")
			}
			return
		}
	}
	t.Fatal("missing head")
}

func TestPersonalPreview(t *testing.T) {
	a := settingsTestApp(t)
	// 无存储和发送通道，任何创建追踪记录的调用均会使测试失败。
	a.manager = manager.New(manager.Config{UnsubURL: "https://example.invalid/%s/%s"}, nil, a.i18n, urlsign.New(nil, false, 0, ""), nil)
	run := func(params url.Values) (*httptest.ResponseRecorder, error) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(params.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		c := echo.New().NewContext(req, w)
		c.Set(auth.UserHTTPCtxKey, auth.User{})
		camp := &models.Campaign{
			FromEmail:   "{{ .Subscriber.FirstName }} <from@example.invalid>",
			Subject:     "Hi {{ .Subscriber.Name }}",
			Body:        `{{ .Subscriber.Attribs.company }} {{ TrackView }} {{ TrackLink "https://example.invalid" }} {{ UnsubscribeURL }} {{ ManageURL }} {{ OptinURL }} {{ MessageURL }}`,
			ContentType: "html",
		}
		return w, a.personalPreview(c, camp)
	}
	params := url.Values{"preview_mode": {"custom"}, "email": {"one@example.invalid"}, "name": {"Alex Lee"}, "attribs": {`{"company":"Test Firm"}`}}
	w, err := run(params)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Data struct{ Subject, From, Body string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Subject != "Hi Alex Lee" || out.Data.From != "Alex <from@example.invalid>" || !strings.Contains(out.Data.Body, "Test Firm") || strings.Contains(out.Data.Body, "example.invalid") || strings.Contains(out.Data.Body, dummyUUID) {
		t.Fatal("preview fields not rendered safely")
	}
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || dummySubscriber.Attribs["company"] != nil {
		t.Fatal("preview state leaked")
	}
	params.Set("attribs", "[]")
	if _, err := run(params); echo.StatusCode(err) != 400 {
		t.Fatalf("invalid attributes: %v", err)
	}
	if _, err := run(url.Values{"subscriber_id": {"2"}}); echo.StatusCode(err) != 403 {
		t.Fatalf("missing contact permission: %v", err)
	}
}

func TestPreviewContactScopeSQL(t *testing.T) {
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
	_, err = db.Exec(`SET search_path TO pg_temp;
	CREATE TEMP TABLE lists(id int,name text,type text,optin text);
	CREATE TEMP TABLE campaign_lists(campaign_id int, list_id int);
	CREATE TEMP TABLE subscriber_lists(subscriber_id int, list_id int, status text, created_at timestamptz, updated_at timestamptz);
	CREATE TEMP TABLE subscribers(id int,name text,email text,status text,attribs jsonb);
	INSERT INTO lists VALUES(1,'visible','private','double'),(2,'restricted','private','single'),(3,'other','public','single');
	INSERT INTO campaign_lists VALUES (1,1),(1,2);
	INSERT INTO subscribers SELECT n,'Name','alias+'||n||'@example.invalid','enabled','{"company":"Test"}' FROM generate_series(1,14) n;
	INSERT INTO subscriber_lists SELECT n,1,'confirmed' FROM generate_series(1,12) n;
	INSERT INTO subscriber_lists VALUES (1,2,'unsubscribed'),(13,2,'confirmed'),(14,3,'confirmed');`)
	if err != nil {
		t.Fatal(err)
	}
	q, err := goyesql.ParseFile("../queries/campaigns.sql")
	if err != nil {
		t.Fatal(err)
	}
	st, err := db.Preparex(q["preview-subscribers"].Query)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := settingsTestApp(t)
	a.queries = &models.Queries{PreviewSubscribers: st}
	find := func(selected string, id, after int, term string) []models.Subscriber {
		t.Helper()
		body := url.Values{"list_ids": {selected}}.Encode()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		c := echo.New().NewContext(req, httptest.NewRecorder())
		c.Set("id", 1)
		c.Set(auth.UserHTTPCtxKey, auth.User{GetListIDs: []int{1, 3}, PermissionsMap: map[string]struct{}{auth.PermSubscribersGet: {}}})
		rows, err := a.scopedPreviewContacts(c, id, after, term)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if len(find("", 0, 0, "")) != 11 || len(find("", 0, 10, "")) != 2 {
		t.Fatal("expected cursor pagination with one lookahead row")
	}
	if r := find("[1,2]", 0, 0, "alias+1@"); len(r) != 1 || len(r[0].Attribs) != 0 {
		t.Fatal("search must be literal and omit personal attributes")
	}
	if r := find("", 1, 0, ""); len(r) != 1 || len(r[0].ParsedLists()) != 1 || r[0].Attribs["company"] != "Test" {
		t.Fatal("unexpected scoped contact")
	}
	if len(find("[]", 1, 0, "")) > 0 || len(find("[2]", 13, 0, "")) > 0 || len(find("[3]", 14, 0, "")) > 0 {
		t.Fatal("contact outside the intersection")
	}
}
