package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestSubscriberToolsSchema(t *testing.T) {
	schema, err := os.ReadFile("../../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	normalize := func(sql string) string {
		lines := strings.Split(sql, "\n")
		for i, line := range lines {
			lines[i], _, _ = strings.Cut(line, "--")
		}
		return strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	}
	fresh, ddl := normalize(string(schema)), normalize(subscriberToolsDDL)
	if !strings.Contains(fresh, ddl) {
		t.Fatal("fresh install and upgrade differ for subscriber tools")
	}
	for _, stmt := range strings.Split(ddl, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt != "" && !strings.HasPrefix(stmt, "CREATE TABLE IF NOT EXISTS ") &&
			!strings.HasPrefix(stmt, "CREATE INDEX IF NOT EXISTS ") {
			t.Errorf("unexpected or unguarded migration statement: %s", stmt)
		}
	}
	for _, clause := range []string{
		"subscriber_id INTEGER NOT NULL REFERENCES subscribers(id) ON DELETE CASCADE",
		"tag TEXT NOT NULL CHECK (char_length(tag) BETWEEN 1 AND 40 AND tag ~ '[^[:space:]]')",
		"PRIMARY KEY (subscriber_id, tag)",
		"ON subscriber_tags (tag, subscriber_id)",
		"user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE",
		"name TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80)",
		"filters JSONB NOT NULL",
		"UNIQUE (user_id, name)",
		"user_id INTEGER REFERENCES users(id) ON DELETE SET NULL",
		"total INTEGER DEFAULT 0, imported INTEGER DEFAULT 0, invalid INTEGER DEFAULT 0, duplicates INTEGER DEFAULT 0, existing INTEGER DEFAULT 0",
		"ON subscriber_imports (user_id, id DESC)",
	} {
		if !strings.Contains(ddl, clause) {
			t.Errorf("missing subscriber migration clause: %s", clause)
		}
	}
	for table, parent := range map[string]string{
		"subscriber_tags":     "subscribers",
		"subscriber_segments": "users",
		"subscriber_imports":  "users",
	} {
		before, _, found := strings.Cut(fresh, "DROP TABLE IF EXISTS "+parent+" CASCADE;")
		if !found || !strings.Contains(before, "DROP TABLE IF EXISTS "+table+" CASCADE;") {
			t.Errorf("must drop %s before %s", table, parent)
		}
		before, _, found = strings.Cut(fresh, "CREATE TABLE IF NOT EXISTS "+table+" (")
		if !found || !strings.Contains(before, "CREATE TABLE "+parent+" (") {
			t.Errorf("must create %s after %s", table, parent)
		}
	}
}
