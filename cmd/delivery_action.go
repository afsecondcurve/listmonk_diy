package main

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/labstack/echo/v5"
)

// 手工改写投递结果和重新发送均需全局管理与发送权限，不能只凭明细读取权操作。
func (v adminView) CanResolveDeliveries() bool {
	return v.CanViewDeliveries() && v.Profile.ID > 0 && v.Profile.Type == auth.UserTypeUser &&
		v.Profile.HasPerm(auth.PermCampaignsManageAll) && v.Profile.HasPerm(auth.PermCampaignsSend) && v.Profile.HasPerm(auth.PermListManageAll)
}

type deliveryActionRequest struct {
	CampaignID   int       `json:"campaign_id"`
	SubscriberID int       `json:"subscriber_id"`
	Email        string    `json:"email"`
	Version      time.Time `json:"version"`
	Action       string    `json:"action"`
	Note         string    `json:"note"`
	Confirmed    bool      `json:"confirmed"`
}

func (a *App) HandleDeliveryAction(c *echo.Context) error {
	v := newAdminView(c, "", "", "campaigns.deliveries")
	if !v.CanResolveDeliveries() {
		return auth.ErrPermDenied
	}
	r := c.Request()
	// 禁止跨站表单提交；自定义请求头不在全局 CORS 许可清单中。
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" || r.Header.Get("X-Delivery-Action") != "1" || http.NewCrossOriginProtection().Check(r) != nil {
		return auth.ErrPermDenied
	}
	l := a.adminLanguage(c).L
	var req deliveryActionRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		return echo.NewHTTPError(400, l.T("deliveries.invalidAction"))
	}
	req.Note = strings.TrimSpace(req.Note)
	if !req.Confirmed || req.CampaignID <= 0 || req.SubscriberID <= 0 || req.Email == "" || req.Version.IsZero() || utf8.RuneCountInString(req.Note) < 4 || utf8.RuneCountInString(req.Note) > 240 || strings.ContainsAny(req.Note, "\r\n\x00") || (req.Action != "retry" && req.Action != "mark_failed" && req.Action != "mark_accepted") {
		return echo.NewHTTPError(400, l.T("deliveries.invalidAction"))
	}
	if req.Action == "retry" {
		camp, err := a.core.GetCampaign(req.CampaignID, "", "")
		if err != nil || !a.manager.HasMessenger(camp.Messenger) {
			return echo.NewHTTPError(409, l.T("deliveries.actionConflict"))
		}
	}
	var changed int
	err := a.queries.DeliveryAction.QueryRowContext(r.Context(), req.CampaignID, req.SubscriberID, req.Action, req.Version, req.Email, v.Profile.ID, req.Note).Scan(&changed)
	if err != nil {
		a.log.Printf("delivery action campaign %d: %T", req.CampaignID, err)
		return echo.NewHTTPError(500, l.T("deliveries.actionError"))
	}
	if changed != 1 {
		return echo.NewHTTPError(409, l.T("deliveries.actionConflict"))
	}
	return c.JSON(http.StatusOK, okResp{map[string]string{"message": l.T("deliveries.done." + req.Action)}})
}
