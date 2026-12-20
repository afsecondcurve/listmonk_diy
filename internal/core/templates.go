package core

import (
	"database/sql"
	"net/http"

	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

// GetTemplates retrieves templates filtered by name and type.
func (c *Core) GetTemplates(searchStr, typ string, noBody bool, orderBy, order string) ([]models.Template, error) {
	if order == "" {
		order = models.OrderAsc
	}

	var (
		out            = []models.Template{}
		queryStr, stmt = makeSearchQuery(searchStr, orderBy, order, c.q.GetTemplates, templateQuerySortFields)
	)
	if err := c.db.Select(&out, stmt, 0, noBody, typ, queryStr); err != nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorFetching", "name", "{globals.terms.templates}", "error", pqErrMsg(err)))
	}

	return out, nil
}

// GetTemplate retrieves a given template.
func (c *Core) GetTemplate(id int, noBody bool) (models.Template, error) {
	var (
		out     []models.Template
		_, stmt = makeSearchQuery("", "", models.OrderAsc, c.q.GetTemplates, templateQuerySortFields)
	)
	if err := c.db.Select(&out, stmt, id, noBody, "", ""); err != nil {
		return models.Template{}, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorFetching", "name", "{globals.terms.templates}", "error", pqErrMsg(err)))
	}

	if len(out) == 0 {
		return models.Template{}, echo.NewHTTPError(http.StatusBadRequest,
			c.i18n.Ts("globals.messages.notFound", "name", "{globals.terms.template}"))
	}

	return out[0], nil
}

// CreateTemplate creates a new template.
func (c *Core) CreateTemplate(t models.Template, actor int, note string) (models.Template, error) {
	var id int
	if err := c.q.CreateTemplate.Get(&id, t.Name, t.Type, t.Subject, t.Body, t.BodySource, actor, note); err != nil {
		c.log.Printf("error creating template: %T", err)
		return models.Template{}, echo.NewHTTPError(http.StatusInternalServerError, c.i18n.T("versions.saveError"))
	}
	return c.GetTemplate(id, false)
}

// UpdateTemplate saves the validated content and its immutable revision in one statement.
func (c *Core) UpdateTemplate(t models.Template, actor int, note string, restoredFrom int) (models.Template, error) {
	var out models.Template
	err := c.q.UpdateTemplate.Get(&out, t.ID, t.Name, t.Subject, t.Body, t.BodySource, t.Version, actor, note, restoredFrom)
	if err == sql.ErrNoRows {
		return out, echo.NewHTTPError(http.StatusConflict, c.i18n.T("versions.conflict"))
	}
	if err != nil {
		c.log.Printf("error saving template revision: %T", err)
		return out, echo.NewHTTPError(http.StatusInternalServerError, c.i18n.T("versions.saveError"))
	}
	return out, nil
}

// SetDefaultTemplate sets a template as default.
func (c *Core) SetDefaultTemplate(id int) error {
	if _, err := c.q.SetDefaultTemplate.Exec(id); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorUpdating", "name", "{globals.terms.template}", "error", pqErrMsg(err)))
	}

	return nil
}

// DeleteTemplate deletes a given template.
func (c *Core) DeleteTemplate(id, version int) error {
	var delID int
	if err := c.q.DeleteTemplate.Get(&delID, id, version); err != nil && err != sql.ErrNoRows {
		return echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorDeleting", "name", "{globals.terms.template}", "error", pqErrMsg(err)))
	}
	if delID == 0 {
		if version > 0 {
			current, err := c.GetTemplate(id, true)
			if err == nil && current.Version != version {
				return echo.NewHTTPError(http.StatusConflict, c.i18n.T("versions.deleteConflict"))
			}
		}
		return echo.NewHTTPError(http.StatusBadRequest, c.i18n.T("templates.cantDeleteDefault"))
	}

	return nil
}
