package main

import (
	"bytes"
	"html/template"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/knadh/stuffbin"
	"github.com/labstack/echo/v5"
)

func TestAdminLanguage(t *testing.T) {
	fs, err := stuffbin.NewLocalFS("/", "../i18n/en.json:/i18n/en.json", "../i18n/zh-CN.json:/i18n/zh-CN.json")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{fs: fs, cfg: &Config{Lang: "en", AdminI18nKeys: []string{"globals.terms.dashboard"}}, urlCfg: &UrlConfig{}, log: log.Default()}
	app.i18n, _, err = getI18nLang("en", fs)
	if err != nil {
		t.Fatal(err)
	}
	app.initAdminLanguages()
	zh := app.adminLanguages["zh-CN"].L
	if got := initTplFuncs(zh, app.urlCfg)["NiceDate"].(func(any, ...bool) string)(time.Date(2026, 3, 4, 5, 6, 0, 0, time.Local), true); got != "2026-03-04 05:06" {
		t.Errorf("中文叠加语言包的日期错误：%s", got)
	}
	public := pubTplRenderer{templates: template.Must(template.New("public").Parse(`{{.L.T "globals.terms.dashboard"}}{{define "admin-login"}}{{.L.T "globals.terms.dashboard"}}{{end}}`))}
	renderer := adminTplRenderer{templates: template.Must(template.New("page").Parse(`{{.Lang}}|{{.ConfigJS.Lang}}|{{.L.T "globals.terms.dashboard"}}|<script>{{.I18nJS}}</script>|{{.SiteL.T "globals.buttons.subscribe"}}`))}
	e := echo.New()
	check := func(cookie, accept, lang, dashboard string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/admin", nil)
		req.Header.Set("Accept-Language", accept)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "lm_admin_lang", Value: cookie})
		}
		c := e.NewContext(req, httptest.NewRecorder())
		c.Set("app", app)
		var out bytes.Buffer
		if err := renderer.Render(c, &out, "page", nil); err != nil {
			t.Fatal(err)
		}
		want := lang + "|" + lang + "|" + dashboard + `|<script>{"globals.terms.dashboard":"` + dashboard + `"}</script>|Subscribe`
		if out.String() != want {
			t.Errorf("cookie %q, browser %q: got %s, want %s", cookie, accept, out.String(), want)
		}
		if app.i18n.T("globals.terms.dashboard") != "Dashboard" || app.cfg.Lang != "en" {
			t.Fatal("global locale changed")
		}
		for name, text := range map[string]string{"public": "Dashboard", "admin-login": dashboard} {
			out.Reset()
			if err := public.Render(c, &out, name, nil); err != nil {
				t.Fatal(err)
			}
			if out.String() != text {
				t.Errorf("%s: got %s, want %s", name, out.String(), text)
			}
		}
	}
	check("", "en-US,en;q=0.9,zh;q=0.8", "en", "Dashboard")
	check("", "zh-CN,zh;q=0.9,en-US;q=0.8", "zh-CN", "数据概览")
	check("", "zh-Hant-TW,en;q=0.5", "zh-CN", "数据概览")
	check("", "fr,zh-Hans;q=0.8,en;q=0.4", "zh-CN", "数据概览")
	check("", "zh;q=0.3,en-GB;q=0.9", "en", "Dashboard")
	check("", "zh;q=0,fr", "en", "Dashboard")
	check("", "fr-FR,ja", "en", "Dashboard")
	check("", "", "en", "Dashboard")
	check("", "zh;q=oops", "en", "Dashboard")
	check("en", "zh-CN", "en", "Dashboard")
	check("zh-CN", "en", "zh-CN", "数据概览")
	check("fr", "en-US", "en", "Dashboard")
	check("bad", "zh", "zh-CN", "数据概览")
	c := e.NewContext(httptest.NewRequest("POST", "/admin/login", nil), httptest.NewRecorder())
	for field, validate := range map[string]func(*echo.Context) error{"username": app.doLogin, "email": app.doFirstTimeSetup} {
		want := app.adminLanguage(c).L.Ts("globals.messages.invalidFields", "name", "{globals.fields."+field+"}")
		if err, ok := validate(c).(*echo.HTTPError); !ok || err.Message != want {
			t.Errorf("%s: got %v, want %s", field, err, want)
		}
	}
	app.fs, err = stuffbin.NewLocalFS("/", "../i18n/en.json:/i18n/en.json")
	if err != nil {
		t.Fatal(err)
	}
	app.initAdminLanguages()
	check("zh-CN", "zh-CN", "en", "Dashboard")
}
