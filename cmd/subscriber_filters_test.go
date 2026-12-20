package main

import (
	"html/template"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/models"
)

func renderSubscriberFilters(t *testing.T, d subscribersView) string {
	t.Helper()
	b, err := os.ReadFile("../i18n/en.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := i18n.New(b)
	if err != nil {
		t.Fatal(err)
	}
	views := template.New("admin").Funcs(initTplFuncs(l, &UrlConfig{RootPath: "/mail"}))
	for _, name := range []string{"admin-header", "admin-footer", "filter-badge", "avatar-icon", "pagination", "list-selector", "manage-lists-form", "empty-state", "no-matches"} {
		template.Must(views.New(name).Parse(` `))
	}
	template.Must(views.ParseFiles("../static/admin/views/subscribers.html"))
	var out strings.Builder
	if err := views.ExecuteTemplate(&out, "admin-subscribers", adminTplData{Data: d, L: l}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestSubscriberFiltersForm(t *testing.T) {
	d := subscribersView{AllLists: []models.List{{Base: models.Base{ID: 7}, Name: "News"}},
		Page: models.NewPageProps(url.Values{"list_id": {"7"}, "status": {"disabled"}, "subscription_status": {"confirmed"},
			"search": {"Lee"}, "page": {"2"}, "per_page": {"10"}}, 30, 2, 10)}
	page := renderSubscriberFilters(t, d)
	for _, field := range []string{"list_id", "status", "subscription_status"} {
		if strings.Count(page, `name="`+field+`"`) != 1 || !strings.Contains(page, `<select name="`+field+`"`) {
			t.Errorf("expected one visible selector for %s without hidden duplicate", field)
		}
	}
	for _, want := range []string{`value="7" selected>News`, `value="confirmed" selected`, `value="disabled" selected`, `value="Lee"`, `name="per_page" value="10"`, `list_id=7`, `subscription_status=confirmed`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, denied := range []string{`name="page"`, `name="query"`, `/subscribers/import`, `btn-delete-subscribers`} {
		if strings.Contains(page, denied) {
			t.Errorf("unexpected %q", denied)
		}
	}
	d.Profile.PermissionsMap = map[string]struct{}{auth.PermSubscribersImport: {}, auth.PermSubscribersSqlQuery: {}}
	page = renderSubscriberFilters(t, d)
	for _, want := range []string{`href="/mail/admin/subscribers/import`, `name="query"`, `:method="advanced ? 'post' : 'get'"`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSubscriberFiltersListScope(t *testing.T) {
	d := subscribersView{CurrentList: &models.List{Base: models.Base{ID: 7}, Name: "News", Status: models.ListStatusActive},
		Page: models.NewPageProps(url.Values{"list_id": {"9"}, "status": {"disabled"}}, 1, 1, 10)}
	d.Profile.PermissionsMap = map[string]struct{}{auth.PermSubscribersImport: {}, auth.PermListManageAll: {}}
	page := renderSubscriberFilters(t, d)
	for _, want := range []string{`action="/mail/admin/subscribers/lists/7"`, `href="/mail/admin/subscribers/lists/7" data-testid="reset-filters"`, `href="/mail/admin/subscribers/import?list_id=7"`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(page, `name="list_id"`) || strings.Contains(page, `value="none"`) {
		t.Error("fixed list page must not offer contradictory list filters")
	}

	// 旧链接中的重复名单参数不能在二次搜索时缩减成第一项或重置为全库。
	d.CurrentList = nil
	d.Page = models.NewPageProps(url.Values{"list_id": {"7", "9"}}, 1, 1, 10)
	page = renderSubscriberFilters(t, d)
	for _, want := range []string{`name="list_id" value="7"`, `name="list_id" value="9"`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSubscriberFiltersStatusShortcutKeepsList(t *testing.T) {
	d := subscribersView{Subscribers: []models.Subscriber{{Status: models.SubscriberStatusDisabled}},
		Page: models.NewPageProps(url.Values{"list_id": {"7"}, "subscription_status": {"confirmed"}}, 1, 1, 10)}
	page := renderSubscriberFilters(t, d)
	if !strings.Contains(page, `href="/mail/admin/subscribers?status=disabled&amp;list_id=7&amp;subscription_status=confirmed"`) {
		t.Error("status shortcut must retain the selected list and subscription filter")
	}
}

func TestSubscriberFiltersOrphans(t *testing.T) {
	d := subscribersView{Page: models.NewPageProps(url.Values{"subscription_status": {"none"}}, 1, 1, 10)}
	page := renderSubscriberFilters(t, d)
	if !strings.Contains(page, `value="none" selected`) || !strings.Contains(page, `:disabled="filterSubscription === 'none'`) {
		t.Error("orphan filter must not allow conflicting list selection")
	}
}
