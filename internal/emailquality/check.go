// Package emailquality 评估地址风险，不探测邮箱账户，也不判断发送资格。
package emailquality

import (
	"context"
	"slices"
	"strings"

	"github.com/knadh/listmonk/internal/utils"
	"golang.org/x/net/idna"
)

// Evidence 中只有可靠且对应当前地址的邮箱无效证据才可设置 BadMailbox。
type Evidence struct {
	Confirmed            bool
	BadMailbox           bool
	Hard, Soft, Accepted int
}

type Result struct {
	Quality    string   `json:"quality"`
	Reasons    []string `json:"reasons"`
	Role       bool     `json:"role"`
	Free       bool     `json:"free"`
	Disposable bool     `json:"disposable"`
	Suggestion string   `json:"suggestion"`
	DNS        string   `json:"dns"`
}

type Provider interface {
	Check(context.Context, string, Evidence) Result
}

func (c *Checker) Check(ctx context.Context, email string, e Evidence) Result {
	addr, err := utils.SanitizeEmail(email)
	local, raw, _ := strings.Cut(addr, "@")
	domain, idnaErr := idna.Lookup.ToASCII(raw)
	if err != nil || idnaErr != nil || domain == "" || len(domain) > 253 || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return Result{Quality: "invalid", DNS: "skipped", Reasons: []string{"invalid_syntax"}}
	}
	base, _, _ := strings.Cut(local, "+")
	r := Result{
		DNS:        c.dns(ctx, domain),
		Role:       slices.Contains(roles, base),
		Free:       slices.Contains(freeDomains, domain),
		Disposable: slices.Contains(disposableDomains, domain),
		Suggestion: typos[domain],
	}
	switch r.DNS {
	case "invalid":
		r.Reasons = append(r.Reasons, "invalid_domain")
	case "reserved":
		r.Reasons = append(r.Reasons, "reserved_domain")
	case "null_mx", "implicit_mx", "mx_unresolved":
		r.Reasons = append(r.Reasons, r.DNS)
	case "unknown":
		r.Reasons = append(r.Reasons, "dns_unknown")
	}
	if e.BadMailbox {
		r.Reasons = append(r.Reasons, "bad_mailbox")
	}
	if r.Role {
		r.Reasons = append(r.Reasons, "role")
	}
	if r.Disposable {
		r.Reasons = append(r.Reasons, "disposable")
	}
	if r.Suggestion != "" {
		r.Reasons = append(r.Reasons, "typo")
	}
	if e.Hard > 0 {
		r.Reasons = append(r.Reasons, "hard_bounce")
	}
	if e.Soft > 0 {
		r.Reasons = append(r.Reasons, "soft_bounce")
	}
	if e.Accepted > 0 {
		r.Reasons = append(r.Reasons, "accepted")
	}
	if e.Confirmed {
		r.Reasons = append(r.Reasons, "confirmed")
	} else {
		r.Reasons = append(r.Reasons, "unconfirmed")
	}

	// 通道接受不等于送达；免费邮箱本身不是风险。普通退信不足以证明地址无效。
	switch {
	case e.BadMailbox || r.DNS == "invalid" || r.DNS == "null_mx":
		r.Quality = "invalid"
	case r.Role || r.Disposable || r.Suggestion != "" || e.Hard > 0 || e.Soft > 0 || r.DNS == "implicit_mx":
		r.Quality = "risky"
	case e.Confirmed && r.DNS == "mx":
		r.Quality = "safe"
	default:
		r.Quality = "unknown"
	}
	return r
}

// 只匹配维护过的词条，不做模糊纠错，也不自动替换地址。
var roles = strings.Fields(`admin administrator postmaster webmaster abuse support help info contact sales marketing service hr jobs office team billing finance security noreply no-reply customer-service kefu`)
var freeDomains = strings.Fields(`qq.com foxmail.com 163.com 126.com 188.com yeah.net sina.com sina.cn sohu.com 139.com 189.cn wo.cn 21cn.com gmail.com googlemail.com outlook.com hotmail.com live.com msn.com yahoo.com icloud.com me.com aol.com proton.me protonmail.com gmx.com`)
var disposableDomains = strings.Fields(`mailinator.com yopmail.com guerrillamail.com guerrillamail.org 10minutemail.com temp-mail.org tempmail.com throwawaymail.com maildrop.cc trashmail.com 24mail.chacuo.net linshiyouxiang.net`)
var typos = map[string]string{
	"gmial.com": "gmail.com", "gamil.com": "gmail.com", "gmal.com": "gmail.com", "gmail.con": "gmail.com", "gmail.co": "gmail.com",
	"hotmial.com": "hotmail.com", "hotmai.com": "hotmail.com", "outlok.com": "outlook.com", "yaho.com": "yahoo.com",
	"qq.con": "qq.com", "qq.cmo": "qq.com", "163.con": "163.com", "163.cmo": "163.com", "126.con": "126.com",
}
