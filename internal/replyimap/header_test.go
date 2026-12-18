package replyimap

import (
	"slices"
	"strings"
	"testing"
)

const reply = "From: Demo <DEMO@Audit.invalid>\r\nMessage-ID: <R@audit.invalid>\r\nIn-Reply-To: <A@audit.invalid>\r\nReferences: <B@audit.invalid>\r\n <A@audit.invalid>\r\nDate: Fri, 18 Dec 2026 10:00:00 +0800\r\nSubject: =?UTF-8?B?5L2g5aW9?=\r\n"

func TestParseReply(t *testing.T) {
	for extra, kind := range map[string]string{
		"":                                 "human",
		"Auto-Submitted: auto-replied\r\n": "auto",
		"Return-Path: <>\r\nAuto-Submitted: auto-generated\r\n":           "bounce",
		"Content-Type: multipart/report; report-type=delivery-status\r\n": "bounce",
	} {
		m, ok := parseHeader([]byte(reply + extra + "\r\n"))
		if !ok || m.From != "demo@audit.invalid" || m.Kind != kind || m.ID != "<R@audit.invalid>" || m.Parent != "<A@audit.invalid>" || !slices.Equal(m.References, []string{"<B@audit.invalid>", "<A@audit.invalid>"}) || m.Subject != "你好" || m.Date.IsZero() {
			t.Errorf("%s: %+v", kind, m)
		}
	}
}

func TestAmbiguousHeader(t *testing.T) {
	for _, bad := range []string{
		reply + "From: a@audit.invalid\r\n",
		reply + "From : a@audit.invalid\r\n",
		reply + "In-Reply-To: <C@audit.invalid>\r\n",
		reply + "Message-ID: <C@audit.invalid>\r\n",
		strings.Replace(reply, "Demo", "a@audit.invalid, Demo", 1),
		strings.Replace(reply, "<R@audit.invalid>", "", 1),
		strings.Replace(reply, "<A@audit.invalid>", "<a@b> <b@c>", 1),
		strings.Replace(reply, "<A@audit.invalid>", "broken", 1),
		strings.Replace(reply, "<B@audit.invalid>", "broken", 1),
	} {
		if _, ok := parseHeader([]byte(bad + "\r\n")); ok {
			t.Errorf("accepted ambiguous header %q", bad)
		}
	}
}
