package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"gopkg.in/volatiletech/null.v6"
)

// 更新任务时省略 headers 代表保留；显式传入时从空切片反序列化，避免沿用旧 map 中已删除的键。
func (o *campReq) UnmarshalJSON(data []byte) error {
	type request campReq
	var raw json.RawMessage
	body := struct {
		*request
		Headers *json.RawMessage `json:"headers"`
	}{(*request)(o), &raw}
	if err := json.Unmarshal(data, &body); err != nil {
		return err
	}
	if body.Headers == nil {
		o.Headers = nil
	} else if len(raw) > 0 {
		o.Headers = nil
		return json.Unmarshal(raw, &o.Headers)
	}
	return nil
}

func isReplyHeader(key string) bool { return strings.EqualFold(strings.TrimSpace(key), "Reply-To") }

func savedReply(headers models.Headers) (string, bool) {
	var value string
	for _, group := range headers {
		for k, v := range group {
			if isReplyHeader(k) {
				if value != "" || !validReplyMailboxEmail(v) {
					return "", true
				}
				value = v
			}
		}
	}
	return value, false
}

// 正数仅在当前用户的地址簿中解析。-1 保留任务原始头，-2 用复制者的默认地址，0 回到通道默认。
func (req *campReq) selectCampaignReply(stored *models.Campaign, boxes []replyMailbox, choice int) error {
	input := req.Headers
	out := make(models.Headers, 0, len(input)+1)
	for _, group := range input {
		clean := map[string]string{}
		for k, v := range group {
			if !isReplyHeader(k) {
				clean[k] = v
			}
		}
		if len(clean) > 0 {
			out = append(out, clean)
		}
	}
	switch choice {
	case 0:
		req.Headers, req.BoundReplyMailboxID = out, null.Int{}
		return nil
	case -1:
		for _, group := range stored.Headers {
			for k, v := range group {
				if isReplyHeader(k) {
					out = append(out, map[string]string{k: v})
				}
			}
		}
		req.Headers, req.BoundReplyMailboxID = out, stored.BoundReplyMailboxID
		return nil
	}
	for _, b := range boxes {
		if (choice > 0 && b.ID == choice) || (choice == -2 && b.IsDefault) {
			if !validReplyMailboxEmail(b.Email) {
				return errors.New("invalid reply address")
			}
			req.Headers = append(out, map[string]string{"Reply-To": b.Email})
			req.BoundReplyMailboxID = null.IntFrom(b.ID)
			return nil
		}
	}
	if choice == -2 && len(boxes) == 0 {
		req.Headers, req.BoundReplyMailboxID = out, null.Int{}
		return nil
	}
	return errors.New("unknown reply address")
}

func (a *App) loadCampaignReply(c *echo.Context, v *campaignView) error {
	v.SavedReply, v.HasCustomReply = savedReply(v.Campaign.Headers)
	if v.Profile.ID <= 0 || v.Profile.Type != auth.UserTypeUser || !v.Can(auth.PermCampaignsManage, auth.PermCampaignsManageAll) {
		return nil
	}
	boxes, err := a.replyMailboxes(c.Request().Context(), v.Profile.ID)
	if err != nil {
		return echo.NewHTTPError(500, a.adminLanguage(c).L.T("replyMailboxes.error"))
	}
	v.ReplyMailboxes = boxes
	c.Response().Header().Set("Cache-Control", "private, no-store")
	return nil
}

func (a *App) campaignReplySMTP(name string) bool {
	return a.manager.IsSMTPMessenger(name) || (strings.HasPrefix(name, "email-") && !a.manager.HasMessenger(name) && a.manager.IsSMTPMessenger("email"))
}

func (a *App) resolveCampaignReply(c *echo.Context, req *campReq, stored *models.Campaign) error {
	// 旧版 API 仍可自定义邮件头，但只有未变的 SMTP 回复地址才能沿用已有绑定，绝不按地址反查用户。
	if req.ReplyMailboxID == nil {
		req.BoundReplyMailboxID = null.Int{}
		if stored != nil && stored.BoundReplyMailboxID.Valid && a.campaignReplySMTP(req.Messenger) {
			before, _ := savedReply(stored.Headers)
			after, _ := savedReply(req.Headers)
			if before != "" && before == after {
				req.BoundReplyMailboxID = stored.BoundReplyMailboxID
			}
		}
		return nil
	}
	u := auth.GetUser(c)
	if u.ID <= 0 || u.Type != auth.UserTypeUser {
		return auth.ErrPermDenied
	}
	id := *req.ReplyMailboxID
	invalid := echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("campaigns.replyInvalid"))
	if id < -2 || (id == -1 && stored == nil) || (id == -2 && stored != nil) {
		return invalid
	}
	if !a.campaignReplySMTP(req.Messenger) {
		return invalid
	}
	var boxes []replyMailbox
	if id > 0 || id == -2 {
		var err error
		boxes, err = a.replyMailboxes(c.Request().Context(), u.ID)
		if err != nil {
			return echo.NewHTTPError(500, a.i18n.T("replyMailboxes.error"))
		}
	}
	if err := req.selectCampaignReply(stored, boxes, id); err != nil {
		return invalid
	}
	return nil
}
