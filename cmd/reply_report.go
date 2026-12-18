package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"gopkg.in/volatiletech/null.v6"
)

// 回复涉及全局投递、联系人、列表、任务分析和退信，且仅允许后台本人查看。
func (v adminView) CanViewReplies() bool {
	return v.Profile.ID > 0 && v.Profile.Type == auth.UserTypeUser && v.CanViewDeliveries() &&
		v.Profile.HasPerm(auth.PermListGetAll) && v.Profile.HasPerm(auth.PermCampaignsGetAnalytics) && v.Profile.HasPerm(auth.PermBouncesGet)
}

type replyFilter struct{ CampaignID, SubscriberID, Page, Limit int }

func parseReplyFilter(q url.Values) (replyFilter, bool) {
	f := replyFilter{Page: 1, Limit: 20}
	for k, values := range q {
		if len(values) != 1 {
			return f, false
		}
		n, err := strconv.ParseInt(values[0], 10, 32)
		if err != nil || n < 1 {
			return f, false
		}
		switch k {
		case "campaign_id":
			f.CampaignID = int(n)
		case "subscriber_id":
			f.SubscriberID = int(n)
		case "page":
			f.Page = int(n)
		case "per_page":
			f.Limit = int(n)
		default:
			return f, false
		}
	}
	return f, f.Limit <= 50
}

type replySummary struct{ Accepted, People, Human, Auto int }

func (s replySummary) Rate() string {
	if s.Accepted == 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f%%", 100*float64(s.People)/float64(s.Accepted))
}

type replyRow struct {
	CampaignID, SubscriberID, Attempt, Matches int
	Campaign, Email, Mailbox, Kind, Subject    string
	Sent, Received                             time.Time
	Accepted                                   bool
}
type replyReportView struct {
	adminView
	Filter  replyFilter
	Summary replySummary
	Rows    []replyRow
	Page    models.PageProps
}

// 同一个投递可能重试并更换邮箱。历史尝试的回复仍在列表内，只有与已接受记录
// 的消息标识一致的尝试参与回复率。即便超级管理员也不能跨邮箱所有者查询。
const replyScopeSQL = ` FROM reply_attempts a
 JOIN user_reply_mailboxes m ON m.id=a.mailbox_id AND m.user_id=$1 `
const replyDeliverySQL = ` JOIN campaign_deliveries d ON d.campaign_id=a.campaign_id AND d.subscriber_id=a.subscriber_id `
const replyAcceptedSQL = `(d.status='accepted' AND d.message_id=a.message_id)`
const replySummarySQL = `SELECT count(DISTINCT a.subscriber_id) FILTER (WHERE ` + replyAcceptedSQL + `) AS accepted,
 count(DISTINCT a.subscriber_id) FILTER (WHERE ` + replyAcceptedSQL + ` AND r.kind='human') AS people,
 count(*) FILTER (WHERE r.kind='human') AS human, count(*) FILTER (WHERE r.kind='auto') AS auto` + replyScopeSQL + replyDeliverySQL + `
 LEFT JOIN campaign_replies r ON r.original_id=a.message_id AND r.mailbox_id=m.id
 WHERE a.campaign_id=$2 AND ($3::int=0 OR a.subscriber_id=$3)`

// 尝试通过外键唯一关联投递、任务和联系人。先按本人邮箱和筛选条件统计并分页，
// 只为当前页读取这三张表，避免为全部匹配回复逐条查投递状态和联系人。
const replyRowsSQL = `WITH page AS (
 SELECT a.campaign_id,a.subscriber_id,a.message_id,m.email AS mailbox,a.attempt,a.sent_at,
 r.kind,r.subject,r.received_at,r.id,count(*) OVER() AS matches` + replyScopeSQL + `
 JOIN campaign_replies r ON r.original_id=a.message_id AND r.mailbox_id=m.id
 WHERE ($2::int=0 OR a.campaign_id=$2) AND ($3::int=0 OR a.subscriber_id=$3)
 ORDER BY r.received_at DESC,r.id DESC LIMIT $4 OFFSET $5)
 SELECT a.campaign_id AS campaignid,a.subscriber_id AS subscriberid,c.name AS campaign,
 s.email,a.mailbox,a.attempt,a.sent_at AS sent,a.kind,a.subject,a.received_at AS received,
 ` + replyAcceptedSQL + ` AS accepted,a.matches FROM page a` + replyDeliverySQL + `
 JOIN campaigns c ON c.id=a.campaign_id JOIN subscribers s ON s.id=a.subscriber_id
 ORDER BY a.received_at DESC,a.id DESC`

func (a *App) replyReportError(c *echo.Context, err error) error {
	a.log.Printf("load reply report: %T", err)
	return echo.NewHTTPError(http.StatusInternalServerError, a.adminLanguage(c).L.T("replies.error"))
}
func (a *App) ViewReplyReport(c *echo.Context) error {
	data := replyReportView{adminView: newAdminView(c, "", "", "subscribers.replies")}
	if !data.CanViewReplies() {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	l := a.adminLanguage(c).L
	data.Title = l.T("replies.title")
	q := c.QueryParams()
	f, ok := parseReplyFilter(q)
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, l.T("replies.invalid"))
	}
	data.Filter = f
	ctx := c.Request().Context()
	if f.CampaignID != 0 {
		if err := a.db.GetContext(ctx, &data.Summary, replySummarySQL, data.Profile.ID, f.CampaignID, f.SubscriberID); err != nil {
			return a.replyReportError(c, err)
		}
	}
	if err := a.db.SelectContext(ctx, &data.Rows, replyRowsSQL, data.Profile.ID, f.CampaignID, f.SubscriberID, f.Limit, int64(f.Page-1)*int64(f.Limit)); err != nil {
		return a.replyReportError(c, err)
	}
	total := 0
	if len(data.Rows) > 0 {
		total = data.Rows[0].Matches
	}
	data.Page = models.NewPageProps(q, total, f.Page, f.Limit)
	return renderPaginated(c, "admin-reply-report", data, data.Page, len(data.Rows))
}

type contactCampaign struct {
	CampaignID, Views, Clicks, Bounces, Replies, Matches int
	Name, Subject, Status                                string
	Updated, Viewed, Clicked, Bounced, Replied           null.Time
}
type contactEvent struct {
	CampaignID, Attempt int
	Name, Kind, Subject string
	At                  time.Time
}

// 各类事件先独立聚合，避免一次打开与多次点击、退信、回复相乘。旧任务有事件
// 但无逐封记录时仍展示，并将投递状态留空，不将跟踪事件误算成通道接受。
const contactRepliesSQL = ` FROM reply_attempts a JOIN user_reply_mailboxes m ON m.id=a.mailbox_id AND m.user_id=$1
 JOIN campaign_replies r ON r.original_id=a.message_id AND r.mailbox_id=m.id WHERE a.subscriber_id=$2`
const contactCampaignSQL = `WITH activity AS (
 SELECT campaign_id,'view' AS kind,count(*) AS n,max(created_at) AS latest FROM campaign_views WHERE subscriber_id=$2 GROUP BY campaign_id
 UNION ALL SELECT campaign_id,'click',count(*),max(created_at) FROM link_clicks WHERE subscriber_id=$2 GROUP BY campaign_id
 UNION ALL SELECT campaign_id,'bounce',count(*),max(created_at) FROM bounces WHERE subscriber_id=$2 GROUP BY campaign_id
 UNION ALL SELECT a.campaign_id,'reply',count(*),max(r.received_at)` + contactRepliesSQL + ` GROUP BY a.campaign_id
 UNION ALL SELECT campaign_id,'delivery',1,updated_at FROM campaign_deliveries WHERE subscriber_id=$2
 ), agg AS (
 SELECT campaign_id,max(latest) AS latest,
 coalesce(max(n) FILTER(WHERE kind='view'),0) AS views,max(latest) FILTER(WHERE kind='view') AS viewed,
 coalesce(max(n) FILTER(WHERE kind='click'),0) AS clicks,max(latest) FILTER(WHERE kind='click') AS clicked,
 coalesce(max(n) FILTER(WHERE kind='bounce'),0) AS bounces,max(latest) FILTER(WHERE kind='bounce') AS bounced,
 coalesce(max(n) FILTER(WHERE kind='reply'),0) AS replies,max(latest) FILTER(WHERE kind='reply') AS replied
 FROM activity WHERE campaign_id IS NOT NULL GROUP BY campaign_id)
 SELECT g.campaign_id AS campaignid,c.name,c.subject,coalesce(d.status,'') AS status,d.updated_at AS updated,
 g.views,g.viewed,g.clicks,g.clicked,g.bounces,g.bounced,g.replies,g.replied,count(*) OVER() AS matches
 FROM agg g JOIN campaigns c ON c.id=g.campaign_id LEFT JOIN campaign_deliveries d ON d.campaign_id=g.campaign_id AND d.subscriber_id=$2
 ORDER BY g.latest DESC NULLS LAST,g.campaign_id DESC LIMIT $3 OFFSET $4`

// 仅显示有真实时间戳的事件；人工核实接受但没有接受时间，不能拿更新时间代替。
const contactEventsSQL = `WITH events AS (
 SELECT campaign_id,accepted_at AS at,'deliveries.accepted' AS kind,'' AS subject,0 AS attempt,campaign_id AS id
 FROM campaign_deliveries WHERE subscriber_id=$2 AND status='accepted'
 UNION ALL SELECT campaign_id,created_at,'replies.opened','',0,id FROM campaign_views WHERE subscriber_id=$2
 UNION ALL SELECT campaign_id,created_at,'replies.clicked','',0,id FROM link_clicks WHERE subscriber_id=$2
 UNION ALL SELECT campaign_id,created_at,'bounces.'||type::text,'',0,id FROM bounces WHERE subscriber_id=$2
 UNION ALL SELECT a.campaign_id,r.received_at,'replies.'||r.kind,r.subject,a.attempt,r.id` + contactRepliesSQL + `)
 SELECT coalesce(e.campaign_id,0) AS campaignid,coalesce(c.name,'') AS name,e.at,e.kind,e.subject,e.attempt
 FROM events e LEFT JOIN campaigns c ON c.id=e.campaign_id WHERE e.at IS NOT NULL
 ORDER BY e.at DESC,e.kind,e.id DESC LIMIT 10`

func (a *App) loadContactCampaigns(c *echo.Context, data *subscriberView) error {
	ctx := c.Request().Context()
	if !data.CanViewDeliveries() {
		return nil
	}
	if err := a.db.GetContext(ctx, &data.AcceptedCampaigns, `SELECT count(*) FROM campaign_deliveries WHERE subscriber_id=$1 AND status='accepted'`, data.Subscriber.ID); err != nil {
		return a.replyReportError(c, err)
	}
	if !data.CanViewReplies() {
		return nil
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	q := makeQuery(c.QueryParams(), map[string]string{"page": "1", "per_page": "20"})
	f, ok := parseReplyFilter(q)
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, a.adminLanguage(c).L.T("replies.invalid"))
	}
	if err := a.db.SelectContext(ctx, &data.CampaignHistory, contactCampaignSQL, data.Profile.ID, data.Subscriber.ID, f.Limit, int64(f.Page-1)*int64(f.Limit)); err != nil {
		return a.replyReportError(c, err)
	}
	total := 0
	if len(data.CampaignHistory) > 0 {
		total = data.CampaignHistory[0].Matches
	}
	data.HistoryPage = models.NewPageProps(q, total, f.Page, f.Limit)
	if err := a.db.SelectContext(ctx, &data.RecentEvents, contactEventsSQL, data.Profile.ID, data.Subscriber.ID); err != nil {
		return a.replyReportError(c, err)
	}
	return nil
}
