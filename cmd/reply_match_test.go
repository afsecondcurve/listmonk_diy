package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/replyimap"
)

func TestRecordIMAPReplySkip(t *testing.T) {
	// 这些输入无需访问数据库，尤其不能将退信混入客户回复。
	for _, change := range []func(*replyimap.Message){
		func(m *replyimap.Message) { m.Kind = "bounce" },
		func(m *replyimap.Message) { m.Kind = "unknown" },
		func(m *replyimap.Message) { m.UID = 0 },
		func(m *replyimap.Message) { m.Validity = 0 },
		func(m *replyimap.Message) { m.ID = "" },
		func(m *replyimap.Message) { m.From = "" },
		func(m *replyimap.Message) { m.Parent = "" },
		func(m *replyimap.Message) { m.Parent = m.ID },
	} {
		m := replyimap.Message{UID: 1, Validity: 1, ID: "<r@test>", Parent: "<a@test>", From: "a@example.test", Kind: "human"}
		change(&m)
		if ok, err := new(App).recordIMAPReply(t.Context(), 1, 1, m); ok || err != nil {
			t.Fatalf("unexpected record %v, %v", ok, err)
		}
	}
}

func TestRecordIMAPReplySQL(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
	}
	db, err := sqlx.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx := db.MustBegin()
	defer tx.Rollback()
	tx.MustExec(`SET LOCAL search_path TO pg_temp;
		CREATE TEMP TABLE reply_imap_settings(mailbox_id int PRIMARY KEY, enabled bool, revision bigint);
		INSERT INTO reply_imap_settings VALUES (1,true,7),(2,true,7);
		CREATE TEMP TABLE reply_attempts(message_id text PRIMARY KEY, mailbox_id int, recipient_hash text);
		INSERT INTO reply_attempts SELECT id, box, encode(sha256(convert_to(lower(email),'UTF8')),'hex')
		FROM (VALUES ('<a@test>',1,'a@example.test'),('<b@test>',1,'b@example.test'),
		             ('<c@test>',1,'a@example.test'),('<d@test>',2,'a@example.test')) AS v(id,box,email);
		CREATE TEMP TABLE campaign_replies(mailbox_id int, original_id text, reply_hash text, uidvalidity bigint,
			uid bigint, kind text, subject text, received_at timestamptz NOT NULL,
			UNIQUE(mailbox_id,reply_hash), UNIQUE(mailbox_id,uidvalidity,uid));`)
	ctx := t.Context()
	m := replyimap.Message{UID: 1<<32 - 1, Validity: 1<<32 - 1, ID: "<r@test>", From: "A@example.test",
		Parent: "<a@test>", Kind: "human", Subject: strings.Repeat("信", 301), Date: time.Unix(1800000000, 0)}
	check := func(name string, msg replyimap.Message, rev int64, want bool) {
		t.Helper()
		ok, err := insertIMAPReply(ctx, tx, 1, rev, msg)
		if err != nil || ok != want {
			t.Fatalf("%s: got %v, %v; want %v", name, ok, err, want)
		}
	}
	check("stale configuration", m, 6, false)
	tx.MustExec(`UPDATE reply_imap_settings SET enabled=false WHERE mailbox_id=1`)
	check("disabled", m, 7, false)
	tx.MustExec(`UPDATE reply_imap_settings SET enabled=true WHERE mailbox_id=1`)
	for _, tc := range []struct {
		name, parent string
		refs         []string
	}{
		{"case-sensitive", "<A@test>", nil},
		{"different sender", "<b@test>", nil},
		{"different mailbox", "<d@test>", nil},
		{"unknown parent without known references", "<unknown@test>", []string{"<other@test>"}},
		{"conflicting sender", "<a@test>", []string{"<b@test>"}},
		{"conflicting mailbox", "<a@test>", []string{"<d@test>"}},
		{"two sends to same address", "", []string{"<a@test>", "<c@test>"}},
	} {
		bad := m
		bad.Parent, bad.References = tc.parent, tc.refs
		check(tc.name, bad, 7, false)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := insertIMAPReply(canceled, tx, 1, 7, m); ok || err == nil {
		t.Fatal("canceled write must signal failure")
	}
	check("direct after retry", m, 7, true)
	var original, hash, subject, kind string
	var date time.Time
	if err := tx.QueryRow(`SELECT original_id,reply_hash,subject,kind,received_at FROM campaign_replies`).Scan(&original, &hash, &subject, &kind, &date); err != nil {
		t.Fatal(err)
	}
	if original != m.Parent || hash != fmt.Sprintf("%x", sha256.Sum256([]byte(m.ID))) || subject != strings.Repeat("信", 300) || kind != m.Kind || !date.Equal(m.Date) {
		t.Fatal("incorrect reply metadata")
	}
	m.Validity = 1
	check("duplicate Message-ID after UID reset", m, 7, false)
	m.ID, m.Parent, m.Kind, m.Date = "<next@test>", "<r@test>", "auto", time.Time{}
	check("same thread after UID reset", m, 7, true)
	m.ID, m.Parent, m.References = "<last@test>", "", []string{"<a@test>", "<next@test>", "<unknown@test>"}
	check("duplicate UID", m, 7, false)
	m.UID = 2
	check("references resolve to one original", m, 7, true)
	m.UID, m.ID, m.Parent = 4, "<more@test>", "<unknown@test>"
	check("unknown parent with unique references", m, 7, true)
	tx.MustExec(`DELETE FROM reply_imap_settings WHERE mailbox_id=1`)
	m.UID, m.ID = 3, "<deleted@test>"
	check("unbound", m, 7, false)
}
