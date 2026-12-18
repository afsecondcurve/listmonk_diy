package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestReplyMailboxSchema(t *testing.T) {
	schema, err := os.ReadFile("../../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	before, _, found := strings.Cut(strings.ReplaceAll(string(schema), "\r\n", "\n"), strings.TrimSpace(replyMailboxDDL))
	if !found || !strings.Contains(before, "CREATE TABLE users (") {
		t.Fatal("fresh install must include the reply mailbox migration after users")
	}
	ddl := strings.Join(strings.Fields(replyMailboxDDL), " ")
	for _, clause := range []string{
		"CREATE TABLE IF NOT EXISTS user_reply_mailboxes ( id SERIAL PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,",
		"email TEXT NOT NULL, is_default BOOLEAN NOT NULL DEFAULT FALSE, UNIQUE (user_id, email)",
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_user_reply_mailboxes_default ON user_reply_mailboxes (user_id) WHERE is_default;",
	} {
		if !strings.Contains(ddl, clause) {
			t.Errorf("missing constraint: %s", clause)
		}
	}
}
