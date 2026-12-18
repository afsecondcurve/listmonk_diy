package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/replyimap"
	"github.com/labstack/echo/v5"
)

// 独立密钥不放数据库，凭据密文绑定账号、收件地址与服务器，禁止改域名后沿用。
type imapAccount struct {
	MailboxID   int        `db:"mailbox_id" json:"mailbox_id"`
	UserID      int        `db:"user_id" json:"-"`
	Email       string     `json:"-"`
	Host        string     `json:"host"`
	Secret      []byte     `json:"-"`
	Enabled     bool       `json:"enabled"`
	LastSync    *time.Time `db:"last_sync" json:"last_sync"`
	LastError   string     `db:"last_error" json:"last_error"`
	UIDValidity uint32     `db:"uidvalidity" json:"-"`
	LastUID     uint32     `db:"last_uid" json:"-"`
	Revision    int64      `json:"-"`
}

var errIMAPConfig = errors.New("invalid IMAP configuration")

func imapCipher() (cipher.AEAD, error) {
	key, err := base64.StdEncoding.DecodeString(os.Getenv("LISTMONK_IMAP_KEY"))
	if err != nil || len(key) != 32 {
		return nil, errIMAPConfig
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func (b imapAccount) aad() []byte {
	return []byte(fmt.Sprintf("reply:v1:%d:%d:%s:%s", b.UserID, b.MailboxID, b.Email, b.Host))
}
func (b imapAccount) seal(s string) ([]byte, error) {
	a, err := imapCipher()
	if err != nil {
		return nil, err
	}
	return a.Seal(nil, nil, []byte(s), b.aad()), nil
}
func (b imapAccount) open() (string, error) {
	a, err := imapCipher()
	if err != nil {
		return "", err
	}
	p, err := a.Open(nil, nil, b.Secret, b.aad())
	return string(p), err
}
func allowedIMAPHost(host string) bool {
	if !validReplyMailboxEmail("a@"+host) || net.ParseIP(host) != nil {
		return false
	}
	for _, entry := range strings.Split(os.Getenv("LISTMONK_IMAP_HOSTS"), ",") {
		if strings.EqualFold(strings.TrimSpace(entry), host) {
			return true
		}
	}
	return false
}

func (a *App) GetReplyIMAP(c *echo.Context) error {
	v := newAdminView(c, "", "", "")
	if !v.CanViewReplies() {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	rows := []imapAccount{}
	err := a.db.SelectContext(c.Request().Context(), &rows, `SELECT s.mailbox_id,s.host,s.enabled,s.last_sync,s.last_error FROM reply_imap_settings s JOIN user_reply_mailboxes m ON m.id=s.mailbox_id WHERE m.user_id=$1 ORDER BY m.id`, v.Profile.ID)
	if err != nil {
		return echo.NewHTTPError(500, a.adminLanguage(c).L.T("replyIMAP.loadFailed"))
	}
	return c.JSON(200, okResp{rows})
}

// 连接期间不持有数据库连接。同一邮箱在本进程内串行，同步写入再按配置版本和 UID 去重。
var imapBusy sync.Map
var imapSlots = make(chan struct{}, 4)

func reserveIMAP(id int) (func(), bool) {
	if _, exists := imapBusy.LoadOrStore(id, true); exists {
		return nil, false
	}
	select {
	case imapSlots <- struct{}{}:
		return func() { <-imapSlots; imapBusy.Delete(id) }, true
	default:
		imapBusy.Delete(id)
		return nil, false
	}
}

const selectIMAP = `SELECT m.user_id,m.id mailbox_id,m.email,coalesce(s.host,'') host,s.secret,coalesce(s.enabled,false) enabled,coalesce(s.revision,0) revision,coalesce(s.uidvalidity,0) uidvalidity,coalesce(s.last_uid,0) last_uid
 FROM user_reply_mailboxes m LEFT JOIN reply_imap_settings s ON s.mailbox_id=m.id WHERE m.user_id=$1 AND m.id=$2`

func (a *App) ChangeReplyIMAP(c *echo.Context) error {
	v := newAdminView(c, "", "", "")
	r := c.Request()
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !v.CanViewReplies() || media != "application/json" || r.Header.Get("X-Reply-IMAP") != "1" || http.NewCrossOriginProtection().Check(r) != nil {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "private, no-store")
	l := a.adminLanguage(c).L
	fail := func(code int, key string) error {
		return c.JSON(code, map[string]string{"message": l.T("replyIMAP." + key)})
	}
	success := func(key string) error {
		return c.JSON(200, okResp{map[string]string{"message": l.T("replyIMAP." + key)}})
	}
	var req struct {
		MailboxID              int `json:"mailbox_id"`
		Action, Host, Password string
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || req.MailboxID <= 0 || req.MailboxID > 2147483647 || len(req.Password) > 1024 || strings.ContainsAny(req.Password, "\r\n\x00") {
		return fail(400, "required")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	release, ok := reserveIMAP(req.MailboxID)
	if !ok {
		return fail(409, "busy")
	}
	defer release()
	var box imapAccount
	if err := a.db.GetContext(ctx, &box, selectIMAP, v.Profile.ID, req.MailboxID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return auth.ErrPermDenied
		}
		return fail(500, "error")
	}
	switch req.Action {
	case "disable", "clear":
		query := `UPDATE reply_imap_settings SET enabled=false,revision=nextval('reply_imap_revisions') WHERE mailbox_id=$1 AND revision=$2`
		if req.Action == "clear" {
			query = `DELETE FROM reply_imap_settings WHERE mailbox_id=$1 AND revision=$2`
		}
		result, err := a.db.ExecContext(ctx, query, box.MailboxID, box.Revision)
		if err != nil {
			return fail(500, "error")
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return fail(409, "error")
		}
		return success("updated")
	case "sync":
		if !box.Enabled {
			return fail(400, "required")
		}
		if err := a.syncReplyIMAP(ctx, box); err != nil {
			return fail(502, "failed")
		}
		return success("synced")
	case "test", "save":
	default:
		return fail(400, "error")
	}
	req.Host = strings.ToLower(strings.TrimSpace(req.Host))
	if !allowedIMAPHost(req.Host) {
		return fail(400, "blocked")
	}
	if _, err := imapCipher(); err != nil {
		return fail(503, "missingKey")
	}
	if req.Password == "" {
		if req.Host != box.Host || len(box.Secret) == 0 {
			return fail(400, "required")
		}
		var err error
		req.Password, err = box.open()
		if err != nil {
			return fail(400, "required")
		}
	}
	box.Host = req.Host
	if err := replyimap.TestConnection(ctx, replyimap.Config{Host: box.Host, Username: box.Email, Password: req.Password}); err != nil {
		return fail(502, "connection")
	}
	if req.Action == "test" {
		return success("connected")
	}
	secret, err := box.seal(req.Password)
	if err != nil {
		return fail(500, "error")
	}
	// 先锁定邮箱行，再比较版本，防止慢连接测试覆盖另一实例的解绑或新凭据。
	tx, err := a.db.BeginTxx(ctx, nil)
	if err != nil {
		return fail(500, "error")
	}
	defer tx.Rollback()
	var id int
	if err = tx.GetContext(ctx, &id, `SELECT id FROM user_reply_mailboxes WHERE id=$1 AND user_id=$2 AND email=$3 FOR UPDATE`, box.MailboxID, box.UserID, box.Email); err != nil {
		return fail(409, "error")
	}
	var rev int64
	if err = tx.GetContext(ctx, &rev, `SELECT coalesce((SELECT revision FROM reply_imap_settings WHERE mailbox_id=$1),0)`, id); err != nil || rev != box.Revision {
		return fail(409, "error")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO reply_imap_settings AS s(mailbox_id,host,secret,enabled) VALUES($1,$2,$3,true)
 ON CONFLICT(mailbox_id) DO UPDATE SET host=excluded.host,secret=excluded.secret,enabled=true,revision=excluded.revision,last_error='',next_sync=now()+interval '5 minutes',
 uidvalidity=CASE WHEN s.host=excluded.host THEN s.uidvalidity ELSE 0 END,last_uid=CASE WHEN s.host=excluded.host THEN s.last_uid ELSE 0 END,last_sync=CASE WHEN s.host=excluded.host THEN s.last_sync END`, id, box.Host, secret)
	if err != nil || tx.Commit() != nil {
		return fail(500, "error")
	}
	return success("updated")
}

func (a *App) syncReplyIMAP(ctx context.Context, box imapAccount) error {
	if !box.Enabled {
		return errIMAPConfig
	}
	pass, err := box.open()
	if !allowedIMAPHost(box.Host) {
		err = errIMAPConfig
	}
	var validity, uid uint32
	if err == nil {
		validity, uid, err = replyimap.Sync(ctx, replyimap.Config{Host: box.Host, Username: box.Email, Password: pass}, box.UIDValidity, box.LastUID, func(m replyimap.Message) error {
			_, e := a.recordIMAPReply(ctx, box.MailboxID, box.Revision, m)
			return e
		})
	}
	// 不保存底层异常、授权码或任意邮件头；失败不前移游标，下一轮安全重试。
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err != nil || validity == 0 {
		if _, e := a.db.ExecContext(finish, `UPDATE reply_imap_settings SET last_error='sync_failed',next_sync=now()+interval '5 minutes' WHERE mailbox_id=$1 AND revision=$2 AND enabled`, box.MailboxID, box.Revision); e != nil {
			return e
		}
		return errIMAPConfig
	}
	res, err := a.db.ExecContext(finish, `UPDATE reply_imap_settings SET last_sync=now(),last_error='',uidvalidity=$3,last_uid=$4,next_sync=now()+interval '5 minutes' WHERE mailbox_id=$1 AND revision=$2 AND enabled AND uidvalidity=$5 AND last_uid=$6`, box.MailboxID, box.Revision, validity, uid, box.UIDValidity, box.LastUID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errIMAPConfig
	}
	return nil
}

// 只同步可查看本人回复的启用账号。管理员禁用账号或撤销权限后，后台停止读取。
func (a *App) runReplyIMAP(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		var due []struct {
			UserID int `db:"user_id"`
			ID     int
		}
		err := a.db.SelectContext(ctx, &due, `SELECT m.user_id,m.id FROM reply_imap_settings s JOIN user_reply_mailboxes m ON m.id=s.mailbox_id JOIN users u ON u.id=m.user_id JOIN roles r ON r.id=u.user_role_id
 WHERE s.enabled AND s.next_sync<=now() AND u.status='enabled' AND u.type='user' AND (u.user_role_id=$1 OR r.permissions @> $2::text[]) ORDER BY s.next_sync,m.id LIMIT 16`, auth.SuperAdminRoleID, "{subscribers:get_all,lists:get_all,bounces:get,campaigns:get_all,campaigns:get_analytics}")
		if err != nil && ctx.Err() == nil {
			a.log.Printf("reply mailbox schedule: %T", err)
		}
		for _, row := range due {
			if ctx.Err() != nil {
				return
			}
			release, ok := reserveIMAP(row.ID)
			if !ok {
				continue
			}
			var box imapAccount
			if err := a.db.GetContext(ctx, &box, selectIMAP+` AND s.enabled AND s.next_sync<=now()`, row.UserID, row.ID); err == nil {
				timeout, cancel := context.WithTimeout(ctx, 40*time.Second)
				err = a.syncReplyIMAP(timeout, box)
				cancel()
				if err != nil && ctx.Err() == nil {
					a.log.Printf("reply sync failed for mailbox %d", row.ID)
				}
			}
			release()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
