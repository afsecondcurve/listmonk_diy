package main

import (
	"html"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

func TestCampaignStatusFilter(t *testing.T) {
	for _, lang := range []string{"zh-CN", "en"} {
		t.Run(lang, func(t *testing.T) {
			b, err := os.ReadFile("../i18n/" + lang + ".json")
			if err != nil {
				t.Fatal(err)
			}
			l, err := i18n.New(b)
			if err != nil {
				t.Fatal(err)
			}
			views := template.New("admin").Funcs(initTplFuncs(l, &UrlConfig{RootPath: "/mail/"}))
			template.Must(views.Parse(`{{define "admin-header"}}{{end}}{{define "admin-footer"}}{{end}}{{define "campaign-preview"}}{{end}}`))
			template.Must(views.ParseFiles("../static/admin/views/campaigns.html", "../static/admin/partials/campaigns-table.html",
				"../static/admin/partials/filter-badge.html", "../static/admin/partials/avatar.html",
				"../static/admin/partials/pagination.html", "../static/admin/partials/empty-state.html"))

			q := url.Values{"query": {"a+b"}, "status": {"draft"}, "tag": {"a&b"}, "page": {"2"}, "order": {"asc"}}
			data := campaignsView{Page: models.NewPageProps(q, 21, 2, 20), Statuses: campaignFilterStatuses,
				Campaigns: []models.Campaign{{Status: "draft", Type: "optin", Tags: []string{"x+y"}}}}
			var buf strings.Builder
			if err := views.ExecuteTemplate(&buf, "admin-campaigns", adminTplData{Data: data, L: l}); err != nil {
				t.Fatal(err)
			}
			out := html.UnescapeString(buf.String())
			form, _, _ := strings.Cut(out, "</form>")
			if strings.Count(form, `name="status"`) != 1 || strings.Contains(form, `name="page"`) {
				t.Fatal("status must replace the old filter and reset pagination")
			}
			for _, want := range []string{
				`action="/mail/admin/campaigns"`, `name="tag" value="a&b"`, `name="order" value="asc"`,
				`value="draft" selected`, l.T("campaigns.allStatuses"),
				`?status=draft&order=asc&query=a%2Bb&tag=a%26b`,
				`?tag=x%2By&order=asc&query=a%2Bb&status=draft`,
				`?type=optin&order=asc&query=a%2Bb&status=draft&tag=a%26b`,
			} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q", want)
				}
			}
			for _, s := range []string{"draft", "scheduled", "running", "paused", "finished", "cancelled"} {
				if !strings.Contains(form, `<option value="`+s+`"`) || !strings.Contains(form, l.T("globals.terms."+s)) {
					t.Errorf("missing status option %s", s)
				}
			}
		})
	}
}

func TestCampaignStatusInvalid(t *testing.T) {
	a := &App{adminLanguages: map[string]adminLocale{"en": {L: settingsTestApp(t).i18n}}}
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/admin/campaigns?status=draft&status=invalid", nil), httptest.NewRecorder())
	_, _, err := a.getViewCampaigns(c)
	if e, ok := err.(*echo.HTTPError); !ok || e.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid status to be rejected, got %v", err)
	}
}
