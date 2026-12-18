package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestCampaignRepliesSchema(t *testing.T) {
	schema, err := os.ReadFile("../../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	before, _, found := strings.Cut(strings.ReplaceAll(string(schema), "\r\n", "\n"), strings.TrimSpace(campaignRepliesDDL))
	if !found || !strings.Contains(before, strings.TrimSpace(replyMailboxDDL)) || !strings.Contains(before, "CREATE TABLE IF NOT EXISTS campaign_deliveries (") {
		t.Fatal("fresh install must include the reply migration after mailboxes and deliveries")
	}
	ddl := strings.Join(strings.Fields(campaignRepliesDDL), " ")
	for _, clause := range []string{
		"ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS reply_mailbox_id INTEGER REFERENCES user_reply_mailboxes(id) ON DELETE SET NULL;",
		"CREATE TABLE IF NOT EXISTS reply_imap_settings ( mailbox_id INTEGER PRIMARY KEY REFERENCES user_reply_mailboxes(id) ON DELETE CASCADE,",
		"host TEXT NOT NULL, secret BYTEA NOT NULL, enabled BOOLEAN NOT NULL DEFAULT FALSE,",
		"uidvalidity BIGINT NOT NULL DEFAULT 0, last_uid BIGINT NOT NULL DEFAULT 0,",
		"CREATE SEQUENCE IF NOT EXISTS reply_imap_revisions;",
		"next_sync TIMESTAMPTZ NOT NULL DEFAULT NOW(), revision BIGINT NOT NULL DEFAULT nextval('reply_imap_revisions')",
		"CREATE TABLE IF NOT EXISTS reply_attempts ( message_id TEXT PRIMARY KEY, mailbox_id INTEGER REFERENCES user_reply_mailboxes(id) ON DELETE SET NULL,",
		"recipient_hash TEXT NOT NULL, attempt INTEGER NOT NULL, sent_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),",
		"FOREIGN KEY (campaign_id, subscriber_id) REFERENCES campaign_deliveries(campaign_id, subscriber_id) ON DELETE CASCADE",
		"CREATE TABLE IF NOT EXISTS campaign_replies ( id BIGSERIAL PRIMARY KEY, mailbox_id INTEGER NOT NULL REFERENCES user_reply_mailboxes(id) ON DELETE CASCADE,",
		"original_id TEXT NOT NULL REFERENCES reply_attempts(message_id) ON DELETE CASCADE,",
		"UNIQUE (mailbox_id, reply_hash), UNIQUE (mailbox_id, uidvalidity, uid)",
	} {
		if !strings.Contains(ddl, clause) {
			t.Errorf("missing constraint: %s", clause)
		}
	}
}
