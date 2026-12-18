package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

var deliveryStatuses = []string{"pending", "processing", "accepted", "failed", "unknown", "skipped"}

type deliveryRow struct {
	Email        string    `json:"email"`
	Status       string    `json:"status"`
	AttemptCount int       `json:"attempt_count"`
	Messenger    string    `json:"messenger"`
	MessageID    string    `json:"message_id"`
	SMTPCode     int       `json:"smtp_code"`
	Reason       string    `json:"error_message"`
	CreatedAt    time.Time `json:"created_at"`
	ClaimedAt    time.Time `json:"claimed_at"`
	AcceptedAt   time.Time `json:"accepted_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// 只展示已知原因的译文，不回显通道返回的原始错误、凭据或个人链接。
func (r deliveryRow) ReasonKey() string {
	switch r.Reason {
	case "":
		return ""
	case "render_failed", "ineligible", "interrupted", "cancelled", "smtp_rejected", "push_unknown":
		return "deliveries.reason." + r.Reason
	default:
		return "deliveries.reason.other"
	}
}

type deliveriesView struct {
	adminView
	CampaignID   int
	CampaignName string
	HasHistory   bool
	Statuses     []string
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
	data := deliveriesView{adminView: newAdminView(c, "", "", "campaigns.all"), Statuses: deliveryStatuses}
	if !data.CanViewDeliveries() {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	l := a.adminLanguage(c).L
	data.CampaignID = getID(c)
	q := makeQuery(c.QueryParams(), map[string]string{"query": "", "status": "", "page": "1", "per_page": "20"})
	status := q.Get("status")
	// 不采用全局分页器的 AllowAll 选项，避免 URL 要求整表加载。
	page, pageErr := strconv.ParseInt(q.Get("page"), 10, 32)
	limit, limitErr := strconv.Atoi(q.Get("per_page"))
	if pageErr != nil || limitErr != nil || page < 1 || limit < 1 || limit > 50 || len(q.Get("query")) > stdInputMaxLen || (status != "" && !slices.Contains(deliveryStatuses, status)) {
		return echo.NewHTTPError(http.StatusBadRequest, l.T("deliveries.invalidFilters"))
	}

	var counts, rows []byte
	err := a.queries.DeliveryReport.QueryRowContext(c.Request().Context(), data.CampaignID, q.Get("query"), status, limit, (page-1)*int64(limit)).Scan(&data.CampaignName, &data.HasHistory, &counts, &rows)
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
	return renderPaginated(c, "admin-deliveries", data, data.Page, len(data.Rows))
}
