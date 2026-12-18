package main

import (
	"testing"
	"time"

	"github.com/knadh/koanf/v2"
	"github.com/knadh/listmonk/internal/messenger/email"
)

func TestSMTPMessageRetryDelay(t *testing.T) {
	for _, key := range []string{"msg_retry_delay", "message_retry_delay"} {
		item := koanf.New(".")
		if err := item.Set(key, "2s"); err != nil {
			t.Fatal(err)
		}
		var s email.Server
		if err := decodeSMTPServer(item, &s); err != nil {
			t.Fatal(err)
		}
		if s.MessageRetryDelay != 2*time.Second {
			t.Errorf("%s: got %s", key, s.MessageRetryDelay)
		}
	}
}
