package main

import (
	"os"
	"testing"
	"time"

	"github.com/knadh/listmonk/internal/i18n"
)

func TestAdminLanguageDates(t *testing.T) {
	date := time.Date(2026, 3, 4, 5, 6, 0, 0, time.Local)
	for _, tc := range []struct{ lang, short, long, compact, interval string }{
		{"zh-CN", "2026-03-04 05:06", "2026年3月4日", "03-04 05:06", "2026-03-04 - 2026-03-05"},
		{"en", "Wed, 04 Mar 2026, 05:06", "March 04, 2026", "Wed, 4 Mar, 05:06", "Wed 04 - Thu 05 Mar 2026"},
	} {
		b, err := os.ReadFile("../i18n/" + tc.lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		l, err := i18n.New(b)
		if err != nil {
			t.Fatal(err)
		}
		f := initTplFuncs(l, &UrlConfig{})
		short := f["NiceDate"].(func(any, ...bool) string)(date, true)
		long := f["LongDate"].(func(any) string)(date)
		compact := f["CompactDate"].(func(any, ...bool) string)(date, true, true)
		interval := f["FormatTimestamps"].(func(any, any) string)(date, date.AddDate(0, 0, 1))
		if short != tc.short || long != tc.long || compact != tc.compact || interval != tc.interval {
			t.Errorf("%s: %q, %q, %q, %q", tc.lang, short, long, compact, interval)
		}
	}
}
