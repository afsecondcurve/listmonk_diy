package main

import (
	"bytes"
	"encoding/json"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/utils"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
	xhtml "golang.org/x/net/html"
)

func (a *App) scopedPreviewContacts(c *echo.Context, id, after int, term string) ([]models.Subscriber, error) {
	u := auth.GetUser(c)
	if !u.HasPerm(auth.PermSubscribersGet) && !u.HasPerm(auth.PermSubscribersGetAll) {
		return nil, auth.ErrPermDenied
	}
	all, ids := u.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)
	if !all && len(ids) == 0 {
		return nil, auth.ErrPermDenied
	}
	var lists []int
	if raw := c.FormValue("list_ids"); raw != "" {
		if len(raw) > 32768 || json.Unmarshal([]byte(raw), &lists) != nil || lists == nil {
			return nil, echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("campaigns.fieldInvalidListIDs"))
		}
	}
	var rows []models.Subscriber
	err := a.queries.PreviewSubscribers.SelectContext(c.Request().Context(), &rows, getID(c), all, pq.Array(ids), pq.Array(lists), id, after, term)
	if err != nil {
		a.log.Printf("preview contact lookup: %T", err)
		return nil, echo.NewHTTPError(http.StatusInternalServerError, a.i18n.T("personalPreview.error"))
	}
	return rows, nil
}

func (a *App) PreviewSubscribers(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "private, no-store")
	if err := a.checkCampaignPerm(auth.PermTypeGet, getID(c), c); err != nil {
		return err
	}
	q := strings.TrimSpace(c.FormValue("search"))
	after, err := strconv.ParseInt(c.FormValue("after"), 10, 32)
	if (c.FormValue("after") != "" && err != nil) || after < 0 || len(q) > 256 {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("personalPreview.error"))
	}
	rows, err := a.scopedPreviewContacts(c, 0, int(after), q)
	if err != nil {
		return err
	}
	results := make([]map[string]any, 0, 10)
	for _, s := range rows[:min(len(rows), 10)] {
		results = append(results, map[string]any{"id": s.ID, "name": s.Name, "email": s.Email, "status": s.Status, "lists": s.ParsedLists()})
	}
	return c.JSON(http.StatusOK, okResp{map[string]any{"results": results, "more": len(rows) > 10}})
}

func (a *App) personalPreview(c *echo.Context, camp *models.Campaign) error {
	c.Response().Header().Set("Cache-Control", "private, no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	invalid := func() error { return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("personalPreview.error")) }
	mode := c.FormValue("preview_mode")
	if mode == "" && c.FormValue("subscriber_id") != "" {
		mode = "subscriber"
	}
	sub := dummySubscriber
	switch mode {
	case "sample":
	case "custom":
		raw := strings.TrimSpace(c.FormValue("attribs"))
		if raw == "" {
			raw = "{}"
		}
		sub.Name = strings.TrimSpace(c.FormValue("name"))
		sub.Email = strings.TrimSpace(c.FormValue("email"))
		// 不复用默认联系人的 map，避免并发预览之间泄露自定义属性。
		sub.Attribs = nil
		if len(raw) > 16384 || len(sub.Name) > 1000 || len(sub.Email) > 320 || !utils.ValidateEmail(sub.Email) ||
			json.Unmarshal([]byte(raw), &sub.Attribs) != nil || sub.Attribs == nil {
			return invalid()
		}
	case "subscriber":
		id, err := strconv.ParseInt(c.FormValue("subscriber_id"), 10, 32)
		if err != nil || id <= 0 {
			return invalid()
		}
		rows, err := a.scopedPreviewContacts(c, int(id), 0, "")
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return auth.ErrPermDenied
		}
		sub = rows[0]
	default:
		return invalid()
	}
	camp.UUID = dummyUUID
	sub.UUID = dummyUUID
	camp.ListUUIDs = nil
	camp.Lists = maskRestrictedLists(auth.GetUser(c), camp.Lists)
	if err := camp.CompileTemplate(a.manager.TemplateFuncs(camp, models.CampPreview)); err != nil {
		return invalid()
	}
	msg, err := a.manager.NewCampaignMessage(camp, sub)
	if err != nil {
		return invalid()
	}
	content := string(msg.Body())
	if camp.ContentType == models.CampaignContentTypePlain {
		content = "<pre>" + html.EscapeString(content) + "</pre>"
	}
	if mode != "sample" {
		content, err = privatePreviewHTML(content)
		if err != nil {
			return invalid()
		}
	}
	if c.FormValue("preview_mode") == "" {
		c.Response().Header().Set("Content-Security-Policy", "sandbox; "+privatePreviewPolicy)
		return c.HTML(http.StatusOK, content)
	}
	return c.JSON(http.StatusOK, okResp{map[string]any{"body": content, "subject": msg.Subject(), "from": msg.From()}})
}

const privatePreviewPolicy = "default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'"

// 沙箱禁止脚本与弹窗。移除能导航或请求外部资源的标记，CSP 还会拦截 CSS 中的远程资源。
func privatePreviewHTML(body string) (string, error) {
	doc, err := xhtml.Parse(strings.NewReader(body))
	if err != nil {
		return "", err
	}
	var remove []*xhtml.Node
	var head *xhtml.Node
	for n := range doc.Descendants() {
		if n.Type != xhtml.ElementNode {
			continue
		}
		switch n.Data {
		case "head":
			head = n
		case "script", "iframe", "frame", "frameset", "object", "embed", "link", "meta", "base", "svg", "math", "form", "template", "noscript", "applet":
			remove = append(remove, n)
			continue
		}
		attrs := n.Attr[:0]
		for _, a := range n.Attr {
			if strings.HasPrefix(a.Key, "on") {
				continue
			}
			switch a.Key {
			case "src":
				if n.Data != "img" || !strings.HasPrefix(a.Val, "data:image/") {
					continue
				}
			case "href", "action", "formaction", "poster", "srcset", "background", "ping", "srcdoc", "data", "autofocus":
				continue
			}
			attrs = append(attrs, a)
		}
		n.Attr = attrs
	}
	for _, n := range remove {
		n.Parent.RemoveChild(n)
	}
	var buf bytes.Buffer
	if head != nil {
		head.InsertBefore(&xhtml.Node{Type: xhtml.ElementNode, Data: "meta", Attr: []xhtml.Attribute{
			{Key: "http-equiv", Val: "Content-Security-Policy"}, {Key: "content", Val: privatePreviewPolicy},
		}}, head.FirstChild)
	}
	if err := xhtml.Render(&buf, doc); err != nil {
		return "", err
	}
	return buf.String(), nil
}
