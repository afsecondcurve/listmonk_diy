package main

import (
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/labstack/echo/v5"
)

func TestSubscriberTagValidation(t *testing.T) {
	for raw, want := range map[string]string{
		"  Ab C　": "Ab C", "abc": "abc", "ABC": "ABC", "   ": "", "a\n": "",
		"\t1": "", "a\x00b": "", "a\u0085b": "", "\xff": "",
		strings.Repeat("字", 41): "", strings.Repeat("🌷", 40): strings.Repeat("🌷", 40),
	} {
		if got, ok := normalizeSubscriberTag(raw); got != want || ok != (want != "") {
			t.Errorf("%q: got %q, %v; want %q", raw, got, ok, want)
		}
	}
}

func TestSubscriberTagAccess(t *testing.T) {
	u := auth.User{Base: auth.Base{ID: 8}, Type: auth.UserTypeUser, PermissionsMap: map[string]struct{}{auth.PermSubscribersGet: {}}}
	r := httptest.NewRequest("POST", "https://example.invalid/admin/subscribers/1/tags", nil)
	c := echo.New().NewContext(r, httptest.NewRecorder())
	a := &App{}
	check := func(read, write bool) {
		t.Helper()
		v := adminView{Profile: u}
		if v.CanViewSubscriberTags() != read || v.CanManageSubscriberTags() != write {
			t.Fatalf("unexpected access; want read=%v write=%v", read, write)
		}
		c.Set(auth.UserHTTPCtxKey, u)
		if !read && echo.StatusCode(a.GetSubscriberTags(c)) != 403 {
			t.Fatal("unauthorized read")
		}
		if echo.StatusCode(a.UpdateSubscriberTags(c)) != 403 {
			t.Fatal("unauthorized or unsafe write")
		}
	}
	check(false, false)
	u.PermissionsMap[auth.PermSubscribersGetAll] = struct{}{}
	check(true, false)
	u.PermissionsMap[auth.PermSubscribersManage] = struct{}{}
	check(true, false)
	u.PermissionsMap[auth.PermListManageAll] = struct{}{}
	check(true, true)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Subscriber-Tags", "1")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	check(true, true)
	delete(u.PermissionsMap, auth.PermSubscribersManage)
	check(true, false)
	u.PermissionsMap[auth.PermSubscribersManage] = struct{}{}
	u.Type = auth.UserTypeAPI
	check(false, false)
}

func TestSubscriberTagStore(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL database")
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
	if _, err := tx.Exec(`SET LOCAL search_path TO pg_temp;
		CREATE TEMP TABLE subscribers (id int PRIMARY KEY);
		CREATE TEMP TABLE subscriber_lists (subscriber_id int, list_id int);
		CREATE TEMP TABLE subscriber_tags (subscriber_id int, tag text, PRIMARY KEY(subscriber_id,tag));
		INSERT INTO subscribers VALUES (1),(2),(3);
		INSERT INTO subscriber_lists VALUES (1,7),(2,7),(3,8);
		INSERT INTO subscriber_tags VALUES (2,'Visible'),(3,'Hidden');
		INSERT INTO subscriber_tags SELECT 1, i::text FROM generate_series(1,18) i`); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, tag := range []string{"vip", "VIP", "vip"} {
		if err := changeSubscriberTag(ctx, tx, 1, "add", tag); err != nil {
			t.Fatal(err)
		}
	}
	if !errors.Is(changeSubscriberTag(ctx, tx, 1, "add", "new"), errSubscriberTagLimit) {
		t.Fatal("allowed more than 20 tags")
	}
	if err := changeSubscriberTag(ctx, tx, 1, "remove", "VIP"); err != nil {
		t.Fatal(err)
	}
	data, err := readSubscriberTags(ctx, tx, 1, false, []int{7})
	if err != nil || len(data.Tags) != 19 || !slices.Contains(data.Tags, "vip") || !slices.Equal(data.Suggestions, []string{"Visible"}) {
		t.Fatalf("scoped tags: %+v, %v", data, err)
	}
	if _, err := readSubscriberTags(ctx, tx, 3, false, []int{7}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("returned inaccessible contact")
	}
	if _, err := readSubscriberTags(ctx, tx, 1, false, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("empty list permissions granted access")
	}
	data, err = readSubscriberTags(ctx, tx, 1, true, nil)
	if err != nil || !slices.Contains(data.Suggestions, "Hidden") {
		t.Fatalf("unrestricted tags: %+v, %v", data, err)
	}
}
