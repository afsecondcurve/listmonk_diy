package main

import (
	"database/sql"
	"net/url"
	"os"
	"testing"

	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/lib/pq"
)

func TestSegmentIdentity(t *testing.T) {
	u := auth.User{Base: auth.Base{ID: 2}, Type: auth.UserTypeAPI, PermissionsMap: map[string]struct{}{auth.PermSubscribersGetAll: {}}}
	if segmentAccess(u, nil) {
		t.Fatal("API account can see contact tags through segments")
	}
	u.Type = auth.UserTypeUser
	if !segmentAccess(u, nil) || segmentAccess(u, url.Values{"list_id": {"7"}}) {
		t.Fatal("unexpected list access")
	}
}

func TestSegmentConditions(t *testing.T) {
	for _, raw := range []string{"tag=客户&status=enabled&country=德国&tier=VIP&list_id=4", "key=渠道&value=华东", "tag=abc%2Bxyz"} {
		q, _ := url.ParseQuery(raw)
		if _, err := parseSegment(q); err != nil {
			t.Error(raw, err)
		}
	}
	for _, raw := range []string{"key=city", "value=1", "status=bogus", "list_id=-1", "subscription_status=none&list_id=1", "tag=a&tag=b", "query=TRUE", "key=__proto__&value=1"} {
		q, _ := url.ParseQuery(raw)
		if _, err := parseSegment(q); err == nil {
			t.Error("unexpected segment", raw)
		}
	}
}

func TestSegmentMembership(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated database")
	}
	queries, err := goyesql.ParseFile("../queries/segments.sql")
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
	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`SET LOCAL search_path TO pg_temp;
 CREATE TEMP TABLE subscribers(id int,email text,name text,status text,attribs jsonb);
 CREATE TEMP TABLE subscriber_lists(subscriber_id int,list_id int,status text);
 CREATE TEMP TABLE subscriber_tags(subscriber_id int,tag text);
 INSERT INTO subscribers VALUES (1,'one@example.invalid','林','enabled','{"tier":"VIP","country":"德国"}'),(2,'two@example.invalid','张','enabled','{"tier":"VIP","country":"德国"}');
 INSERT INTO subscriber_lists VALUES (1,1,'unsubscribed'),(1,2,'confirmed'),(2,2,'confirmed');
 INSERT INTO subscriber_tags VALUES (1,'重点客户'),(2,'重点客户');`)
	count := func(ids []int, listID int, sub string, want int) {
		t.Helper()
		var total int
		var rows []byte
		if err := tx.QueryRow(queries["segment-members"].Query, false, pq.Array(ids), listID, "enabled", sub, "重点客户", `{"country":"德国","tier":"VIP"}`, "", 20, 0).Scan(&total, &rows); err != nil || total != want {
			t.Errorf("got %d want %d: %v", total, want, err)
		}
	}
	count([]int{1}, 1, "confirmed", 0)
	count([]int{1}, 0, "", 1)
	count([]int{}, 0, "", 0)
	count([]int{1, 2}, 2, "confirmed", 2)
	exec(`DELETE FROM subscriber_tags WHERE subscriber_id=1`)
	count([]int{1, 2}, 2, "confirmed", 1)
	exec(`UPDATE subscribers SET attribs='{}' WHERE id=2`)
	count([]int{1, 2}, 2, "confirmed", 0)
}
