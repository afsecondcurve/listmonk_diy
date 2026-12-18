package manager

import (
	"errors"
	"net/mail"
	"net/textproto"
	"strings"

	"github.com/knadh/listmonk/internal/utils"
)

// deliveryResult 记录通道是否接受提交，不代表最终送达。
func deliveryResult(err error) (status string, smtpCode int, reason string) {
	if err == nil {
		return "accepted", 0, ""
	}

	// smtppool 在 DATA 结束后只重试明确的 4xx 拒绝。仅沿单一错误链识别
	// SMTP 响应，避免从混合错误或 Postback 文本中误判整封邮件被拒绝。
	for ; err != nil; err = errors.Unwrap(err) {
		if reply, ok := err.(*textproto.Error); ok && reply != nil && reply.Code >= 400 && reply.Code < 600 {
			return "failed", reply.Code, "smtp_rejected"
		}
	}
	return "unknown", 0, "push_unknown"
}

// deliveryMessageID 与 email.Emailer.Push 的默认生成规则一致，供提交前预设邮件头。
func deliveryMessageID(from string) (string, error) {
	domain := "localhost"
	if addr, err := mail.ParseAddress(from); err == nil {
		domain = addr.Address[strings.LastIndex(addr.Address, "@")+1:]
	}
	id, err := utils.GenerateRandomString(24)
	if err != nil {
		return "", err
	}
	return "<" + id + "@" + domain + ">", nil
}
