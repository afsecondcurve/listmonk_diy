package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

// 结果会综合退信和任务记录，不能仅凭联系人读取权限查看。
func (v adminView) CanViewQuality() bool {
	return v.CanViewSubscriberTags() && v.Profile.HasPerm(auth.PermListGetAll) && v.Profile.HasPerm(auth.PermBouncesGet) && v.Profile.HasPerm(auth.PermCampaignsGetAll)
}
func (v adminView) CanRunQuality() bool { return v.CanViewQuality() && v.CanManageSubscriberTags() }

var qualityStates = []string{"safe", "risky", "invalid", "unknown", "unchecked"}
var qualityKinds = []string{"role", "disposable", "free"}
var errQuality = errors.New("invalid quality request")

type qualityFilter struct {
	Status, Kind, Search string
	ListID, SubscriberID int
	JobID                int64
	Page                 int
}

func parseQualityFilter(q url.Values) (qualityFilter, error) {
	f := qualityFilter{Page: 1}
	for k, v := range q {
		if len(v) != 1 || len(v[0]) > 500 {
			return f, errQuality
		}
		s := strings.TrimSpace(v[0])
		if s == "" {
			continue
		}
		switch k {
		case "status":
			if !slices.Contains(qualityStates, s) {
				return f, errQuality
			}
			f.Status = s
		case "kind":
			if !slices.Contains(qualityKinds, s) {
				return f, errQuality
			}
			f.Kind = s
		case "search":
			f.Search = s
		case "job_id", "list_id", "subscriber_id", "page":
			bits := 32
			if k == "job_id" {
				bits = 64
			}
			id, err := strconv.ParseInt(s, 10, bits)
			if err != nil || id <= 0 {
				return f, errQuality
			}
			switch k {
			case "job_id":
				f.JobID = id
			case "list_id":
				f.ListID = int(id)
			case "subscriber_id":
				f.SubscriberID = int(id)
			case "page":
				f.Page = int(id)
			}
		default:
			return f, errQuality
		}
	}
	return f, nil
}
func (f qualityFilter) args() []any {
	return []any{f.ListID, f.SubscriberID, f.JobID, f.Search, f.Kind, f.Status}
}

// 当前结果只取最近完成的一次。过期后恢复未检测，不沿用旧地址的结论；批次页展示当时的结果。
const qualitySQL = `WITH base AS (
 SELECT s.id,s.email,s.name,i.job_id,i.checked_at,i.expires_at,
 CASE WHEN i.email_hash=encode(sha256(convert_to(s.email,'UTF8')),'hex') AND ($3::bigint>0 OR i.expires_at>now()) THEN i.result END AS result
 FROM subscribers s LEFT JOIN LATERAL (
 SELECT * FROM email_quality_items it WHERE it.subscriber_id=s.id AND
 (($3=0 AND it.checked_at IS NOT NULL) OR it.job_id=$3) ORDER BY it.job_id DESC LIMIT 1
 ) i ON true
 WHERE ($1::int=0 OR EXISTS (SELECT FROM subscriber_lists sl WHERE sl.list_id=$1 AND sl.subscriber_id=s.id))
 AND ($2::int=0 OR s.id=$2) AND ($3=0 OR i.job_id IS NOT NULL)
 AND ($4::text='' OR strpos(lower(s.email),lower($4))>0 OR strpos(lower(s.name),lower($4))>0)
), filtered AS (
 SELECT *,coalesce(result->>'quality','unchecked') AS status FROM base WHERE $5::text='' OR result->>$5='true'
), selected AS (SELECT * FROM filtered WHERE $6::text='' OR status=$6) `

type qualityDetails struct {
	Quality, DNS, Suggestion string
	Role, Disposable, Free   bool
	Reasons                  []string
}
type qualityRow struct {
	ID                  int
	Email, Name, Status string
	Result              *qualityDetails
	CheckedAt           *time.Time `json:"checked_at"`
	ExpiresAt           *time.Time `json:"expires_at"`
	JobID               int64      `json:"job_id"`
}
type qualityJob struct {
	ID          int64
	Scope       string
	Total, Done int
	CreatedAt   time.Time  `db:"created_at"`
	FinishedAt  *time.Time `db:"finished_at"`
	ImportID    int64      `db:"import_id"`
}
type qualityView struct {
	adminView
	Filter        qualityFilter
	Page          models.PageProps
	Counts        map[string]int
	States, Kinds []string
	Lists         []models.List
	Rows          []qualityRow
	Jobs          []qualityJob
	Current       *qualityJob
	History       []qualityRow
}

func (r qualityRow) Checked() time.Time {
	if r.CheckedAt != nil {
		return *r.CheckedAt
	}
	return time.Time{}
}
func (r qualityRow) Expires() time.Time {
	if r.ExpiresAt != nil {
		return *r.ExpiresAt
	}
	return time.Time{}
}
func (r qualityRow) Expired() bool { return r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now()) }

func qualityError(a *App, c *echo.Context) error {
	return echo.NewHTTPError(500, a.adminLanguage(c).L.T("quality.error"))
}
func (a *App) ViewQuality(c *echo.Context) error {
	l := a.adminLanguage(c).L
	d := qualityView{adminView: newAdminView(c, l.T("quality.title"), "", "subscribers.quality"), States: qualityStates, Kinds: qualityKinds}
	if !d.CanViewQuality() {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	ctx := c.Request().Context()
	q := c.QueryParams()
	f, err := parseQualityFilter(q)
	if err != nil {
		return echo.NewHTTPError(400, l.T("quality.invalidFilter"))
	}
	d.Filter = f
	d.Lists, err = a.getViewableLists(c)
	if err != nil {
		return err
	}
	if f.ListID != 0 && !slices.ContainsFunc(d.Lists, func(v models.List) bool { return v.ID == f.ListID }) {
		return echo.NewHTTPError(400, l.T("quality.invalidFilter"))
	}
	const jobs = `SELECT j.id,j.total,j.created_at,j.finished_at,j.scope,coalesce(j.import_id,0) import_id,
 (SELECT count(*) FROM email_quality_items i WHERE i.job_id=j.id AND i.checked_at IS NOT NULL) done FROM email_quality_jobs j `
	if err = a.db.SelectContext(ctx, &d.Jobs, jobs+`ORDER BY j.id DESC LIMIT 10`); err != nil {
		return qualityError(a, c)
	}
	if f.JobID != 0 {
		d.Current = &qualityJob{}
		err = a.db.GetContext(ctx, d.Current, jobs+`WHERE j.id=$1`, f.JobID)
		if errors.Is(err, sql.ErrNoRows) {
			return echo.NewHTTPError(404, l.T("quality.invalidFilter"))
		}
		if err != nil {
			return qualityError(a, c)
		}
	}
	const pageSize = 20
	var counts, rows []byte
	var total int
	err = a.db.QueryRowContext(ctx, qualitySQL+`, page AS (SELECT * FROM selected ORDER BY id DESC LIMIT $7 OFFSET $8)
 SELECT (SELECT count(*) FROM selected),coalesce((SELECT json_object_agg(status,n) FROM (SELECT status,count(*) n FROM filtered GROUP BY status)x),'{}'),coalesce((SELECT json_agg(page ORDER BY id DESC) FROM page),'[]')`, append(f.args(), pageSize, int64(f.Page-1)*pageSize)...).Scan(&total, &counts, &rows)
	if err != nil || json.Unmarshal(counts, &d.Counts) != nil || json.Unmarshal(rows, &d.Rows) != nil {
		return qualityError(a, c)
	}
	if f.SubscriberID > 0 {
		d.History, err = a.qualityHistory(ctx, f.SubscriberID)
		if err != nil {
			return qualityError(a, c)
		}
	}
	d.Page = models.NewPageProps(q, total, f.Page, pageSize)
	return renderPaginated(c, "admin-quality", d, d.Page, len(d.Rows))
}
func (a *App) qualityHistory(ctx context.Context, id int) ([]qualityRow, error) {
	var raw []byte
	err := a.db.QueryRowContext(ctx, `SELECT coalesce(json_agg(h ORDER BY job_id DESC),'[]') FROM (SELECT i.job_id,i.result,i.checked_at,i.expires_at,i.result->>'quality' status FROM email_quality_items i JOIN subscribers s ON s.id=i.subscriber_id WHERE i.subscriber_id=$1 AND i.email_hash=encode(sha256(convert_to(s.email,'UTF8')),'hex') AND i.checked_at IS NOT NULL ORDER BY job_id DESC LIMIT 10) h`, id).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var history []qualityRow
	err = json.Unmarshal(raw, &history)
	return history, err
}

// Excel 与其检测快照使用同一事务，确保失败回滚不会检查未写入的地址。
func enqueueWorkbookQuality(ctx context.Context, tx *sqlx.Tx, userID int, importID int64, emails []string) (int64, error) {
	if len(emails) == 0 || importID <= 0 {
		return 0, errQuality
	}
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO email_quality_jobs(user_id,scope,import_id,total) VALUES($1,'excel',$2,$3) RETURNING id`, userID, importID, len(emails)).Scan(&id)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO email_quality_items(job_id,subscriber_id,email_hash) SELECT $1,id,encode(sha256(convert_to(email,'UTF8')),'hex') FROM subscribers WHERE email=ANY($2::text[])`, id, pq.Array(emails))
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n != int64(len(emails)) {
		return 0, errQuality
	}
	return id, nil
}

func (a *App) StartQuality(c *echo.Context) error {
	v := newAdminView(c, "", "", "subscribers.quality")
	r := c.Request()
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !v.CanRunQuality() || r.Header.Get("X-Quality-Check") != "1" || media != "application/json" || http.NewCrossOriginProtection().Check(r) != nil {
		return auth.ErrPermDenied
	}
	l := a.adminLanguage(c).L
	bad := echo.NewHTTPError(400, l.T("quality.invalidFilter"))
	f, err := parseQualityFilter(c.QueryParams())
	if err != nil {
		return bad
	}
	var req struct {
		Total     int  `json:"total"`
		Confirmed bool `json:"confirmed"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || !req.Confirmed || req.Total < 1 || req.Total > 50000 {
		return bad
	}
	ctx := r.Context()
	tx, err := a.db.BeginTxx(ctx, nil)
	if err != nil {
		return qualityError(a, c)
	}
	defer tx.Rollback()
	// 串行创建人工批次，避免双击或多页同时提交。导入批次可独立排队。
	var locked bool
	if err = tx.GetContext(ctx, &locked, `SELECT pg_try_advisory_xact_lock(70304,1) AND NOT EXISTS(SELECT FROM email_quality_jobs WHERE finished_at IS NULL AND scope='manual')`); err != nil {
		return qualityError(a, c)
	}
	if !locked {
		return echo.NewHTTPError(409, l.T("quality.busy"))
	}
	var id int64
	if err = tx.QueryRowContext(ctx, `INSERT INTO email_quality_jobs(user_id,scope,total) VALUES($1,'manual',$2) RETURNING id`, v.Profile.ID, req.Total).Scan(&id); err != nil {
		return qualityError(a, c)
	}
	res, err := tx.ExecContext(ctx, qualitySQL+`INSERT INTO email_quality_items(job_id,subscriber_id,email_hash) SELECT $7,id,encode(sha256(convert_to(email,'UTF8')),'hex') FROM selected LIMIT 50001`, append(f.args(), id)...)
	if err != nil {
		return qualityError(a, c)
	}
	if n, e := res.RowsAffected(); e != nil || n != int64(req.Total) {
		return echo.NewHTTPError(409, l.T("quality.changed"))
	}
	if err = tx.Commit(); err != nil {
		return qualityError(a, c)
	}
	return c.JSON(200, okResp{strconv.FormatInt(id, 10)})
}

func (a *App) ExportQuality(c *echo.Context) error {
	if !newAdminView(c, "", "", "subscribers.quality").CanViewQuality() {
		return auth.ErrPermDenied
	}
	l := a.adminLanguage(c).L
	f, err := parseQualityFilter(c.QueryParams())
	if err != nil {
		return echo.NewHTTPError(400, l.T("quality.invalidFilter"))
	}
	rows, err := a.db.QueryContext(c.Request().Context(), qualitySQL+`SELECT count(*) OVER(),row_to_json(x) FROM (SELECT * FROM selected ORDER BY id DESC LIMIT 50001)x`, f.args()...)
	if err != nil {
		return qualityError(a, c)
	}
	defer rows.Close()
	out := c.Response()
	out.Header().Set("Cache-Control", "private, no-store")
	var w *csv.Writer
	for rows.Next() {
		var n int
		var raw []byte
		var row qualityRow
		if err := rows.Scan(&n, &raw); err != nil || json.Unmarshal(raw, &row) != nil {
			return qualityError(a, c)
		}
		if n > 50000 {
			return echo.NewHTTPError(413, l.T("quality.limit"))
		}
		if w == nil {
			out.Header().Set("Content-Type", "text/csv; charset=utf-8")
			out.Header().Set("Content-Disposition", `attachment; filename="email-quality.csv"`)
			if _, err = io.WriteString(out, "\ufeff"); err != nil {
				return err
			}
			w = csv.NewWriter(out)
			if err = w.Write([]string{"subscriber_id", "email", "quality", "dns", "role", "free", "disposable", "suggestion", "reasons", "checked_at", "expires_at"}); err != nil {
				return err
			}
		}
		fields := []string{strconv.Itoa(row.ID), row.Email, row.Status, "", "", "", "", "", "", "", ""}
		if x := row.Result; x != nil {
			fields[3] = x.DNS
			fields[4] = strconv.FormatBool(x.Role)
			fields[5] = strconv.FormatBool(x.Free)
			fields[6] = strconv.FormatBool(x.Disposable)
			fields[7] = x.Suggestion
			fields[8] = strings.Join(x.Reasons, ";")
			if row.CheckedAt != nil {
				fields[9] = row.CheckedAt.Format(time.RFC3339)
			}
			if row.ExpiresAt != nil {
				fields[10] = row.ExpiresAt.Format(time.RFC3339)
			}
		}
		if err = w.Write(protectCSVFields(fields)); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if w == nil {
		return echo.NewHTTPError(404, l.T("quality.empty"))
	}
	w.Flush()
	return w.Error()
}
