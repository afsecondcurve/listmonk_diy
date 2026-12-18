package main

import (
	"html/template"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

func TestReplyReportPermissions(t *testing.T) {
	p := map[string]struct{}{auth.PermSubscribersGetAll: {}, auth.PermListGetAll: {}, auth.PermBouncesGet: {}, auth.PermCampaignsGetAll: {}, auth.PermCampaignsGetAnalytics: {}}
	v := adminView{Profile: auth.User{Base: auth.Base{ID: 1}, Type: auth.UserTypeUser, PermissionsMap: p}}
	if !v.CanViewReplies() {
		t.Fatal("denied full reader")
	}
	for k := range p {
		delete(p, k)
		if v.CanViewReplies() {
			t.Fatal("missing", k)
		}
		c := echo.New().NewContext(httptest.NewRequest("GET", "/admin/subscribers/replies", nil), httptest.NewRecorder())
		c.Set(auth.UserHTTPCtxKey, v.Profile)
		if err := (&App{}).ViewReplyReport(c); err != auth.ErrPermDenied {
			t.Fatalf("handler did not reject missing %s: %v", k, err)
		}
		p[k] = struct{}{}
	}
	v.Profile.Type = auth.UserTypeAPI
	if v.CanViewReplies() {
		t.Fatal("API user")
	}
	v.Profile.Type = auth.UserTypeUser
	v.Profile.ID = 0
	if v.CanViewReplies() {
		t.Fatal("no user")
	}
}

func TestReplyReportFilters(t *testing.T) {
	for _, raw := range []string{"campaign_id=", "subscriber_id=0", "campaign_id=2147483648", "campaign_id=2&campaign_id=3", "page=-1", "page=0", "per_page=51", "user_id=2"} {
		q, _ := url.ParseQuery(raw)
		if _, ok := parseReplyFilter(q); ok {
			t.Fatal(raw)
		}
	}
	q, _ := url.ParseQuery("campaign_id=2&subscriber_id=1&page=3")
	if f, ok := parseReplyFilter(q); !ok || f.CampaignID != 2 || f.SubscriberID != 1 || f.Page != 3 || f.Limit != 20 {
		t.Fatal(f)
	}
	if (replySummary{}).Rate() != "—" || (replySummary{People: 1, Accepted: 3}).Rate() != "33.33%" {
		t.Fatal("rate")
	}
}

func TestReplyReportTemplates(t *testing.T) {
	for _, lang := range []string{"zh-CN", "en"} {
		b, err := os.ReadFile("../i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		l, err := i18n.New(b)
		if err != nil {
			t.Fatal(err)
		}
		views := template.New("admin").Funcs(initTplFuncs(l, &UrlConfig{RootPath: "/mail/"}))
		template.Must(views.Parse(`{{define "admin-header"}}{{end}}{{define "admin-footer"}}{{end}}{{define "breadcrumbs"}}{{end}}{{define "avatar-icon"}}{{end}}{{define "empty-state"}}{{end}}`))
		template.Must(views.ParseFiles("../static/admin/views/reply-report.html", "../static/admin/partials/subscriber-info.html", "../static/admin/partials/pagination.html"))
		render := func(name string, data any) string {
			var out strings.Builder
			if err := views.ExecuteTemplate(&out, name, adminTplData{Data: data, L: l, Lang: lang}); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), ">replies.") || strings.Contains(out.String(), "<script>alert") {
				t.Fatal("missing translation or unsafe subject")
			}
			return out.String()
		}
		d := replyReportView{Filter: replyFilter{CampaignID: 7}, Summary: replySummary{People: 1, Accepted: 2}, Rows: []replyRow{{Kind: "human", Subject: "<script>alert(1)</script>", SubscriberID: 5}}}
		d.Page = models.NewPageProps(url.Values{"campaign_id": {"7"}}, 21, 1, 20)
		html := render("admin-reply-report", d)
		if !strings.Contains(html, "50.00%") || !strings.Contains(html, "/mail/admin/subscribers/5") || !strings.Contains(html, "&lt;script&gt;") || !strings.Contains(html, "campaign_id=7") || !strings.Contains(html, "page=2") {
			t.Fatal(html)
		}
		d.Rows = nil
		if !strings.Contains(render("admin-reply-report", d), "/mail/admin/user/profile") {
			t.Fatal("missing empty state")
		}
		s := subscriberView{AcceptedCampaigns: 8, CampaignHistory: []contactCampaign{{CampaignID: 7, Status: "accepted"}}, RecentEvents: []contactEvent{{Kind: "bounces.soft"}, {Kind: "replies.auto", Subject: "private", Attempt: 2}}}
		if strings.Contains(render("subscriber-info", s), "private") {
			t.Fatal("private timeline visible")
		}
		s.Profile = auth.User{Base: auth.Base{ID: 1}, UserRoleID: auth.SuperAdminRoleID, Type: auth.UserTypeUser}
		html = render("subscriber-info", s)
		if !strings.Contains(html, "private") || !strings.Contains(html, `class="stat-value">8<`) || !strings.Contains(html, "/mail/admin/subscribers/replies?") {
			t.Fatal(html)
		}
	}
}

func TestReplyReportPagesBeforeDetailLookups(t *testing.T) {
	before, after, ok := strings.Cut(replyRowsSQL, "LIMIT $4 OFFSET $5")
	if !ok {
		t.Fatal("missing reply pagination")
	}
	for _, join := range []string{"JOIN campaign_deliveries", "JOIN subscribers", "JOIN campaigns"} {
		if strings.Contains(before, join) || !strings.Contains(after, join) {
			t.Errorf("%s must only load the requested page", join)
		}
	}
	for _, scope := range []string{"m.user_id=$1", "r.original_id=a.message_id", "r.mailbox_id=m.id", "a.campaign_id=$2", "a.subscriber_id=$3", "count(*) OVER()", "ORDER BY r.received_at DESC,r.id DESC"} {
		if !strings.Contains(before, scope) {
			t.Errorf("missing before paging: %s", scope)
		}
	}
}

func TestReplyReportScope(t *testing.T) {
	dsn := os.Getenv("LISTMONK_AUDIENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db, err := sqlx.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Beginx()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	tx.MustExec(`SET LOCAL search_path TO pg_temp;
 CREATE TEMP TABLE campaigns(id int,name text,subject text);
 CREATE TEMP TABLE subscribers(id int,email text);
 CREATE TEMP TABLE user_reply_mailboxes(id int,user_id int,email text);
 CREATE TEMP TABLE campaign_deliveries(campaign_id int,subscriber_id int,status text,message_id text,updated_at timestamptz,accepted_at timestamptz);
 CREATE TEMP TABLE reply_attempts(message_id text,mailbox_id int,campaign_id int,subscriber_id int,attempt int,sent_at timestamptz default now());
 CREATE TEMP TABLE campaign_replies(id serial,mailbox_id int,original_id text,kind text,subject text,received_at timestamptz default now());
 CREATE TEMP TABLE campaign_views(id serial,subscriber_id int,campaign_id int,created_at timestamptz default now());
 CREATE TEMP TABLE link_clicks(LIKE campaign_views INCLUDING DEFAULTS);
 CREATE TEMP TABLE bounces(LIKE campaign_views INCLUDING DEFAULTS,type text);
 INSERT INTO campaigns VALUES(1,'A','test'),(2,'B','other');
 INSERT INTO subscribers VALUES(1,'a@test.invalid'),(2,'b@test.invalid'),(3,'c@test.invalid');
 INSERT INTO user_reply_mailboxes VALUES(1,10,'our@test.invalid'),(2,20,'other@test.invalid');
 INSERT INTO campaign_deliveries VALUES(1,1,'accepted','ok',now(),now()),(1,2,'accepted','auto',now(),now()),(1,3,'accepted','foreign',now(),now()),(2,1,'unknown','old',now(),NULL);
 INSERT INTO reply_attempts VALUES('ok',1,1,1,2),('auto',1,1,2,1),('foreign',2,1,3,2),('prior',1,1,3,1),('old',2,2,1,1);
 INSERT INTO campaign_replies(mailbox_id,original_id,kind,subject) VALUES(1,'ok','human','one'),(1,'ok','human','two'),(1,'auto','auto','auto'),(2,'foreign','human','private'),(1,'prior','human','previous'),(2,'old','human','private'),(2,'ok','human','private');
 INSERT INTO campaign_views(subscriber_id,campaign_id) VALUES(1,1),(1,1);
 INSERT INTO link_clicks(subscriber_id,campaign_id) VALUES(1,1);
 INSERT INTO bounces(subscriber_id,campaign_id,type) VALUES(1,1,'soft');`)
	var s replySummary
	if err := tx.Get(&s, replySummarySQL, 10, 1, 0); err != nil || s.Accepted != 2 || s.People != 1 || s.Human != 3 || s.Auto != 1 {
		t.Fatal(s, err)
	}
	var rows []replyRow
	if err := tx.Select(&rows, replyRowsSQL, 10, 1, 1, 1, 1); err != nil || len(rows) != 1 || rows[0].Subject != "one" || rows[0].Attempt != 2 {
		t.Fatal(rows, err)
	}
	var history []contactCampaign
	if err := tx.Select(&history, contactCampaignSQL, 10, 1, 20, 0); err != nil || len(history) != 2 {
		t.Fatal(history, err)
	}
	for _, h := range history {
		if h.CampaignID == 1 && (h.Views != 2 || h.Clicks != 1 || h.Bounces != 1 || h.Replies != 2) || h.CampaignID == 2 && h.Replies != 0 {
			t.Fatal(h)
		}
	}
	var events []contactEvent
	if err := tx.Select(&events, contactEventsSQL, 10, 1); err != nil || len(events) != 7 {
		t.Fatal(events, err)
	}
	for _, e := range events {
		if e.Subject == "private" {
			t.Fatal("foreign reply")
		}
	}
}
