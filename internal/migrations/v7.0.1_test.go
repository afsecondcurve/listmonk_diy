package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestCampaignDeliveriesSchema(t *testing.T) {
	schema, err := os.ReadFile("../../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(schema), "CREATE TABLE IF NOT EXISTS campaign_deliveries (") {
		t.Fatal("fresh install missing campaign_deliveries")
	}
	const column = "delivery_initialized BOOLEAN NOT NULL DEFAULT false"
	if !strings.Contains(strings.Join(strings.Fields(string(schema)), " "), column) {
		t.Fatal("fresh install missing delivery snapshot flag or default")
	}
	if !strings.Contains(strings.Join(strings.Fields(deliverySnapshotDDL), " "), "ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS "+column) {
		t.Fatal("upgrade must add the snapshot flag idempotently")
	}
	// 忽略注释和排版差异，确保两条安装路径使用相同的表约束和索引。
	normalize := func(sql string) string {
		lines := strings.Split(sql, "\n")
		for i, line := range lines {
			lines[i], _, _ = strings.Cut(line, "--")
		}
		return strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	}
	ddl := normalize(campaignDeliveriesDDL)
	if !strings.Contains(normalize(string(schema)), ddl) {
		t.Error("fresh install and upgrade differ for campaign_deliveries")
	}
	for _, clause := range []string{
		"PRIMARY KEY (campaign_id, subscriber_id)",
		"CHECK (status IN ('pending', 'processing', 'accepted', 'failed', 'unknown', 'skipped'))",
		"REFERENCES campaigns(id) ON DELETE CASCADE",
		"REFERENCES subscribers(id) ON DELETE CASCADE",
		"ON campaign_deliveries (campaign_id, status, subscriber_id)",
		"ON campaign_deliveries (subscriber_id)",
	} {
		if !strings.Contains(ddl, clause) {
			t.Errorf("missing delivery constraint or index: %s", clause)
		}
	}
}
