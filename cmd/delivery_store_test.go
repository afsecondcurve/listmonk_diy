package main

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/knadh/goyesql/v2"
	"github.com/lib/pq"
)

const replyAttemptFixtures = `
 ALTER TABLE campaigns ADD COLUMN headers jsonb DEFAULT '[]', ADD COLUMN reply_mailbox_id int;
 CREATE TEMP TABLE user_reply_mailboxes(id int PRIMARY KEY,user_id int,email text);
 INSERT INTO user_reply_mailboxes VALUES(2,101,'team@audit.invalid'),(3,102,'team@audit.invalid');
 CREATE TEMP TABLE reply_attempts(message_id text PRIMARY KEY,mailbox_id int,campaign_id int,subscriber_id int,recipient_hash text,attempt int,sent_at timestamptz default now());`

func TestDeliveryClaimRecordsReplies(t *testing.T) {
	q, err := goyesql.ParseFile("../queries/campaigns.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(q["claim-delivery"].Query, "INSERT INTO reply_attempts") {
		t.Fatal("claim does not record message identity")
	}
}

// 只在显式指定的测试库中，用事务临时表模拟崩溃前后的持久状态。
func TestDeliveryStore(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	q, err := goyesql.ParseFile("../queries/campaigns.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claim-delivery", "finish-delivery", "recover-deliveries"} {
		if q[name] == nil {
			t.Fatalf("missing %s", name)
		}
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
	CREATE TYPE pg_temp.campaign_status AS ENUM ('draft','running','scheduled','paused','cancelled','finished');
	CREATE TEMP TABLE campaigns(id int PRIMARY KEY,status campaign_status,type text, messenger text, last_subscriber_id int default 0, sent int default 0, to_send int, max_subscriber_id int, started_at timestamptz, send_at timestamptz, updated_at timestamptz, template_id int, delivery_initialized bool default false);
	CREATE TEMP TABLE lists(id int,optin text,uuid uuid);
	CREATE TEMP TABLE templates(id int,body text,is_default bool);
	CREATE TEMP TABLE campaign_media(campaign_id int,media_id int);
	CREATE TEMP TABLE campaign_lists(campaign_id int,list_id int);
	CREATE TEMP TABLE subscribers(id int,status text,email text);
	CREATE TEMP TABLE subscriber_lists(subscriber_id int,list_id int,status text);
	CREATE TEMP TABLE campaign_deliveries(campaign_id int,subscriber_id int,status text default 'pending',messenger text,message_id text,attempt_count int default 0,claimed_at timestamptz,accepted_at timestamptz,updated_at timestamptz,error_message text,smtp_code int,retry_email_hash text not null default '',primary key (campaign_id,subscriber_id));
	INSERT INTO campaigns(id,status,type,messenger) VALUES(1,'running','regular','email');
	INSERT INTO lists VALUES(1,'single'),(2,'double');INSERT INTO campaign_lists VALUES(1,1),(1,2);
	INSERT INTO subscribers SELECT i,'enabled','test@audit.invalid' FROM generate_series(1,6)i;
	INSERT INTO subscriber_lists VALUES(1,1,'confirmed'),(1,2,'confirmed'),(2,2,'confirmed'),(3,1,'confirmed'),(4,2,'unconfirmed'),(5,1,'confirmed');`)
	exec(replyAttemptFixtures)
	assertInt := func(query string, want int, args ...any) {
		t.Helper()
		var got int
		if err := tx.QueryRow(query, args...).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: got %d, want %d", query, got, want)
		}
	}
	exec(q["next-campaigns"].Query, pq.Array([]int{}))
	assertInt(`SELECT to_send FROM campaigns`, 4)
	claim := func(id int, want string) {
		t.Helper()
		var state string
		err := tx.QueryRow(q["claim-delivery"].Query, 1, id, "test@audit.invalid", "<m@audit.invalid>", "").Scan(&state)
		if err == sql.ErrNoRows && want == "" {
			return
		}
		if err != nil || state != want {
			t.Fatalf("claim %d: %s %v", id, state, err)
		}
	}
	claim(1, "processing")
	claim(1, "")
	for range 2 {
		exec(q["finish-delivery"].Query, 1, 1, "accepted", 0, "")
	}
	assertInt(`SELECT sent FROM campaigns`, 1)
	assertInt(`SELECT count(*) FROM reply_attempts`, 0)
	exec(`UPDATE campaigns SET reply_mailbox_id=3, headers='[{"Reply-To":"wrong@audit.invalid"}]'`)
	claim(2, "processing")
	assertInt(`SELECT count(*) FROM reply_attempts`, 0)
	exec(`UPDATE campaigns SET headers='[{"Reply-To":"team@audit.invalid"}]'`)
	exec(q["recover-deliveries"].Query, 0)
	exec(`UPDATE subscriber_lists SET status='unsubscribed' WHERE subscriber_id=3; INSERT INTO subscriber_lists VALUES(6,1,'confirmed')`)
	exec(q["next-campaigns"].Query, pq.Array([]int{}))
	claim(1, "")
	claim(2, "")
	claim(3, "skipped")
	claim(6, "")
	assertInt(`SELECT count(*) FROM reply_attempts`, 0)
	assertInt(`SELECT count(*) FROM campaign_deliveries WHERE status='unknown'`, 1)
	assertInt(`SELECT count(*) FROM campaign_deliveries WHERE status='pending'`, 1)
	// 过时的结束回调不能覆盖未处理完的任务，也不能撤销操作员的取消。
	exec(q["update-campaign-status"].Query, 1, "finished")
	assertInt(`SELECT count(*) FROM campaigns WHERE status='running'`, 1)
	exec(q["update-campaign-status"].Query, 1, "paused")
	claim(5, "")
	exec(q["update-campaign-status"].Query, 1, "cancelled")
	assertInt(`SELECT count(*) FROM campaign_deliveries WHERE status='skipped'`, 2)
	exec(q["update-campaign-status"].Query, 1, "finished")
	exec(q["update-campaign-status"].Query, 1, "paused")
	assertInt(`SELECT count(*) FROM campaigns WHERE status='cancelled'`, 1)
	// 旧任务缺少完整投递记录，不能拿旧游标推断哪些邮件没有发送。
	exec(`INSERT INTO campaigns(id,status,type,messenger,started_at,sent) VALUES(2,'running','regular','email',now(),1); INSERT INTO campaign_lists VALUES(2,1)`)
	exec(q["next-campaigns"].Query, pq.Array([]int{}))
	assertInt(`SELECT count(*) FROM campaign_deliveries WHERE campaign_id=2`, 0)
	assertInt(`SELECT count(*) FROM campaigns WHERE id=2 AND status='paused'`, 1)
	exec(q["update-campaign-status"].Query, 2, "running")
	assertInt(`SELECT count(*) FROM campaigns WHERE id=2 AND status='paused'`, 1)
}
