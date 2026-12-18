package emailquality

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"time"
)

type resolver interface {
	LookupMX(context.Context, string) ([]*net.MX, error)
	LookupHost(context.Context, string) ([]string, error)
}

type Checker struct {
	resolver resolver
	mu       sync.Mutex
	cache    map[string]entry
}

type entry struct {
	status  string
	expires time.Time
}

func New() *Checker { return &Checker{resolver: net.DefaultResolver, cache: make(map[string]entry)} }

func reserved(domain string) string {
	switch domain[strings.LastIndexByte(domain, '.')+1:] {
	case "invalid":
		return "invalid"
	case "example", "test", "localhost":
		return "reserved"
	}
	return ""
}

func (c *Checker) dns(ctx context.Context, domain string) string {
	if status := reserved(domain); status != "" {
		return status
	}
	c.mu.Lock()
	cached, ok := c.cache[domain]
	c.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.status
	}
	if ctx.Err() != nil {
		return "unknown"
	}
	status := c.lookup(ctx, domain)
	if ctx.Err() != nil {
		return "unknown"
	}
	// 标准库不提供 DNS TTL。正常结果复用 10 分钟，暂时失败仅复用 30 秒。
	ttl := 10 * time.Minute
	if status == "unknown" || status == "mx_unresolved" {
		ttl = 30 * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.cache[domain]; !exists && len(c.cache) >= 1024 {
		for key := range c.cache {
			delete(c.cache, key)
			break
		}
	}
	// 域名可能是完整邮件地址的子串，避免缓存持有原始地址。
	c.cache[strings.Clone(domain)] = entry{status: status, expires: time.Now().Add(ttl)}
	return status
}

func (c *Checker) lookup(ctx context.Context, domain string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// 使用绝对域名，避免系统搜索后缀影响结果。
	mx, err := c.resolver.LookupMX(ctx, domain+".")
	if err != nil {
		var de *net.DNSError
		if !errors.As(err, &de) || !de.IsNotFound || len(mx) > 0 {
			return "unknown"
		}
	}
	// IsNotFound 不区分 NXDOMAIN 和 NODATA。检查隐式 MX，失败仍不能证明邮箱无效。
	if len(mx) == 0 {
		if c.hasAddress(ctx, domain) {
			return "implicit_mx"
		}
		return "unknown"
	}
	if len(mx) == 1 && mx[0].Host == "." && mx[0].Pref == 0 {
		return "null_mx"
	}
	// 限制单域查询量，未能验证目标时保留未知状态。
	for _, record := range mx[:min(5, len(mx))] {
		host := strings.ToLower(strings.TrimSuffix(record.Host, "."))
		if host != "" && reserved(host) == "" && c.hasAddress(ctx, host) {
			return "mx"
		}
	}
	return "mx_unresolved"
}

func (c *Checker) hasAddress(ctx context.Context, domain string) bool {
	ips, err := c.resolver.LookupHost(ctx, domain+".")
	return err == nil && len(ips) > 0
}
