package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"regexp"
	"testing"
)

func TestDeliveryResult(t *testing.T) {
	rejected := &textproto.Error{Code: 550, Msg: "private@example.invalid rejected"}
	for _, tc := range []struct {
		name   string
		err    error
		status string
		code   int
		reason string
	}{
		{"accepted", nil, "accepted", 0, ""},
		{"temporary", &textproto.Error{Code: 451}, "failed", 451, "smtp_rejected"},
		{"permanent", fmt.Errorf("send: %w", rejected), "failed", 550, "smtp_rejected"},
		{"unexpected response", &textproto.Error{Code: 354}, "unknown", 0, "push_unknown"},
		{"invalid code", &textproto.Error{Code: 600}, "unknown", 0, "push_unknown"},
		{"timeout", context.DeadlineExceeded, "unknown", 0, "push_unknown"},
		{"disconnect", io.EOF, "unknown", 0, "push_unknown"},
		{"mixed", fmt.Errorf("push: %w", errors.Join(rejected, io.EOF)), "unknown", 0, "push_unknown"},
		{"postback", errors.New("non-OK response from Postback server: 500"), "unknown", 0, "push_unknown"},
		{"untyped", errors.New("550 private@example.invalid"), "unknown", 0, "push_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, code, reason := deliveryResult(tc.err)
			if status != tc.status || code != tc.code || reason != tc.reason {
				t.Fatalf("got (%q, %d, %q), want (%q, %d, %q)", status, code, reason, tc.status, tc.code, tc.reason)
			}
		})
	}
}

func TestDeliveryMessageID(t *testing.T) {
	for _, tc := range []struct{ from, domain string }{
		{"News <sender@example.invalid>", "example.invalid"},
		{`"a@b"@mail.example.invalid`, "mail.example.invalid"},
		{"invalid", "localhost"},
	} {
		pattern := regexp.MustCompile(`^<[a-zA-Z0-9]{24}@` + regexp.QuoteMeta(tc.domain) + `>$`)
		var previous string
		for range 2 {
			id, err := deliveryMessageID(tc.from)
			if err != nil || !pattern.MatchString(id) || id == previous {
				t.Fatalf("from %q: ID %q, previous %q, err %v", tc.from, id, previous, err)
			}
			previous = id
		}
	}
}
