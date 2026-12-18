package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

var deliveryStatuses = []string{"pending", "processing", "accepted", "failed", "unknown", "skipped"}
var deliveryReasons = []string{"smtp_rejected", "render_failed", "interrupted", "push_unknown", "ineligible", "cancelled", "manual_failed", "manual_accepted"}

type deliveryFilter struct {
	Query, Status, Messenger, Reason string
	SubscriberID                     int
	Start, End                       *time.Time
}

// 列表与导出共用条件。重复条件拒绝，避免页面和导出采用不同的值。
func parseDeliveryFilter(q url.Values) (deliveryFilter, error) {
	var f deliveryFilter
	invalid := errors.New("deliveries.invalidFilters")
	for _, k := range []string{"query", "status", "reason", "messenger", "from", "to", "subscriber_id"} {
		if len(q[k]) > 1 || len(q.Get(k)) > stdInputMaxLen {
			return f, invalid
		}
	}
	f.Query = strings.TrimSpace(q.Get("query"))
	f.Messenger = strings.TrimSpace(q.Get("messenger"))
	f.Status = strings.TrimSpace(q.Get("status"))
	f.Reason = strings.TrimSpace(q.Get("reason"))
	if (f.Status != "" && !slices.Contains(deliveryStatuses, f.Status)) || (f.Reason != "" && !slices.Contains(deliveryReasons, f.Reason)) {
		return f, invalid
	}
	if v := strings.TrimSpace(q.Get("subscriber_id")); v != "" {
		id, err := strconv.ParseInt(v, 10, 32)
		if err != nil || id <= 0 {
			return f, invalid
		}
		f.SubscriberID = int(id)
	}
	var ok bool
	f.Start, f.End, ok = deliveryDates(strings.TrimSpace(q.Get("from")), strings.TrimSpace(q.Get("to")))
	if !ok {
		return f, errors.New("deliveries.invalidDates")
	}
	return f, nil
}

type deliveryRow struct {
	CampaignID     int             `json:"campaign_id"`
	SubscriberID   int             `json:"subscriber_id"`
	CampaignName   string          `json:"campaign_name"`
	Subject        string          `json:"subject"`
	Email          string          `json:"email"`
	Status         string          `json:"status"`
	AttemptCount   int             `json:"attempt_count"`
	Messenger      string          `json:"messenger"`
	MessageID      string          `json:"message_id"`
	SMTPCode       int             `json:"smtp_code"`
	Reason         string          `json:"error_message"`
	CreatedAt      time.Time       `json:"created_at"`
	ClaimedAt      time.Time       `json:"claimed_at"`
	AcceptedAt     time.Time       `json:"accepted_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	CampaignStatus string          `json:"campaign_status"`
	Actions        []deliveryAudit `json:"actions"`
}

func (r deliveryRow) Version() string { return r.UpdatedAt.Format(time.RFC3339Nano) }

type deliveryAudit struct {
	Action     string    `json:"action"`
	ActorID    int       `json:"actor_id"`
	Note       string    `json:"note"`
	PreviousID string    `json:"previous_message_id"`
	CreatedAt  time.Time `json:"created_at"`
}

type channelStats struct {
	Messenger                                                      string `json:"messenger"`
	Total, Accepted, Failed, Unknown, Skipped, Pending, Processing int
}

// 只展示已知原因的译文，不回显通道返回的原始错误、凭据或个人链接。
func (r deliveryRow) ReasonKey() string {
	if r.Reason == "" {
		return ""
	}
	if slices.Contains(deliveryReasons, r.Reason) {
		return "deliveries.reason." + r.Reason
	}
	return "deliveries.reason.other"
}

type deliveriesView struct {
	adminView
	Center       bool
	SubscriberID int
	TimeZone     string
	CampaignID   int
	CampaignName string
	HasHistory   bool
	Statuses     []string
	Reasons      []string
	Breakdown    map[string]int
	Channels     []channelStats
	Counts       map[string]int
	Total        int
	Rows         []deliveryRow
	Page         models.PageProps
}

// Can 和 Perm 多参数均为“或”，而逐封记录必须同时具备两项全局读取权限。
func (v adminView) CanViewDeliveries() bool {
	return v.Profile.HasPerm(auth.PermCampaignsGetAll) && v.Profile.HasPerm(auth.PermSubscribersGetAll)
}

func (a *App) ViewDeliveries(c *echo.Context) error {
	return a.deliveryReport(c, false)
}

func (a *App) ViewDeliveryCenter(c *echo.Context) error {
	return a.deliveryReport(c, true)
}

// 日期按后台显示时区的自然日解释，结束日用下一日零点作开区间边界。
func deliveryDates(from, to string) (*time.Time, *time.Time, bool) {
	var start, end *time.Time
	if from != "" {
		t, err := time.ParseInLocation(time.DateOnly, from, time.Local)
		if err != nil || t.Year() < 1 {
			return nil, nil, false
		}
		start = &t
	}
	if to != "" {
		t, err := time.ParseInLocation(time.DateOnly, to, time.Local)
		if err != nil || t.Year() < 1 || (start != nil && t.Before(*start)) {
			return nil, nil, false
		}
		t = t.AddDate(0, 0, 1)
		end = &t
	}
	return start, end, true
}

func (a *App) deliveryReport(c *echo.Context, center bool) error {
	data := deliveriesView{adminView: newAdminView(c, "", "", "campaigns.all"), Statuses: deliveryStatuses, Center: center}
	if !data.CanViewDeliveries() {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	l := a.adminLanguage(c).L
	defaults := map[string]string{"query": "", "status": "", "page": "1", "per_page": "20"}
	if center {
		data.PageID = "campaigns.deliveries"
		data.TimeZone = time.Now().Format("MST (UTC -07:00)")
		data.Reasons = deliveryReasons
		for _, key := range []string{"subscriber_id", "messenger", "from", "to", "reason"} {
			defaults[key] = ""
		}
	} else {
		data.CampaignID = getID(c)
	}
	q := makeQuery(c.QueryParams(), defaults)
	status := q.Get("status")
	// 不采用全局分页器的 AllowAll 选项，避免 URL 要求整表加载。
	page, pageErr := strconv.ParseInt(q.Get("page"), 10, 32)
	limit, limitErr := strconv.Atoi(q.Get("per_page"))
	if pageErr != nil || limitErr != nil || page < 1 || limit < 1 || limit > 50 || len(q.Get("query")) > stdInputMaxLen || (status != "" && !slices.Contains(deliveryStatuses, status)) {
		return echo.NewHTTPError(http.StatusBadRequest, l.T("deliveries.invalidFilters"))
	}

	var counts, rows []byte
	var err error
	offset := (page - 1) * int64(limit)
	if center {
		f, parseErr := parseDeliveryFilter(c.QueryParams())
		if parseErr != nil {
			return echo.NewHTTPError(http.StatusBadRequest, l.T(parseErr.Error()))
		}
		data.SubscriberID = f.SubscriberID
		var breakdown, channels []byte
		err = a.queries.DeliveryCenter.QueryRowContext(c.Request().Context(), f.Query, f.Status, f.Messenger, f.SubscriberID, f.Start, f.End, limit, offset, f.Reason).Scan(&counts, &rows, &breakdown, &channels)
		if err == nil {
			err = json.Unmarshal(channels, &data.Channels)
		}
		if err == nil {
			err = json.Unmarshal(breakdown, &data.Breakdown)
		}
	} else {
		err = a.queries.DeliveryReport.QueryRowContext(c.Request().Context(), data.CampaignID, q.Get("query"), status, limit, offset).Scan(&data.CampaignName, &data.HasHistory, &counts, &rows)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return echo.NewHTTPError(http.StatusNotFound, l.T("globals.terms.notFound"))
	}
	if err == nil {
		err = json.Unmarshal(counts, &data.Counts)
	}
	if err == nil {
		err = json.Unmarshal(rows, &data.Rows)
	}
	if err != nil {
		a.log.Printf("delivery report for campaign %d: %v", data.CampaignID, err)
		return echo.NewHTTPError(http.StatusInternalServerError, l.T("deliveries.loadError"))
	}
	for _, count := range data.Counts {
		data.Total += count
	}
	total := data.Total
	if status != "" {
		total = data.Counts[status]
	}
	data.Page = models.NewPageProps(q, total, int(page), limit)
	data.Title = l.T("deliveries.title") + " / " + data.CampaignName
	if center {
		data.Title = l.T("deliveries.center")
	}
	return renderPaginated(c, "admin-deliveries", data, data.Page, len(data.Rows))
}
