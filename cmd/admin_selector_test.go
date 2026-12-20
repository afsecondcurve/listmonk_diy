package main

import (
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/knadh/listmonk/internal/i18n"
)

func TestAdminLanguageSelector(t *testing.T) {
	noop := func(...any) string { return "" }
	views := template.New("admin").Funcs(template.FuncMap{
		"URI":  func(p string) string { return "/mail" + p },
		"Icon": noop, "dict": noop, "ToJSON": noop,
	})
	template.Must(views.Parse(`{{define "admin-sidebar"}}{{end}}{{define "admin-global-notices"}}{{end}}
		{{define "avatar-icon"}}{{end}}{{define "media-gallery"}}{{end}}`))
	template.Must(views.ParseFiles("../static/admin/views/base.html", "../static/admin/views/message.html", "../static/admin/views/media-fragment.html"))

	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("../i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		l, err := i18n.New(b)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"admin-header", "admin-message", "admin-media-fragment"} {
			t.Run(lang+"/"+name, func(t *testing.T) {
				var out strings.Builder
				if err := views.ExecuteTemplate(&out, name, adminTplData{Data: adminView{}, Lang: lang, L: l}); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out.String(), `<html lang="`+lang+`">`) {
					t.Error("incorrect document language")
				}
				if name != "admin-header" {
					return
				}
				_, bar, _ := strings.Cut(out.String(), `<header class="main-bar">`)
				bar, _, _ = strings.Cut(bar, `</header>`)
				for _, want := range []string{`<select`, `aria-label="` + l.T("globals.fields.language") + `"`,
					`data-cookie-path="/mail/admin"`, `value="` + lang + `" selected`, `>简体中文</option>`, `>English</option>`} {
					if !strings.Contains(bar, want) {
						t.Errorf("missing %q in top bar", want)
					}
				}
				if strings.Count(bar, " selected") != 1 {
					t.Error("expected exactly one selected language")
				}
				out.Reset()
				if err := views.ExecuteTemplate(&out, name, adminTplData{Data: adminView{}, Lang: lang, L: l, AutoLanguage: true}); err != nil {
					t.Fatal(err)
				}
				auto := out.String()
				if !strings.Contains(auto, `data-preference="auto"`) ||
					!strings.Contains(auto, `value="auto" selected>`+l.T("globals.terms.browserLanguage")+`</option>`) ||
					strings.Count(auto, " selected") != 1 {
					t.Error("browser preference is not selected")
				}
			})
		}
	}
}
