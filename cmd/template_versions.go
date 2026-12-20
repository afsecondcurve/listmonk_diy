package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

type templateVersionInfo struct {
	Version      int       `db:"version" json:"version"`
	CreatedAt    time.Time `db:"created_at" json:"created_at"`
	Author       string    `db:"author" json:"author"`
	CreatedBy    *int      `db:"created_by" json:"created_by"`
	Note         string    `db:"note" json:"note"`
	RestoredFrom *int      `db:"restored_from" json:"restored_from"`
}

type templateImpact struct {
	Recent    json.RawMessage `db:"recent" json:"recent"`
	Campaigns int             `db:"campaigns" json:"campaigns"`
	Active    int             `db:"active" json:"active"`
	Partial   bool            `json:"partial"`
}

func (a *App) TemplateVersions(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "private, no-store")
	u := auth.GetUser(c)
	id := getID(c)
	before, err := strconv.ParseInt(c.QueryParam("before"), 10, 32)
	if c.QueryParams().Has("before") && (err != nil || before < 1) {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("versions.invalid"))
	}
	rows := []templateVersionInfo{}
	ctx := c.Request().Context()
	if err := a.queries.TemplateVersions.SelectContext(ctx, &rows, id, before, u.HasPerm(auth.PermUsersGet)); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, a.i18n.T("versions.loadError"))
	}
	var impact *templateImpact
	if before == 0 {
		if len(rows) == 0 {
			return echo.NewHTTPError(http.StatusNotFound, a.i18n.T("versions.loadError"))
		}
		if u.HasPerm(auth.PermCampaignsGetAll) || u.HasPerm(auth.PermCampaignsGet) {
			all, ids := u.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)
			all = all || u.HasPerm(auth.PermCampaignsGetAll)
			impact = &templateImpact{Partial: !all}
			if err := a.queries.TemplateImpact.GetContext(ctx, impact, id, all, pq.Array(ids)); err != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, a.i18n.T("versions.loadError"))
			}
		}
	}
	return c.JSON(http.StatusOK, okResp{map[string]any{"results": rows[:min(20, len(rows))], "more": len(rows) > 20, "impact": impact}})
}

func (a *App) readTemplateVersion(c *echo.Context) (models.Template, error) {
	c.Response().Header().Set("Cache-Control", "private, no-store")
	var t models.Template
	v, err := strconv.ParseInt(c.Param("version"), 10, 32)
	if err != nil || v < 1 {
		return t, echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("versions.invalid"))
	}
	err = a.queries.TemplateVersion.GetContext(c.Request().Context(), &t, getID(c), v)
	if err == sql.ErrNoRows {
		return t, echo.NewHTTPError(http.StatusNotFound, a.i18n.T("versions.loadError"))
	}
	if err != nil {
		return t, echo.NewHTTPError(http.StatusInternalServerError, a.i18n.T("versions.loadError"))
	}
	return t, nil
}

func (a *App) TemplateVersion(c *echo.Context) error {
	t, err := a.readTemplateVersion(c)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, okResp{t})
}

func (a *App) PreviewTemplateVersion(c *echo.Context) error {
	t, err := a.readTemplateVersion(c)
	if err != nil {
		return err
	}
	out, err := a.previewTemplate(t)
	if err != nil {
		return err
	}
	return renderSandboxedHTML(c, string(out))
}

func (a *App) RestoreTemplateVersion(c *echo.Context) error {
	u := auth.GetUser(c)
	if !u.HasPerm(auth.PermTemplatesGet) || !u.HasPerm(auth.PermTemplatesManage) {
		return auth.ErrPermDenied
	}
	var req struct {
		Version   int    `json:"version"`
		Note      string `json:"note"`
		Confirmed bool   `json:"confirmed"`
	}
	if err := c.Bind(&req); err != nil {
		return err
	}
	if !req.Confirmed || req.Version < 1 {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("versions.invalid"))
	}
	t, err := a.readTemplateVersion(c)
	if err != nil {
		return err
	}
	if t.Version >= req.Version {
		return echo.NewHTTPError(http.StatusConflict, a.i18n.T("versions.conflict"))
	}
	source := t.Version
	t.Version = req.Version
	return a.saveTemplate(c, templateRequest{Template: t, Note: req.Note}, source)
}

func (a *App) currentTxTemplate(c *echo.Context, id int) (*models.Template, error) {
	var v int
	if err := a.queries.TxTemplateVersion.GetContext(c.Request().Context(), &v, id); err != nil {
		return nil, err
	}
	if cached, err := a.manager.GetTpl(id); err == nil && cached.Version == v {
		return cached, nil
	}
	t, err := a.core.GetTemplate(id, false)
	if err != nil {
		return nil, err
	}
	if err := t.Compile(a.manager.GenericTemplateFuncs()); err != nil {
		return nil, err
	}
	a.manager.CacheTpl(id, &t)
	cached, err := a.manager.GetTpl(id)
	if err != nil || cached.Version < t.Version {
		// 内嵌图片替换后重新编译可能失败，不能静默使用上一版本。
		return nil, errors.New("transactional template cache refresh failed")
	}
	return cached, nil
}
