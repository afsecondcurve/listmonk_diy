package main

import (
	"database/sql"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/labstack/echo/v5"
	_ "github.com/lib/pq"
)

func TestDeliveryActionAccess(t *testing.T) {
	user := auth.User{Base: auth.Base{ID: 1}, Type: auth.UserTypeUser, PermissionsMap: map[string]struct{}{auth.PermCampaignsGetAll: {}, auth.PermSubscribersGetAll: {}}}
	app := &App{}
	for _, p := range []string{auth.PermListManageAll, auth.PermCampaignsManageAll, auth.PermCampaignsSend} {
		if (adminView{Profile: user}).CanResolveDeliveries() {
			t.Fatal("partial permissions granted")
		}
		user.PermissionsMap[p] = struct{}{}
	}
	if !(adminView{Profile: user}).CanResolveDeliveries() {
		t.Fatal("missing allowed operator")
	}
	req := httptest.NewRequest("POST", "https://example.invalid/admin/campaigns/deliveries/action", nil)
	c := echo.New().NewContext(req, httptest.NewRecorder())
	c.Set(auth.UserHTTPCtxKey, user)
	if echo.StatusCode(app.HandleDeliveryAction(c)) != 403 {
		t.Fatal("unprotected request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Delivery-Action", "1")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if echo.StatusCode(app.HandleDeliveryAction(c)) != 403 {
		t.Fatal("cross-origin request")
	}
}

func TestDeliveryActions(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	q, err := goyesql.ParseFile("../queries/campaigns.sql")
	if err != nil {
		t.Fatal(err)
	}
	if q["delivery-action"] == nil {
		t.Fatal("missing delivery-action")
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
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`SET LOCAL search_path TO pg_temp;
 CREATE TEMP TABLE campaigns(id int primary key,status text,type text,delivery_initialized bool,sent int,updated_at timestamptz,messenger text);
 CREATE TEMP TABLE campaign_deliveries(campaign_id int,subscriber_id int,status text,updated_at timestamptz,attempt_count int,message_id text,smtp_code int,error_message text,accepted_at timestamptz,claimed_at timestamptz,retry_email_hash text default '',messenger text,primary key(campaign_id,subscriber_id));
 CREATE TEMP TABLE campaign_delivery_actions(campaign_id int,subscriber_id int,actor_id int,action text,note text,previous_status text,previous_message_id text,previous_error text,previous_smtp_code int,previous_attempt_count int,previous_updated_at timestamptz);
 CREATE TEMP TABLE subscribers(id int,email text,status text);CREATE TEMP TABLE lists(id int,optin text);CREATE TEMP TABLE campaign_lists(campaign_id int,list_id int);CREATE TEMP TABLE subscriber_lists(list_id int,subscriber_id int,status text);
 INSERT INTO campaigns VALUES(1,'finished','regular',true,0,now(),'email');INSERT INTO lists VALUES(1,'single');INSERT INTO campaign_lists VALUES(1,1);
 INSERT INTO subscribers SELECT i,'demo@audit.invalid','enabled' FROM generate_series(1,4)i;
 INSERT INTO subscriber_lists SELECT 1,i,'confirmed' FROM generate_series(1,4)i;
 INSERT INTO campaign_deliveries(campaign_id,subscriber_id,status,updated_at,attempt_count,message_id,error_message) VALUES(1,1,'unknown','2026-01-01Z',1,'m1','interrupted'),(1,2,'failed','2026-01-01Z',1,'m2','smtp_rejected'),(1,3,'unknown','2026-01-01Z',1,'m3','push_unknown')`)
	exec(replyAttemptFixtures)
	exec(`UPDATE campaigns SET reply_mailbox_id=3,headers='[{"X-Other":"ok"},{"Reply-To":"team@audit.invalid"}]';
		INSERT INTO reply_attempts(message_id,mailbox_id,campaign_id,subscriber_id,recipient_hash,attempt) VALUES('m2',3,1,2,'original',1)`)
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	act := func(id int, action string, want int) {
		t.Helper()
		var n int
		if err := tx.QueryRow(q["delivery-action"].Query, 1, id, action, stamp, "demo@audit.invalid", 9, "local case 42").Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d want %d: %v", action, n, want, err)
		}
	}
	act(1, "retry", 0)
	act(1, "mark_accepted", 1)
	act(1, "mark_accepted", 0)
	act(3, "mark_failed", 1)
	act(3, "retry", 0)
	exec(`UPDATE subscriber_lists SET status='unsubscribed' WHERE subscriber_id=2`)
	act(2, "retry", 0)
	exec(`UPDATE subscriber_lists SET status='confirmed'; UPDATE subscribers SET status='disabled' WHERE id=2`)
	act(2, "retry", 0)
	exec(`UPDATE subscribers SET status='enabled'`)
	act(2, "retry", 1)
	act(2, "retry", 0)
	exec(q["claim-delivery"].Query, 1, 2, "demo@audit.invalid", "m4", "")
	var ok bool
	err = tx.QueryRow(`SELECT (SELECT count(*) FROM campaign_delivery_actions)=3 AND (SELECT sent=1 AND status='running' FROM campaigns) AND (SELECT attempt_count=2 AND status='processing' FROM campaign_deliveries WHERE subscriber_id=2)`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("action invariants: %v %v", ok, err)
	}
	// 确认后到实际领取之间更换邮箱，不能把邮件交给另一个地址。
	exec(`UPDATE subscribers SET email='changed@audit.invalid' WHERE id=2;
		UPDATE campaign_deliveries SET status='pending' WHERE subscriber_id=2`)
	var state string
	if err := tx.QueryRow(q["claim-delivery"].Query, 1, 2, "changed@audit.invalid", "m5", "").Scan(&state); err != nil || state != "skipped" {
		t.Fatalf("address changed: %s %v", state, err)
	}
	err = tx.QueryRow(`SELECT count(*)=2 AND bool_or(message_id='m2' AND attempt=1) AND
		bool_or(message_id='m4' AND attempt=2 AND recipient_hash=encode(sha256(convert_to('demo@audit.invalid','UTF8')),'hex'))
		FROM reply_attempts WHERE campaign_id=1 AND subscriber_id=2 AND mailbox_id=3`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("reply attempt history: %v %v", ok, err)
	}
}
