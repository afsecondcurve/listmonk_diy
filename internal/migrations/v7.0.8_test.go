package migrations

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/knadh/goyesql/v2"
	_ "github.com/lib/pq"
)

func TestTemplateVersionSchema(t *testing.T) {
	raw, err := os.ReadFile("../../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(raw), "\r\n", "\n"), strings.TrimSpace(templateVersionsDDL)) {
		t.Fatal("template history schema differs between installation and upgrade")
	}
}

func TestTemplateVersionSQL(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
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
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(stmt string, want int) {
		t.Helper()
		var got int
		if err := tx.QueryRow(stmt).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %d, want %d, err=%v", stmt, got, want, err)
		}
	}
	exec(`SET LOCAL search_path TO pg_temp;
	CREATE TYPE pg_temp.template_type AS ENUM ('campaign','campaign_visual','tx');
	CREATE TEMP TABLE users(id integer PRIMARY KEY, name text);
	CREATE TEMP TABLE templates(id serial PRIMARY KEY, name text, type template_type, subject text, body text, body_source text, updated_at timestamptz);
	INSERT INTO users VALUES(1,'Writer');
	INSERT INTO templates(name, type,subject, body) VALUES('Original','campaign','','initial');`)
	exec(templateVersionsDDL)
	exec(templateVersionsDDL)
	check("SELECT count(*) FROM template_versions WHERE version=1 AND created_by IS NULL AND body='initial'", 1)
	q, err := goyesql.ParseFile("../../queries/templates.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(q["create-template"].Query, "Layout", "campaign_visual", "", "HTML1", "JSON1", 1, "created")
	exec(q["update-template"].Query, 2, "Layout", "", "HTML2", "JSON2", 1, 1, "changed", 0)
	exec(q["update-template"].Query, 2, "Stale", "", "stale", "JSON3", 1, 1, "stale", 0)
	check("SELECT count(*) FROM templates WHERE id=2 AND version=2 AND body='HTML2'", 1)
	check("SELECT count(*) FROM template_versions WHERE template_id=2", 2)
	exec("SAVEPOINT failed")
	if _, err := tx.Exec(q["update-template"].Query, 2, "Broken", "", "wrong", "invalid", 2, 999, "", 0); err == nil {
		t.Fatal("expected FK failure")
	}
	exec("ROLLBACK TO SAVEPOINT failed")
	check("SELECT version FROM templates WHERE id=2", 2)
	exec(q["update-template"].Query, 2, "Layout", "", "HTML1", "JSON1", 2, 1, "restored", 1)
	check("SELECT count(*) FROM template_versions WHERE version=3 AND restored_from=1 AND body_source='JSON1' AND body='HTML1'", 1)
	exec("DELETE FROM users WHERE id=1")
	check("SELECT count(*) FROM template_versions WHERE created_by IS NULL", 4)
	exec("DELETE FROM templates WHERE id=2")
	check("SELECT count(*) FROM template_versions", 1)
}
