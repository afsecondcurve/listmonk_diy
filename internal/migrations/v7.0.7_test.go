package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestDeliverySearchIndexes(t *testing.T) {
	for _, path := range []string{"../../schema.sql", "v7.0.7.go"} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, clause := range []string{
			"CREATE EXTENSION IF NOT EXISTS pg_trgm",
			"CREATE INDEX IF NOT EXISTS idx_subscribers_email_trgm ON subscribers USING gin (lower(email) gin_trgm_ops)",
			"CREATE INDEX IF NOT EXISTS idx_deliveries_message_trgm ON campaign_deliveries USING gin (lower(message_id) gin_trgm_ops)",
		} {
			if !strings.Contains(string(body), clause) {
				t.Errorf("%s missing %s", path, clause)
			}
		}
	}
}
