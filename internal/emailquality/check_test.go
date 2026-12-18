package emailquality

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type fakeDNS struct {
	mu       sync.Mutex
	mx       []*net.MX
	err      error
	ips      map[string][]string
	queries  []string
	deadline bool
}

func (f *fakeDNS) LookupMX(ctx context.Context, host string) ([]*net.MX, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, f.deadline = ctx.Deadline()
	f.queries = append(f.queries, host)
	return f.mx, f.err
}

func (f *fakeDNS) LookupHost(ctx context.Context, host string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, host)
	return f.ips[host], nil
}

func TestLocalChecks(t *testing.T) {
	f := &fakeDNS{}
	c := New()
	c.resolver = f
	for _, tt := range []struct{ addr, quality, dns, reason string }{
		{"Name <a@site.org>", "invalid", "skipped", "invalid_syntax"},
		{"a@x.INVALID", "invalid", "invalid", "invalid_domain"},
		{"a@localhost", "unknown", "reserved", "reserved_domain"},
		{"a@m.localhost", "unknown", "reserved", "reserved_domain"},
		{"a@x.example", "unknown", "reserved", "reserved_domain"},
		{"a@x.test", "unknown", "reserved", "reserved_domain"},
	} {
		r := c.Check(t.Context(), tt.addr, Evidence{Confirmed: true})
		if r.Quality != tt.quality || r.DNS != tt.dns || !slices.Contains(r.Reasons, tt.reason) {
			t.Errorf("%s: %+v", tt.addr, r)
		}
	}
	if len(f.queries) > 0 {
		t.Fatal(f.queries)
	}
}

func TestRouting(t *testing.T) {
	const domain = "xn--fsqu00a.org."
	missing := &net.DNSError{IsNotFound: true}
	ips := map[string][]string{domain: {"2001:db8::1"}, "mx.site.org.": {"192.0.2.1"}}
	cases := []struct {
		f                    fakeDNS
		quality, dns, reason string
		hosts                []string
	}{
		{fakeDNS{mx: []*net.MX{{Host: "."}}}, "invalid", "null_mx", "null_mx", nil},
		{fakeDNS{mx: []*net.MX{{Host: ".", Pref: 10}}}, "unknown", "mx_unresolved", "mx_unresolved", nil},
		{fakeDNS{err: missing, ips: ips}, "risky", "implicit_mx", "implicit_mx", []string{domain}},
		{fakeDNS{err: missing}, "unknown", "unknown", "dns_unknown", []string{domain}},
		{fakeDNS{err: context.DeadlineExceeded, ips: ips}, "unknown", "unknown", "dns_unknown", nil},
		{fakeDNS{mx: []*net.MX{{Host: "a.INVALID."}, {Host: "broken.org."}}, ips: ips}, "unknown", "mx_unresolved", "mx_unresolved", []string{"broken.org."}},
		{fakeDNS{mx: []*net.MX{{Host: "broken.org."}, {Host: "mx.site.org."}}, ips: ips}, "safe", "mx", "confirmed", []string{"broken.org.", "mx.site.org."}},
	}
	for i := range cases {
		tt := &cases[i]
		c := New()
		c.resolver = &tt.f
		r := c.Check(t.Context(), "someone@例子.org", Evidence{Confirmed: true})
		if r.Quality != tt.quality || r.DNS != tt.dns || !slices.Contains(r.Reasons, tt.reason) || !tt.f.deadline || !slices.Equal(tt.f.queries, append([]string{domain}, tt.hosts...)) {
			t.Errorf("want %s/%s, got %+v DNS %+v", tt.quality, tt.dns, r, tt.f.queries)
		}
	}
}

func TestEvidenceAndFlags(t *testing.T) {
	confirmed := Evidence{Confirmed: true}
	c := New()
	c.resolver = &fakeDNS{mx: []*net.MX{{Host: "mx.site.org."}}, ips: map[string][]string{"mx.site.org.": {"192.0.2.1"}}}
	for _, tt := range []struct {
		addr                        string
		evidence                    Evidence
		quality, reason, suggestion string
		role, free, disposable      bool
	}{
		{"person@qq.com", confirmed, "safe", "confirmed", "", false, true, false},
		{"person@gmail.com", Evidence{Accepted: 3}, "unknown", "accepted", "", false, true, false},
		{"person@site.org", Evidence{}, "unknown", "unconfirmed", "", false, false, false},
		{"person@site.org", Evidence{Confirmed: true, Hard: 1}, "risky", "hard_bounce", "", false, false, false},
		{"person@site.org", Evidence{Confirmed: true, Soft: 1}, "risky", "soft_bounce", "", false, false, false},
		{"person@site.org", Evidence{Confirmed: true, BadMailbox: true, Hard: 2}, "invalid", "bad_mailbox", "", false, false, false},
		{" Support+group@Site.org ", confirmed, "risky", "role", "", true, false, false},
		{"person@mailinator.com", confirmed, "risky", "disposable", "", false, false, true},
		{"person@gmial.com", confirmed, "risky", "typo", "gmail.com", false, false, false},
		{"person@qq.con", confirmed, "risky", "typo", "qq.com", false, false, false},
	} {
		r := c.Check(t.Context(), tt.addr, tt.evidence)
		if r.Quality != tt.quality || !slices.Contains(r.Reasons, tt.reason) || r.Suggestion != tt.suggestion || r.Role != tt.role || r.Free != tt.free || r.Disposable != tt.disposable {
			t.Errorf("want %s/%s, got %+v", tt.quality, tt.reason, r)
		}
	}
}

func TestCanceledLookupDoesNotPopulateCache(t *testing.T) {
	f := &fakeDNS{mx: []*net.MX{{Host: "."}}}
	c := New()
	c.resolver = f
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := c.Check(ctx, "a@site.org", Evidence{}); r.Quality != "unknown" || len(f.queries) != 0 {
		t.Fatalf("canceled lookup: %+v, queries %v", r, f.queries)
	}
	if r := c.Check(t.Context(), "a@site.org", Evidence{}); r.DNS != "null_mx" {
		t.Fatalf("cancellation cached: %+v", r)
	}
}

func TestDomainCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeDNS{mx: []*net.MX{{Host: "mx.site.org."}}, ips: map[string][]string{"mx.site.org.": {"192.0.2.1"}}}
		c := New()
		c.resolver = f
		c.Check(t.Context(), "a@site.org", Evidence{Confirmed: true})
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				r := c.Check(t.Context(), "support@SITE.org", Evidence{})
				if r.Quality != "risky" {
					t.Errorf("leaked evidence: %+v", r)
				}
			})
		}
		wg.Wait()
		if len(f.queries) != 2 {
			t.Errorf("cache miss: %d queries", len(f.queries))
		}
		time.Sleep(11 * time.Minute)
		f.mx = []*net.MX{{Host: "."}}
		if r := c.Check(t.Context(), "a@site.org", Evidence{}); r.DNS != "null_mx" {
			t.Fatalf("stale cache: %+v", r)
		}
		for i := range 1100 {
			wg.Go(func() { c.Check(t.Context(), fmt.Sprintf("a@d%d.org", i), Evidence{}) })
		}
		wg.Wait()
		before := len(f.queries)
		for i := range 1100 {
			c.Check(t.Context(), fmt.Sprintf("a@d%d.org", i), Evidence{})
		}
		if len(f.queries)-before < 1100-1024 {
			t.Fatal("cache exceeded 1024 domains")
		}
	})
}
