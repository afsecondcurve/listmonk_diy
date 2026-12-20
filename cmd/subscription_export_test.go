package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/core"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

func TestSubscriptionCSV(t *testing.T) {
	data := models.SubscriberExport{Name: "=bad", Status: "enabled", Tags: `["New","Red"]`}
	data.Subscriptions = []byte(`[{"id":3,"name":"+List","subscription_status":"confirmed","subscription_created_at":"2026-12-01T10:00:00+08:00"},{"id":4,"name":"Beta","subscription_status":"unsubscribed"}]`)
	records := func(detail, tags bool) [][]string {
		var out bytes.Buffer
		w := csv.NewWriter(&out)
		if err := writeSubscriberCSV(w, data, detail, tags); err != nil {
			t.Fatal(err)
		}
		w.Flush()
		rows, err := csv.NewReader(&out).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if r := records(false, false); len(r) != 1 || len(r[0]) != 7 || r[0][2] != "=bad" {
		t.Fatal("legacy CSV changed")
	}
	if r := records(false, true); len(r) != 1 || len(r[0]) != 8 || r[0][7] != data.Tags {
		t.Fatal("tags changed contact count")
	}
	r := records(true, true)
	if len(r) != 2 || r[0][2] != "'=bad" || r[0][8] != "'+List" || r[0][9] != "confirmed" || r[1][9] != "unsubscribed" || r[1][4] != "enabled" ||
		r[0][10] != "2026-12-01T02:00:00Z" || r[1][11] != "" || r[1][12] != data.Tags {
		t.Fatalf("wrong detail rows: %v", r)
	}
	data.Subscriptions = []byte("[]")
	if r := records(true, false); len(r) != 1 || len(r[0]) != 12 || strings.Join(r[0][7:], "") != "" {
		t.Fatal("unexpected orphan row")
	}
}

func TestSubscriptionExportDenied(t *testing.T) {
	a := settingsTestApp(t)
	for _, q := range []string{"include_tags=true", "format=subscriptions&list_id=2", "format=subscriptions&list_id=1&list_id=2"} {
		c := echo.New().NewContext(httptest.NewRequest("GET", "/?"+q, nil), httptest.NewRecorder())
		c.Set(auth.UserHTTPCtxKey, auth.User{Type: auth.UserTypeUser, GetListIDs: []int{1}, ListPermissionsMap: map[int]map[string]struct{}{1: {auth.PermListGet: {}}}})
		if err := a.ExportSubscribers(c); echo.StatusCode(err) != 403 {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// 临时表与单连接一起销毁；一位联系人跨两个名单时，批量大小为 1 也应返回完整关系。
func TestSubscriptionExportSQL(t *testing.T) {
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
	CREATE TYPE pg_temp.subscription_status AS ENUM ('unconfirmed','confirmed','unsubscribed');
	CREATE TYPE pg_temp.subscriber_status AS ENUM ('enabled','disabled','blocklisted');
	CREATE TEMP TABLE subscribers(id int,uuid text,email text,name text,status subscriber_status,attribs jsonb,created_at timestamptz,updated_at timestamptz);
	CREATE TEMP TABLE subscriber_lists(subscriber_id int,list_id int,status subscription_status,created_at timestamptz,updated_at timestamptz);
	CREATE TEMP TABLE lists(id int,name text);
	CREATE TEMP TABLE subscriber_tags(subscriber_id int,tag text);
	INSERT INTO subscribers VALUES (1,'a','a@example.invalid','A','enabled','{}'),(2,'b','b@example.invalid','B','disabled','{}'),(3,'c','c@example.invalid','C','enabled','{}');
	INSERT INTO lists VALUES(1,'First'),(2,'Second');
	INSERT INTO subscriber_lists VALUES(1,1,'confirmed'),(1,2,'unsubscribed'),(2,1,'unconfirmed');
	INSERT INTO subscriber_tags VALUES(1,'Test');`)
	if err != nil {
		t.Fatal(err)
	}
	q, err := goyesql.ParseFile("../queries/subscribers.sql")
	if err != nil {
		t.Fatal(err)
	}
	a := settingsTestApp(t)
	co := core.New(&core.Opt{DB: db, I18n: a.i18n, Log: lo, Queries: &models.Queries{
		QuerySubscribersForExport: q["query-subscribers-for-export"].Query, SubscriberExportDetails: q["subscriber-export-details"].Query,
	}}, nil)
	for _, tc := range []struct {
		lists          []int
		status, global string
		want           string
	}{
		{nil, "", "", "1:confirmed 1:unsubscribed 2:unconfirmed 3:none"},
		{[]int{1}, "", "", "1:confirmed 2:unconfirmed"},
		{[]int{1}, "unsubscribed", "", ""},
		{[]int{1, 2}, "unsubscribed", "", "1:unsubscribed"},
		{nil, "none", "", "3:none"},
		{nil, "", "disabled", "2:unconfirmed"},
	} {
		next, err := co.ExportSubscribers(t.Context(), "", "", nil, tc.lists, tc.status, tc.global, 1, true, true)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for {
			batch, err := next()
			if err != nil {
				t.Fatal(err)
			}
			if len(batch) == 0 {
				break
			}
			if len(batch) != 1 || len(got) > 4 {
				t.Fatal("unexpected batch or repeated cursor")
			}
			r := batch[0]
			if r.ID == 1 && r.Tags != `["Test"]` {
				t.Fatal("missing tags")
			}
			var links []models.SubscriberListView
			if err := json.Unmarshal(r.Subscriptions, &links); err != nil {
				t.Fatal(err)
			}
			if len(links) == 0 {
				links = []models.SubscriberListView{{SubscriptionStatus: "none"}}
			}
			for _, l := range links {
				got = append(got, strconv.Itoa(r.ID)+":"+l.SubscriptionStatus)
			}
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("got %v, want %s", got, tc.want)
		}
	}
}
