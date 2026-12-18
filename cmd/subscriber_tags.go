package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func (v adminView) CanViewSubscriberTags() bool {
	return v.Profile.ID > 0 && v.Profile.Type == auth.UserTypeUser && v.Profile.HasPerm(auth.PermSubscribersGetAll)
}

func (v adminView) CanManageSubscriberTags() bool {
	return v.CanViewSubscriberTags() && v.Profile.HasPerm(auth.PermSubscribersManage) && v.Profile.HasPerm(auth.PermListManageAll)
}

func normalizeSubscriberTag(raw string) (string, bool) {
	if !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", false
	}
	tag := strings.TrimSpace(raw)
	if tag == "" || utf8.RuneCountInString(tag) > 40 {
		return "", false
	}
	return tag, true
}

type subscriberTagData struct {
	Tags        []string `json:"tags"`
	Suggestions []string `json:"suggestions"`
}

type subscriberTagReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readSubscriberTags(ctx context.Context, db subscriberTagReader, id int, all bool, listIDs []int) (subscriberTagData, error) {
	// 联系人和候选标签都按详情页的可读列表范围过滤，空权限不能解释为全部列表。
	const query = `SELECT ARRAY(SELECT tag FROM subscriber_tags WHERE subscriber_id = s.id ORDER BY tag),
		ARRAY(SELECT DISTINCT t.tag FROM subscriber_tags t
			WHERE ($2 OR EXISTS (SELECT 1 FROM subscriber_lists sl
				WHERE sl.subscriber_id = t.subscriber_id AND sl.list_id = ANY($3::int[])))
			AND NOT EXISTS (SELECT 1 FROM subscriber_tags own WHERE own.subscriber_id = s.id AND own.tag = t.tag)
			ORDER BY t.tag LIMIT 100)
		FROM subscribers s WHERE s.id = $1 AND ($2 OR EXISTS (SELECT 1 FROM subscriber_lists sl
			WHERE sl.subscriber_id = s.id AND sl.list_id = ANY($3::int[])))`
	var data subscriberTagData
	err := db.QueryRowContext(ctx, query, id, all, pq.Array(listIDs)).Scan(pq.Array(&data.Tags), pq.Array(&data.Suggestions))
	return data, err
}

func (a *App) GetSubscriberTags(c *echo.Context) error {
	v := newAdminView(c, "", "", "subscribers.all")
	if !v.CanViewSubscriberTags() {
		return auth.ErrPermDenied
	}
	all, listIDs := v.Profile.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)
	data, err := readSubscriberTags(c.Request().Context(), a.db, getID(c), all, listIDs)
	if err != nil {
		return a.subscriberTagError(c, err)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, okResp{data})
}

var errSubscriberTagLimit = errors.New("subscriber tag limit reached")

func (a *App) subscriberTagError(c *echo.Context, err error) error {
	l := a.adminLanguage(c).L
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return echo.NewHTTPError(http.StatusNotFound, l.T("globals.terms.notFound"))
	case errors.Is(err, errSubscriberTagLimit):
		return echo.NewHTTPError(http.StatusConflict, l.T("subscriberTags.limit"))
	default:
		a.log.Printf("subscriber tags: %T", err)
		return echo.NewHTTPError(http.StatusInternalServerError, l.T("subscriberTags.error"))
	}
}

func changeSubscriberTag(ctx context.Context, tx *sql.Tx, id int, action, tag string) error {
	// 即使还没有任何标签，也要先锁联系人行。下一条语句使用读已提交的新快照，避免并发突破 20 个上限。
	var locked int
	if err := tx.QueryRowContext(ctx, `SELECT id FROM subscribers WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
		return err
	}
	if action == "remove" {
		_, err := tx.ExecContext(ctx, `DELETE FROM subscriber_tags WHERE subscriber_id = $1 AND tag = $2`, id, tag)
		return err
	}
	var others int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM subscriber_tags WHERE subscriber_id = $1 AND tag <> $2`, id, tag).Scan(&others); err != nil {
		return err
	}
	if others >= 20 {
		return errSubscriberTagLimit
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO subscriber_tags(subscriber_id,tag) VALUES ($1,$2) ON CONFLICT DO NOTHING`, id, tag)
	return err
}

func (a *App) UpdateSubscriberTags(c *echo.Context) error {
	v := newAdminView(c, "", "", "subscribers.all")
	if !v.CanManageSubscriberTags() {
		return auth.ErrPermDenied
	}
	r := c.Request()
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" || r.Header.Get("X-Subscriber-Tags") != "1" || http.NewCrossOriginProtection().Check(r) != nil {
		return auth.ErrPermDenied
	}
	var req struct {
		Action string `json:"action"`
		Tag    string `json:"tag"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || (req.Action != "add" && req.Action != "remove") {
		return echo.NewHTTPError(http.StatusBadRequest, a.adminLanguage(c).L.T("subscriberTags.invalid"))
	}
	tag, ok := normalizeSubscriberTag(req.Tag)
	if !ok {
		return echo.NewHTTPError(http.StatusBadRequest, a.adminLanguage(c).L.T("subscriberTags.invalid"))
	}
	tx, err := a.db.BeginTx(r.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return a.subscriberTagError(c, err)
	}
	defer tx.Rollback()
	if err := changeSubscriberTag(r.Context(), tx, getID(c), req.Action, tag); err != nil {
		return a.subscriberTagError(c, err)
	}
	if err := tx.Commit(); err != nil {
		return a.subscriberTagError(c, err)
	}
	return a.GetSubscriberTags(c)
}
