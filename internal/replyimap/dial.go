package replyimap

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"time"
)

// Config 仅接受域名，不接受 URL、IP 或自定义端口。密码只用于本次会话。
type Config struct{ Host, Username, Password string }

var errConnect = errors.New("IMAP connection failed")
var hostname = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// IsGlobalUnicast 仍包含共享、文档、基准测试及转换网段等特殊地址。
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip)) {
		return false
	}
	for _, prefix := range nonPublic {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// 明文例外必须同时满足运维开关、专用保留域名、合成账号和固定回环地址。
func fixtureAddr(cfg Config) (string, error) {
	if cfg.Host != "imap.audit.invalid" {
		return "", nil
	}
	addr, err := netip.ParseAddrPort(os.Getenv("LISTMONK_IMAP_TEST_ADDR"))
	if err != nil || addr.Addr() != netip.MustParseAddr("127.0.0.1") || addr.Port() == 0 || !strings.HasSuffix(cfg.Username, "@audit.invalid") || strings.Count(cfg.Username, "@") != 1 {
		return "", errConnect
	}
	return addr.String(), nil
}

func dial(ctx context.Context, cfg Config) (net.Conn, error) {
	if len(cfg.Host) > 253 || !hostname.MatchString(cfg.Host) || cfg.Username == "" || cfg.Password == "" || strings.ContainsAny(cfg.Username+cfg.Password, "\x00\r\n") {
		return nil, errConnect
	}
	d := net.Dialer{Timeout: 8 * time.Second}
	if addr, err := fixtureAddr(cfg); err != nil {
		return nil, err
	} else if addr != "" {
		return d.DialContext(ctx, "tcp4", addr)
	}
	// 只解析一次，混合内外网记录也拒绝；拨号不再按域名解析，避免 DNS 重绑定。
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", cfg.Host+".")
	if err != nil || len(ips) == 0 {
		return nil, errConnect
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return nil, errConnect
		}
	}
	td := tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}}
	return td.DialContext(ctx, "tcp", net.JoinHostPort(ips[0].Unmap().String(), "993"))
}
