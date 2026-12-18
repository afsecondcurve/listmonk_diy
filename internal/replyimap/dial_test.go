package replyimap

import (
	"net/netip"
	"testing"
)

func TestPublicOnly(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::1", "::ffff:10.1.1.1", "100.64.0.1", "169.254.169.254", "192.168.1.1", "10.0.0.1", "198.18.0.5", "192.0.2.1", "fc00::1", "64:ff9b::7f00:1", "2001:db8::1", "2002:7f00:1::", "224.0.0.1", "0.1.2.3", "255.255.255.255", "168.63.129.16"} {
		if publicIP(netip.MustParseAddr(s)) {
			t.Errorf("accepted %s", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !publicIP(netip.MustParseAddr(s)) {
			t.Errorf("rejected %s", s)
		}
	}
}

var audit = Config{Host: "imap.audit.invalid", Username: "box@audit.invalid", Password: "synthetic"}

func TestFixtureGate(t *testing.T) {
	for _, addr := range []string{"", "localhost:1234", "127.0.0.1:0", "127.0.0.2:143", "127.0.0.1:143/", "1.1.1.1:143"} {
		t.Setenv("LISTMONK_IMAP_TEST_ADDR", addr)
		if _, err := fixtureAddr(audit); err == nil {
			t.Errorf("accepted %s", addr)
		}
	}
	t.Setenv("LISTMONK_IMAP_TEST_ADDR", "127.0.0.1:1234")
	other := audit
	other.Username = "box@example.invalid"
	if _, err := fixtureAddr(other); err == nil {
		t.Error("accepted other account")
	}
	other = audit
	other.Host = "mail.example.invalid"
	if addr, _ := fixtureAddr(other); addr != "" {
		t.Error("accepted other host")
	}
}
