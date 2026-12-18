package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

// 分组只保存白名单内的条件，不保存 SQL 或联系人副本。
var segmentFields = []string{"list_id", "status", "subscription_status", "tag", "search", "country", "city", "company", "tier", "key", "value"}
var errSegment = errors.New("invalid segment filters")

type savedSegment struct {
	ID   int    `db:"id"`
	Name string `db:"name"`
}
type segmentRow struct {
	ID                  int
	Email, Name, Status string
	Tags                []string
}
type segmentView struct {
	adminView
	Page         models.PageProps
	Saved        []savedSegment
	Current      savedSegment
	Lists        []models.List
	Tags         []string
	Members      []segmentRow
	AllowOrphans bool
}

func parseSegment(input url.Values) (url.Values, error) {
	out := url.Values{}
	for k, vs := range input {
		if k == "page" || k == "segment" {
			continue
		}
		if !slices.Contains(segmentFields, k) || len(vs) != 1 {
			return nil, errSegment
		}
		v := strings.TrimSpace(vs[0])
		if v == "" {
			continue
		}
		if utf8.RuneCountInString(v) > 200 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return nil, errSegment
		}
		switch k {
		case "list_id":
			id, e := strconv.ParseInt(v, 10, 32)
			if e != nil || id < 1 {
				return nil, errSegment
			}
			v = strconv.Itoa(int(id))
		case "tag":
			if utf8.RuneCountInString(v) > 40 {
				return nil, errSegment
			}
		case "status":
			if !slices.Contains([]string{"enabled", "disabled", "blocklisted"}, v) {
				return nil, errSegment
			}
		case "subscription_status":
			if !slices.Contains([]string{"confirmed", "unconfirmed", "unsubscribed", "none"}, v) {
				return nil, errSegment
			}
		case "key":
			if !workbookKey.MatchString(v) || slices.Contains([]string{"__proto__", "constructor", "prototype", "country", "city", "company", "tier"}, strings.ToLower(v)) {
				return nil, errSegment
			}
		}
		out.Set(k, v)
	}
	if out.Has("key") != out.Has("value") || out.Has("list_id") && out.Get("subscription_status") == "none" {
		return nil, errSegment
	}
	return out, nil
}

func segmentAccess(u auth.User, f url.Values) bool {
	if !(adminView{Profile: u}).CanViewSubscriberTags() {
		return false
	}
	all, ids := u.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)
	if all {
		return true
	}
	if f.Get("subscription_status") == "none" {
		return false
	}
	id, _ := strconv.Atoi(f.Get("list_id"))
	return id == 0 || slices.Contains(ids, id)
}

func (a *App) ViewSegments(c *echo.Context) error {
	u := auth.GetUser(c)
	if !segmentAccess(u, nil) {
		return auth.ErrPermDenied
	}
	l := a.adminLanguage(c).L
	ctx := c.Request().Context()
	q := c.QueryParams()
	c.Response().Header().Set("Cache-Control", "private, no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	invalid := echo.NewHTTPError(400, l.T("segments.invalid"))
	loadErr := echo.NewHTTPError(500, l.T("segments.error"))
	d := segmentView{adminView: newAdminView(c, l.T("segments.title"), "", "subscribers.segments")}
	if err := a.db.SelectContext(ctx, &d.Saved, `SELECT id,name FROM subscriber_segments WHERE user_id=$1 ORDER BY updated_at DESC,id DESC`, u.ID); err != nil {
		return loadErr
	}
	input := q
	if q.Has("segment") {
		id, err := strconv.ParseInt(q.Get("segment"), 10, 32)
		if err != nil || id <= 0 {
			return invalid
		}
		var raw []byte
		err = a.db.QueryRowContext(ctx, `SELECT id,name,filters FROM subscriber_segments WHERE id=$1 AND user_id=$2`, id, u.ID).Scan(&d.Current.ID, &d.Current.Name, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return echo.NewHTTPError(404, l.T("segments.notFound"))
		}
		if err != nil {
			return loadErr
		}
		input = url.Values{}
		if err = json.Unmarshal(raw, &input); err != nil || len(input) == 0 {
			return invalid
		}
	}
	f, err := parseSegment(input)
	if err != nil {
		return invalid
	}
	if !segmentAccess(u, f) {
		return auth.ErrPermDenied
	}
	all, ids := u.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)
	d.AllowOrphans = all
	d.Lists, err = a.core.GetLists("", models.ListStatusActive, all, ids)
	if err != nil {
		return err
	}
	listID, _ := strconv.Atoi(f.Get("list_id"))
	if listID > 0 && !slices.ContainsFunc(d.Lists, func(v models.List) bool { return v.ID == listID }) {
		return invalid
	}
	if err = a.db.SelectContext(ctx, &d.Tags, `SELECT DISTINCT tag FROM subscriber_tags t WHERE $1 OR EXISTS(SELECT FROM subscriber_lists sl WHERE sl.subscriber_id=t.subscriber_id AND sl.list_id=ANY($2::int[])) ORDER BY tag LIMIT 200`, all, pq.Array(ids)); err != nil {
		return loadErr
	}
	page := 1
	if q.Has("page") {
		v, e := strconv.ParseInt(q.Get("page"), 10, 32)
		if e != nil || v < 1 {
			return invalid
		}
		page = int(v)
	}
	attrs := map[string]string{}
	for _, key := range []string{"country", "city", "company", "tier"} {
		if f.Has(key) {
			attrs[key] = f.Get(key)
		}
	}
	if f.Has("key") {
		attrs[f.Get("key")] = f.Get("value")
	}
	rawAttrs, _ := json.Marshal(attrs)
	var total int
	var rows []byte
	const limit = 20
	err = a.queries.SegmentMembers.QueryRowContext(ctx, all, pq.Array(ids), listID, f.Get("status"), f.Get("subscription_status"), f.Get("tag"), string(rawAttrs), f.Get("search"), limit, int64(page-1)*limit).Scan(&total, &rows)
	if err != nil || json.Unmarshal(rows, &d.Members) != nil {
		return loadErr
	}
	if d.Current.ID > 0 {
		f.Set("segment", strconv.Itoa(d.Current.ID))
	}
	d.Page = models.NewPageProps(f, total, page, limit)
	return renderPaginated(c, "admin-segments", d, d.Page, len(d.Members))
}

func (a *App) ChangeSegment(c *echo.Context) error {
	u := auth.GetUser(c)
	r := c.Request()
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !segmentAccess(u, nil) || media != "application/json" || r.Header.Get("X-Segment") != "1" || http.NewCrossOriginProtection().Check(r) != nil {
		return auth.ErrPermDenied
	}
	l := a.adminLanguage(c).L
	req := struct {
		Action  string            `json:"action"`
		ID      int               `json:"id"`
		Name    string            `json:"name"`
		Filters map[string]string `json:"filters"`
	}{}
	invalid := echo.NewHTTPError(400, l.T("segments.invalid"))
	loadErr := echo.NewHTTPError(500, l.T("segments.error"))
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		return invalid
	}
	ctx := r.Context()
	if req.Action == "delete" && req.ID > 0 {
		res, err := a.db.ExecContext(ctx, `DELETE FROM subscriber_segments WHERE user_id=$1 AND id=$2`, u.ID, req.ID)
		if err != nil {
			return loadErr
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return echo.NewHTTPError(404, l.T("segments.notFound"))
		}
		return c.JSON(200, okResp{true})
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Action != "save" || req.Name == "" || utf8.RuneCountInString(req.Name) > 80 || strings.IndexFunc(req.Name, unicode.IsControl) >= 0 {
		return invalid
	}
	vals := url.Values{}
	for k, v := range req.Filters {
		vals.Set(k, v)
	}
	f, err := parseSegment(vals)
	if err != nil || len(f) == 0 {
		return invalid
	}
	if !segmentAccess(u, f) {
		return auth.ErrPermDenied
	}
	listID, _ := strconv.Atoi(f.Get("list_id"))
	b, _ := json.Marshal(f)
	var id int
	err = a.db.QueryRowContext(ctx, `INSERT INTO subscriber_segments(user_id,name,filters) SELECT $1,$2,$3::jsonb WHERE ($4::int=0 OR EXISTS(SELECT FROM lists WHERE id=$4 AND status='active')) ON CONFLICT (user_id,name) DO NOTHING RETURNING id`, u.ID, req.Name, string(b), listID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return echo.NewHTTPError(409, l.T("segments.conflict"))
	}
	if err != nil {
		return loadErr
	}
	return c.JSON(200, okResp{id})
}
