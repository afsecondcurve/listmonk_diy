package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestEmailQualitySchema(t *testing.T) {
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
	fresh, ddl := normalize(string(schema)), normalize(emailQualityDDL)
	before, _, found := strings.Cut(fresh, ddl)
	if !found || !strings.Contains(before, "CREATE TABLE IF NOT EXISTS subscriber_imports (") {
		t.Fatal("fresh install must include the email quality migration after subscriber_imports")
	}
	for _, stmt := range strings.Split(ddl, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt != "" && !strings.HasPrefix(stmt, "CREATE TABLE IF NOT EXISTS ") &&
			!strings.HasPrefix(stmt, "CREATE INDEX IF NOT EXISTS ") {
			t.Errorf("unexpected or unguarded migration statement: %s", stmt)
		}
	}
	for _, clause := range []string{
		"CREATE TABLE IF NOT EXISTS email_quality_jobs ( id BIGSERIAL PRIMARY KEY, user_id INTEGER REFERENCES users(id) ON DELETE SET NULL, import_id BIGINT REFERENCES subscriber_imports(id) ON DELETE SET NULL,",
		"scope TEXT NOT NULL, total INTEGER NOT NULL DEFAULT 0, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), finished_at TIMESTAMPTZ )",
		"CREATE TABLE IF NOT EXISTS email_quality_items ( job_id BIGINT NOT NULL REFERENCES email_quality_jobs(id) ON DELETE CASCADE, subscriber_id INTEGER NOT NULL REFERENCES subscribers(id) ON DELETE CASCADE,",
		"email_hash TEXT NOT NULL, result JSONB, checked_at TIMESTAMPTZ, expires_at TIMESTAMPTZ, PRIMARY KEY (job_id, subscriber_id)",
		"ON email_quality_items (subscriber_id, job_id DESC) WHERE checked_at IS NOT NULL;",
		"ON email_quality_items (job_id, subscriber_id) WHERE checked_at IS NULL;",
		"ON email_quality_jobs (id) WHERE finished_at IS NULL;",
		"CREATE TABLE IF NOT EXISTS subscriber_email_evidence ( subscriber_id INTEGER PRIMARY KEY REFERENCES subscribers(id) ON DELETE CASCADE, email_hash TEXT NOT NULL, confirmed_at TIMESTAMPTZ )",
	} {
		if !strings.Contains(ddl, clause) {
			t.Errorf("missing email quality schema clause: %s", clause)
		}
	}
}
