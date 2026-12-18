package core

import (
	"net/http"

	"github.com/jmoiron/sqlx/types"
	"github.com/labstack/echo/v5"
)

// 各事件以自身最大 ID 的日期为终点，按数据库时区统计当天及前 30 天。
// 按自然日做索引范围计数，保留匿名事件，跳过没有事件的日期。
const dashboardChartsLive = `
WITH clicks AS (
    SELECT n.count, last_day.dt - d AS date
    FROM (SELECT created_at::date AS dt FROM link_clicks ORDER BY id DESC LIMIT 1) last_day
    CROSS JOIN generate_series(0, 30) days(d)
    CROSS JOIN LATERAL (
        SELECT COUNT(*) AS count FROM link_clicks
        WHERE created_at >= last_day.dt - d AND created_at < last_day.dt - d + 1
    ) n WHERE n.count > 0
), views AS (
    SELECT n.count, last_day.dt - d AS date
    FROM (SELECT created_at::date AS dt FROM campaign_views ORDER BY id DESC LIMIT 1) last_day
    CROSS JOIN generate_series(0, 30) days(d)
    CROSS JOIN LATERAL (
        SELECT COUNT(*) AS count FROM campaign_views
        WHERE created_at >= last_day.dt - d AND created_at < last_day.dt - d + 1
    ) n WHERE n.count > 0
)
SELECT JSON_BUILD_OBJECT(
    'link_clicks', COALESCE((SELECT JSON_AGG(clicks ORDER BY date) FROM clicks), '[]'),
    'campaign_views', COALESCE((SELECT JSON_AGG(views ORDER BY date) FROM views), '[]')
)`

// GetDashboardCharts returns chart data points to render on the dashboard.
func (c *Core) GetDashboardCharts() (types.JSONText, error) {
	var out types.JSONText
	var err error
	if c.consts.CacheSlowQueries {
		err = c.q.GetDashboardCharts.Get(&out)
	} else {
		err = c.db.Get(&out, dashboardChartsLive)
	}
	if err != nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorFetching", "name", "dashboard charts", "error", pqErrMsg(err)))
	}

	return out, nil
}

// 与 mat_dashboard_counts 保持一致，包括空表和没有黑名单时的 NULL。
// subscriber_lists 的外键保证关联联系人存在；跨列表去重后相减，避免再次扫描联系人做反连接。
const dashboardCountsLive = `
WITH subs AS (
    SELECT COUNT(*) AS total, COUNT(*) FILTER (WHERE status = 'blocklisted') AS blocked
    FROM subscribers
), linked AS (
    SELECT COUNT(*) AS total FROM (
        SELECT DISTINCT subscriber_id FROM subscriber_lists ORDER BY subscriber_id
    ) ids
), camps AS (
    SELECT status, COUNT(*) AS num, SUM(sent) AS messages FROM campaigns GROUP BY status
)
SELECT JSON_BUILD_OBJECT(
    'subscribers', JSON_BUILD_OBJECT(
        'total', NULLIF(subs.total, 0), 'blocklisted', NULLIF(subs.blocked, 0),
        'orphans', subs.total - linked.total
    ),
    'lists', (SELECT JSON_BUILD_OBJECT(
        'total', COUNT(*), 'private', COUNT(*) FILTER (WHERE type = 'private'),
        'public', COUNT(*) FILTER (WHERE type = 'public'),
        'optin_single', COUNT(*) FILTER (WHERE optin = 'single'),
        'optin_double', COUNT(*) FILTER (WHERE optin = 'double')
    ) FROM lists),
    'campaigns', JSON_BUILD_OBJECT(
        'total', (SELECT COALESCE(SUM(num), 0) FROM camps),
        'by_status', (SELECT JSON_OBJECT_AGG(status, num) FROM camps)
    ),
    'messages', (SELECT SUM(messages) FROM camps)
) FROM subs CROSS JOIN linked`

// GetDashboardCounts returns stats counts to show on the dashboard.
func (c *Core) GetDashboardCounts() (types.JSONText, error) {
	var out types.JSONText
	var err error
	if c.consts.CacheSlowQueries {
		err = c.q.GetDashboardCounts.Get(&out)
	} else {
		err = c.db.Get(&out, dashboardCountsLive)
	}
	if err != nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorFetching", "name", "dashboard stats", "error", pqErrMsg(err)))
	}

	return out, nil
}
