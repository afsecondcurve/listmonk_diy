package main

import (
	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/auth"
	"net/url"
	"os"
	"testing"
)

func TestQualityPermissions(t *testing.T) {
	u := auth.User{Base: auth.Base{ID: 1}, Type: auth.UserTypeUser, PermissionsMap: map[string]struct{}{auth.PermSubscribersGetAll: {}, auth.PermListGetAll: {}, auth.PermBouncesGet: {}, auth.PermCampaignsGetAll: {}}}
	v := adminView{Profile: u}
	if !v.CanViewQuality() || v.CanRunQuality() {
		t.Fatal("read must not allow running checks")
	}
	u.PermissionsMap[auth.PermListManageAll] = struct{}{}
	u.PermissionsMap[auth.PermSubscribersManage] = struct{}{}
	if !v.CanRunQuality() {
		t.Fatal("manager denied")
	}
	v.Profile.Type = auth.UserTypeAPI
	if v.CanViewQuality() {
		t.Fatal("API access")
	}
	for _, raw := range []string{"status=bad", "kind=invalid", "job_id=-1", "subscriber_id=0", "status=unknown&status=safe", "foo=all"} {
		q, _ := url.ParseQuery(raw)
		if _, err := parseQualityFilter(q); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestQualitySnapshots(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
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
	tx.MustExec(`SET LOCAL search_path TO pg_temp;
 CREATE TEMP TABLE subscribers(id int primary key,email text,name text);
 CREATE TEMP TABLE subscriber_lists(subscriber_id int,list_id int);
 CREATE TEMP TABLE email_quality_jobs(id bigserial primary key,scope text,user_id int,import_id bigint,total int,finished_at timestamptz);
 CREATE TEMP TABLE email_quality_items(job_id bigint,subscriber_id int,email_hash text,checked_at timestamptz,expires_at timestamptz,result jsonb);
 INSERT INTO subscribers VALUES(1,'a@audit.invalid','Demo'),(2,'b@audit.invalid','B');INSERT INTO subscriber_lists VALUES (1,2);`)
	id, err := enqueueWorkbookQuality(t.Context(), tx, 1, 12, []string{"a@audit.invalid"})
	if err != nil || id < 1 {
		t.Fatal(id, err)
	}
	tx.MustExec(`UPDATE email_quality_items SET checked_at=now(),expires_at=now()+interval '1 day',result='{"quality":"risky","role":true,"reasons":["role"]}'`)
	count := func(f qualityFilter, n int) {
		t.Helper()
		var got int
		if err := tx.Get(&got, qualitySQL+` SELECT count(*) FROM selected`, f.args()...); err != nil || got != n {
			t.Fatalf("%+v: got %d want %d: %v", f, got, n, err)
		}
	}
	count(qualityFilter{Status: "risky", Kind: "role", ListID: 2}, 1)
	count(qualityFilter{Status: "unchecked"}, 1)
	tx.MustExec(`UPDATE email_quality_items SET expires_at=now()-interval '1 minute'`)
	count(qualityFilter{Status: "unchecked"}, 2)
	count(qualityFilter{JobID: id, Status: "risky"}, 1)
	tx.MustExec(`UPDATE subscribers SET email='changed@audit.invalid' WHERE id=1`)
	count(qualityFilter{JobID: id, Status: "risky"}, 0)
	count(qualityFilter{Status: "unchecked"}, 2)
}
