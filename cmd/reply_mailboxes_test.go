package main

import (
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/labstack/echo/v5"
)

func TestReplyMailboxEmail(t *testing.T) {
	for _, s := range []string{"alice@example.test", "A.b+help@team-1.example.test"} {
		if !validReplyMailboxEmail(s) {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range []string{"", "Alice <a@example.test>", "<a@example.test>", " a@example.test", "a@example.test\n",
		"a\tb@example.test", "a@example.test\r\nBcc: b@example.test", "a@example.test,b@example.test", "{{x}}@example.test",
		`"alice"@example.test`, "a..b@example.test", "a@-example.test", "a@example_test", "a@localhost", strings.Repeat("a", 65) + "@example.test"} {
		if validReplyMailboxEmail(s) {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestReplyMailboxAccess(t *testing.T) {
	r := httptest.NewRequest("POST", "https://example.test/admin/user/reply-mailboxes", nil)
	c := echo.New().NewContext(r, httptest.NewRecorder())
	a := &App{}
	for _, u := range []auth.User{{Type: auth.UserTypeUser}, {Base: auth.Base{ID: 1}, Type: auth.UserTypeAPI}} {
		c.Set(auth.UserHTTPCtxKey, u)
		if echo.StatusCode(a.GetReplyMailboxes(c)) != 403 || echo.StatusCode(a.ChangeReplyMailbox(c)) != 403 {
			t.Fatal("expected human login")
		}
	}
	c.Set(auth.UserHTTPCtxKey, auth.User{Base: auth.Base{ID: 1}, Type: auth.UserTypeUser})
	r.Header.Set("Content-Type", "application/json")
	if echo.StatusCode(a.ChangeReplyMailbox(c)) != 403 {
		t.Fatal("missing custom header")
	}
	r.Header.Set("X-Reply-Mailbox", "1")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if echo.StatusCode(a.ChangeReplyMailbox(c)) != 403 {
		t.Fatal("cross-site change")
	}
}

func TestReplyMailboxStore(t *testing.T) {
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
		CREATE TEMP TABLE users (id int PRIMARY KEY);
		INSERT INTO users VALUES (1),(2);
		CREATE TEMP TABLE user_reply_mailboxes (id serial PRIMARY KEY, user_id int, email text, is_default boolean, UNIQUE(user_id,email));
		CREATE UNIQUE INDEX one_default ON user_reply_mailboxes(user_id) WHERE is_default;`)
	ctx := t.Context()
	change := func(uid int, action string, id int, email string, want error) {
		t.Helper()
		err := changeReplyMailbox(ctx, tx, uid, replyMailboxChange{Action: action, ID: id, Email: email})
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", action, err, want)
		}
	}
	check := func(uid, count, first int) {
		t.Helper()
		rows, err := readReplyMailboxes(ctx, tx, uid)
		if err != nil || len(rows) != count || (count > 0 && (!rows[0].IsDefault || rows[0].ID != first)) {
			t.Fatalf("unexpected mailboxes: %+v, %v", rows, err)
		}
	}
	change(1, "add", 0, "a@example.test", nil)
	change(1, "add", 0, "b@example.test", nil)
	change(2, "add", 0, "a@example.test", nil)
	change(1, "add", 0, "a@example.test", errReplyMailboxDuplicate)
	change(1, "delete", 3, "", sql.ErrNoRows)
	change(1, "default", 3, "", sql.ErrNoRows)
	check(1, 2, 1)
	change(1, "default", 2, "", nil)
	check(1, 2, 2)
	change(1, "delete", 2, "", nil)
	check(1, 1, 1)
	change(1, "delete", 1, "", nil)
	check(1, 0, 0)
	check(2, 1, 3)
}
