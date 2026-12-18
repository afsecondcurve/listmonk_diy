package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/knadh/goyesql/v2"
	"github.com/knadh/listmonk/internal/manager"
	"github.com/knadh/listmonk/internal/messenger/email"
	"github.com/knadh/listmonk/models"
	"gopkg.in/volatiletech/null.v6"
)

// 使用一次性回环 SMTP 捕获器，验证最终 MIME 头而非仅比较保存的 JSON。
func TestCampaignReplySMTP(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	result := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			result <- err
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		p := textproto.NewConn(conn)
		p.PrintfLine("220 local test")
		for {
			line, err := p.ReadLine()
			if err != nil {
				result <- err
				return
			}
			switch {
			case strings.HasPrefix(line, "RCPT TO:") && line != "RCPT TO:<fixture@audit.invalid>":
				result <- fmt.Errorf("unexpected recipient")
				return
			case line == "DATA":
				p.PrintfLine("354 continue")
				body, err := p.ReadDotBytes()
				if err != nil {
					result <- err
					return
				}
				msg, err := mail.ReadMessage(strings.NewReader(string(body)))
				if err != nil {
					result <- err
					return
				}
				if len(msg.Header["Reply-To"]) != 1 || msg.Header.Get("Reply-To") != "team@audit.invalid" || msg.Header.Get("Message-ID") == "" {
					result <- fmt.Errorf("incorrect SMTP reply or message headers")
					return
				}
				p.PrintfLine("250 accepted")
				result <- nil
				return
			default:
				p.PrintfLine("250 ok")
			}
		}
	}()
	server := email.Server{TLSType: "none", EmailHeaders: map[string]string{"Reply-To": "fallback@audit.invalid"}}
	server.Host = "127.0.0.1"
	server.Port = ln.Addr().(*net.TCPAddr).Port
	server.MaxConns = 1
	server.IdleTimeout = 2 * time.Second
	server.PoolWaitTimeout = 2 * time.Second
	m, err := email.New("email", server)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var req campReq
	if err := req.selectCampaignReply(nil, []replyMailbox{{ID: 2, Email: "team@audit.invalid"}}, 2); err != nil {
		t.Fatal(err)
	}
	headers := textproto.MIMEHeader{}
	for _, g := range req.Headers {
		for k, v := range g {
			headers.Add(k, v)
		}
	}
	if err = m.Push(models.Message{From: "sender@audit.invalid", To: []string{"fixture@audit.invalid"}, Subject: "Reply routing", Body: []byte("fixture"), Headers: headers}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestCampaignReplyPersistence(t *testing.T) {
	queries, err := goyesql.ParseFile("../queries/campaigns.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"create-campaign", "update-campaign"} {
		if !strings.Contains(queries[name].Query, "reply_mailbox_id") {
			t.Errorf("%s drops selected mailbox", name)
		}
	}
}

func TestCampaignReplySelection(t *testing.T) {
	boxes := []replyMailbox{{ID: 7, Email: "sales@audit.invalid", IsDefault: true}, {ID: 8, Email: "team@audit.invalid"}}
	old := models.Campaign{Headers: models.Headers{{"RePlY-To": "old@audit.invalid", "X-Original": "one"}}, BoundReplyMailboxID: null.IntFrom(11)}
	for _, tc := range []struct {
		id    int
		want  string
		allow bool
	}{{7, "sales@audit.invalid", true}, {8, "team@audit.invalid", true}, {0, "", true}, {-1, "old@audit.invalid", true}, {-2, "sales@audit.invalid", true}, {999, "", false}, {-3, "", false}} {
		req := campReq{Campaign: old}
		req.Headers = models.Headers{{"reply-to": "wrong@audit.invalid", "X-Other": "ok"}, {"Reply-To": "other@audit.invalid"}}
		err := req.selectCampaignReply(&old, boxes, tc.id)
		if (err == nil) != tc.allow {
			t.Errorf("choice %d: %v", tc.id, err)
			continue
		}
		if err != nil {
			continue
		}
		addr, custom := savedReply(req.Headers)
		if addr != tc.want || custom || req.Headers[0]["X-Other"] != "ok" || old.Headers[0]["RePlY-To"] != "old@audit.invalid" {
			t.Errorf("choice %d: %v", tc.id, req.Headers)
		}
	}
	req := campReq{Campaign: old}
	err := req.selectCampaignReply(nil, nil, -2)
	if err != nil || len(req.Headers) != 1 || len(req.Headers[0]) != 1 || req.Headers[0]["X-Original"] != "one" || req.BoundReplyMailboxID.Valid {
		t.Fatalf("clone: %v %v", req.Headers, err)
	}
	if addr, custom := savedReply(models.Headers{{"Reply-To": "{{ .Subscriber.Email }}"}}); !custom || addr != "" {
		t.Fatal("legacy template not recognized")
	}
}

func TestCampaignReplySelectedBinding(t *testing.T) {
	old := models.Campaign{Headers: models.Headers{{"Reply-To": "old@audit.invalid"}}, BoundReplyMailboxID: null.IntFrom(11)}
	boxes := []replyMailbox{{ID: 7, Email: "old@audit.invalid", IsDefault: true}, {ID: 9, Email: "other@audit.invalid"}}
	for _, tc := range []struct{ choice, want int }{{-1, 11}, {-2, 7}, {0, 0}, {9, 9}} {
		req := campReq{Campaign: old}
		if err := req.selectCampaignReply(&old, boxes, tc.choice); err != nil {
			t.Fatal(err)
		}
		if req.BoundReplyMailboxID != null.NewInt(tc.want, tc.want > 0) {
			t.Errorf("choice %d: %v", tc.choice, req.BoundReplyMailboxID)
		}
	}
}

type replySMTP struct{ manager.Messenger }

func (replySMTP) Name() string  { return "email" }
func (replySMTP) SMTPDelivery() {}

func TestCampaignReplyBindingPrivate(t *testing.T) {
	a := App{manager: manager.New(manager.Config{}, nil, nil, nil, nil)}
	if err := a.manager.AddMessenger(replySMTP{}); err != nil {
		t.Fatal(err)
	}
	old := models.Campaign{Messenger: "email", Headers: models.Headers{{"Reply-To": "first@audit.invalid"}}, BoundReplyMailboxID: null.IntFrom(7)}
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"BoundReplyMailboxID":55,"bound_reply_mailbox_id":55}`, 7},
		{`{"headers":[{"X-New":"yes"},{"Reply-To":"first@audit.invalid"}]}`, 7},
		{`{"headers":[{"Reply-To":"other@audit.invalid"}]}`, 0},
		{`{"headers":[{"Reply-To":"first@audit.invalid"},{"reply-to":"first@audit.invalid"}]}`, 0},
		{`{"headers":null}`, 0},
		{`{"messenger":"webhook"}`, 0},
	} {
		req := campReq{Campaign: old}
		if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
			t.Fatal(err)
		}
		if req.BoundReplyMailboxID != old.BoundReplyMailboxID {
			t.Fatal("client overwrote internal mailbox binding")
		}
		if err := a.resolveCampaignReply(nil, &req, &old); err != nil {
			t.Fatal(err)
		}
		if req.BoundReplyMailboxID != null.NewInt(tc.want, tc.want > 0) {
			t.Errorf("%s: binding %v", tc.body, req.BoundReplyMailboxID)
		}
	}
}

func TestCampaignReplyBind(t *testing.T) {
	old := models.Campaign{Headers: models.Headers{{"Reply-To": "first@audit.invalid", "X-Old": "gone"}}}
	for _, body := range []string{`{"headers":[{"X-New":"yes"}],"reply_mailbox_id":0}`, `{"headers":[]}`, `{"headers":null}`, `{"name":"new"}`} {
		req := campReq{Campaign: old}
		if err := json.Unmarshal([]byte(body), &req); err != nil {
			t.Fatal(err)
		}
		if req.Name == "new" {
			if len(req.Headers) != 1 {
				t.Fatal("omitted headers lost")
			}
		} else if len(req.Headers) > 0 && len(req.Headers[0]) != 1 {
			t.Fatal("old header resurrected")
		}
		if len(old.Headers[0]) != 2 {
			t.Fatal("snapshot changed")
		}
	}
}
