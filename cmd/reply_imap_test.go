package main

import (
	"bytes"
	"encoding/base64"
	"net/http/httptest"
	"testing"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/labstack/echo/v5"
)

func TestReplyIMAPSecret(t *testing.T) {
	t.Setenv("LISTMONK_IMAP_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	box := imapAccount{MailboxID: 2, UserID: 3, Host: "imap.example.test", Email: "team@example.test"}
	secret, err := box.seal("test-pass")
	if err != nil || bytes.Contains(secret, []byte("test-pass")) {
		t.Fatal("encryption")
	}
	box.Secret = secret
	if s, err := box.open(); err != nil || s != "test-pass" {
		t.Fatal("roundtrip")
	}
	for _, field := range []string{"host", "user", "box", "email", "tamper"} {
		other := box
		switch field {
		case "host":
			other.Host = "other.example.test"
		case "user":
			other.UserID++
		case "box":
			other.MailboxID++
		case "email":
			other.Email = "other@example.test"
		case "tamper":
			other.Secret = bytes.Clone(secret)
			other.Secret[0] ^= 1
		}
		if _, err := other.open(); err == nil {
			t.Fatal(field)
		}
	}
	t.Setenv("LISTMONK_IMAP_KEY", "")
	if _, err := box.open(); err == nil {
		t.Fatal("missing key")
	}
}

func TestReplyIMAPHosts(t *testing.T) {
	t.Setenv("LISTMONK_IMAP_HOSTS", "imap.example.test, imap.other.test")
	for _, s := range []string{"", "imap.example.test.bad", "imap.example.test:993", "127.0.0.1", "imap.example.test\r\n", "imap@imap.example.test"} {
		if allowedIMAPHost(s) {
			t.Error(s)
		}
	}
	if !allowedIMAPHost("imap.example.test") {
		t.Fatal("allowlist")
	}
}

func TestReplyIMAPAccess(t *testing.T) {
	for _, u := range []auth.User{{Type: auth.UserTypeAPI, UserRoleID: 1, Base: auth.Base{ID: 1}}, {Type: auth.UserTypeUser, Base: auth.Base{ID: 2}}} {
		c := echo.New().NewContext(httptest.NewRequest("POST", "https://local.invalid/admin/user/reply-imap", nil), httptest.NewRecorder())
		c.Set(auth.UserHTTPCtxKey, u)
		a := &App{}
		if echo.StatusCode(a.GetReplyIMAP(c)) != 403 || echo.StatusCode(a.ChangeReplyIMAP(c)) != 403 {
			t.Fatal("unexpected access")
		}
	}
}
