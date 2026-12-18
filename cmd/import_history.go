package main

import (
	"context"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

type importHistoryView struct {
	adminView
	Rows []importHistoryRow
	Page models.PageProps
}

type importHistoryRow struct {
	Filename, Format, Status, Username             string
	Total, Imported, Invalid, Duplicates, Existing int
	CreatedAt                                      time.Time `db:"created_at"`
	Matches                                        int
}

// 去掉上传端可能携带的本地路径、控制字符和双向文本控制符，限制存储长度。
func importFilename(name string) string {
	base := path.Base(strings.ReplaceAll(name, `\`, "/"))
	var out strings.Builder
	for _, r := range base {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		out.WriteRune(r)
		if out.Len() >= 512 {
			break
		}
	}
	return out.String()
}

func recordWorkbookImport(ctx context.Context, tx *sqlx.Tx, userID int, filename string, r workbookResult) (int64, error) {
	var id int64
	err := tx.GetContext(ctx, &id, `INSERT INTO subscriber_imports
		(user_id,filename,format,status,total,imported,invalid,duplicates,existing)
		VALUES ($1,$2,'xlsx','finished',$3,$4,$5,$6,$7) RETURNING id`, userID, importFilename(filename), r.Total, r.Imported, r.Invalid, r.Duplicates, r.Existing)
	return id, err
}

func listImportHistory(ctx context.Context, db sqlx.QueryerContext, user auth.User, limit int, offset int64) ([]importHistoryRow, error) {
	// 导入历史按操作人授权；全局名单管理权限不等于超级管理员。删除用户的记录仅后者可见。
	var rows []importHistoryRow
	err := sqlx.SelectContext(ctx, db, &rows, `SELECT h.filename,h.format,h.status,h.created_at,h.total,h.imported,
		h.invalid,h.duplicates,h.existing,coalesce(u.username,'') AS username,count(*) OVER() AS matches
		FROM subscriber_imports h LEFT JOIN users u ON u.id=h.user_id
		WHERE h.user_id=$1 OR $2::boolean ORDER BY h.id DESC LIMIT $3 OFFSET $4`, user.ID, user.UserRoleID == auth.SuperAdminRoleID, limit, offset)
	return rows, err
}

func (a *App) ViewImportHistory(c *echo.Context) error {
	user := auth.GetUser(c)
	if user.ID <= 0 || !user.HasPerm(auth.PermSubscribersImport) {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	l := a.adminLanguage(c).L
	q := makeQuery(c.QueryParams(), map[string]string{"page": "1", "per_page": "20"})
	page, pageErr := strconv.ParseInt(q.Get("page"), 10, 32)
	limit, limitErr := strconv.Atoi(q.Get("per_page"))
	if pageErr != nil || limitErr != nil || page < 1 || limit < 1 || limit > 50 {
		return echo.NewHTTPError(http.StatusBadRequest, l.Ts("globals.messages.invalidParams", "error", "page / per_page"))
	}
	rows, err := listImportHistory(c.Request().Context(), a.db, user, limit, (page-1)*int64(limit))
	if err != nil {
		a.log.Printf("list import history: %T", err)
		return echo.NewHTTPError(http.StatusInternalServerError, l.T("importHistory.error"))
	}
	total := 0
	if len(rows) > 0 {
		total = rows[0].Matches
	}
	data := importHistoryView{adminView: newAdminView(c, l.T("importHistory.title"), "", "subscribers.import.history"), Rows: rows, Page: models.NewPageProps(q, total, int(page), limit)}
	return renderPaginated(c, "admin-import-history", data, data.Page, len(rows))
}
