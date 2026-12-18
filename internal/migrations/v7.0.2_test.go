package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestDeliveryActionsSchema(t *testing.T) {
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
	fresh := normalize(string(schema))
	ddl := normalize(campaignDeliveryActionsDDL)
	if !strings.Contains(fresh, ddl) {
		t.Fatal("fresh install and upgrade differ for delivery actions")
	}
	// 开发版可能重复运行迁移，只允许有存在性保护的增量建表、建索引和加列。
	for _, stmt := range strings.Split(ddl, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt != "" && !strings.HasPrefix(stmt, "CREATE TABLE IF NOT EXISTS ") &&
			!strings.HasPrefix(stmt, "CREATE INDEX IF NOT EXISTS ") &&
			!strings.HasPrefix(stmt, "ALTER TABLE campaign_deliveries ADD COLUMN IF NOT EXISTS ") {
			t.Errorf("unexpected or unguarded migration statement: %s", stmt)
		}
	}
	before, _, found := strings.Cut(fresh, "CREATE TABLE IF NOT EXISTS campaign_delivery_actions (")
	if !found || !strings.Contains(before, "CREATE TABLE users (") || !strings.Contains(before, "CREATE TABLE IF NOT EXISTS campaign_deliveries (") {
		t.Fatal("fresh install must create delivery actions after users and deliveries")
	}
	for _, clause := range []string{
		"ALTER TABLE campaign_deliveries ADD COLUMN IF NOT EXISTS retry_email_hash TEXT NOT NULL DEFAULT ''",
		"previous_updated_at TIMESTAMPTZ NOT NULL",
		"action TEXT NOT NULL CHECK (action IN ('retry', 'mark_accepted', 'mark_failed'))",
		"actor_id INTEGER REFERENCES users(id) ON DELETE SET NULL",
		"FOREIGN KEY (campaign_id, subscriber_id) REFERENCES campaign_deliveries(campaign_id, subscriber_id) ON DELETE CASCADE",
		"ON campaign_delivery_actions (campaign_id, subscriber_id, id DESC)",
		"ON campaign_deliveries (updated_at DESC, campaign_id DESC, subscriber_id DESC)",
		"ON campaign_deliveries (status, updated_at DESC, campaign_id DESC, subscriber_id DESC)",
	} {
		if !strings.Contains(ddl, clause) {
			t.Errorf("missing delivery action constraint or index: %s", clause)
		}
	}
}
