package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"strings"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/labstack/echo/v5"
)

type replyMailbox struct {
	ID        int    `db:"id" json:"id"`
	Email     string `db:"email" json:"email"`
	IsDefault bool   `db:"is_default" json:"is_default"`
}

type replyMailboxChange struct {
	Action string `json:"action"`
	ID     int    `json:"id"`
	Email  string `json:"email"`
}

var errReplyMailboxDuplicate = errors.New("duplicate reply mailbox")

// 仅允许可直接写入 Reply-To 的单一纯地址，拒绝显示名、模板、控制字符和域字面量。
func validReplyMailboxEmail(email string) bool {
	if len(email) > 254 || strings.ContainsAny(email, `{}"`) {
		return false
	}
	for _, r := range email {
		if r < '!' || r > '~' {
			return false
		}
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" {
		return false
	}
	local, domain, _ := strings.Cut(email, "@")
	if len(local) > 64 || !strings.Contains(domain, ".") {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func readReplyMailboxes(ctx context.Context, db sqlx.QueryerContext, userID int) ([]replyMailbox, error) {
	rows := []replyMailbox{}
	err := sqlx.SelectContext(ctx, db, &rows, `SELECT id, email, is_default FROM user_reply_mailboxes
		WHERE user_id=$1 ORDER BY is_default DESC, id`, userID)
	return rows, err
}

func (a *App) replyMailboxes(ctx context.Context, userID int) ([]replyMailbox, error) {
	return readReplyMailboxes(ctx, a.db, userID)
}

func (a *App) GetReplyMailboxes(c *echo.Context) error {
	u := auth.GetUser(c)
	if u.ID <= 0 || u.Type != auth.UserTypeUser {
		return auth.ErrPermDenied
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	rows, err := a.replyMailboxes(c.Request().Context(), u.ID)
	if err != nil {
		return echo.NewHTTPError(500, a.adminLanguage(c).L.T("replyMailboxes.error"))
	}
	return c.JSON(200, okResp{rows})
}

func (a *App) ChangeReplyMailbox(c *echo.Context) error {
	u := auth.GetUser(c)
	r := c.Request()
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if u.ID <= 0 || u.Type != auth.UserTypeUser || media != "application/json" || r.Header.Get("X-Reply-Mailbox") != "1" || http.NewCrossOriginProtection().Check(r) != nil {
		return auth.ErrPermDenied
	}
	l := a.adminLanguage(c).L
	invalid := echo.NewHTTPError(400, l.T("globals.messages.invalidEmail"))
	failure := echo.NewHTTPError(500, l.T("replyMailboxes.error"))
	var req replyMailboxChange
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		return invalid
	}
	switch req.Action {
	case "add":
		if req.ID != 0 || !validReplyMailboxEmail(req.Email) {
			return invalid
		}
		req.Email = strings.ToLower(req.Email)
	case "default", "delete":
		if req.Email != "" || req.ID <= 0 || req.ID > 2147483647 {
			return invalid
		}
	default:
		return invalid
	}
	ctx := r.Context()
	tx, err := a.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return failure
	}
	defer tx.Rollback()
	if err := changeReplyMailbox(ctx, tx, u.ID, req); err != nil {
		switch {
		case errors.Is(err, errReplyMailboxDuplicate):
			return echo.NewHTTPError(409, l.T("replyMailboxes.duplicate"))
		case errors.Is(err, sql.ErrNoRows):
			return echo.NewHTTPError(404, l.T("replyMailboxes.error"))
		}
		return failure
	}
	rows, err := readReplyMailboxes(ctx, tx, u.ID)
	if err != nil || tx.Commit() != nil {
		return failure
	}
	return c.JSON(200, okResp{rows})
}

func changeReplyMailbox(ctx context.Context, tx *sqlx.Tx, userID int, req replyMailboxChange) error {
	// 锁账号而非邮箱行，即使首次添加时集合为空，同一账号的写入仍会串行执行。
	var owner int
	if err := tx.GetContext(ctx, &owner, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID); err != nil {
		return err
	}
	switch req.Action {
	case "add":
		var id int
		err := tx.GetContext(ctx, &id, `INSERT INTO user_reply_mailboxes (user_id, email, is_default)
			VALUES ($1, $2, NOT EXISTS (SELECT FROM user_reply_mailboxes WHERE user_id=$1))
			ON CONFLICT (user_id, email) DO NOTHING RETURNING id`, userID, req.Email)
		if errors.Is(err, sql.ErrNoRows) {
			return errReplyMailboxDuplicate
		}
		return err
	case "default":
		// 部分唯一索引即时生效，确认地址属于本人后先清旧默认，再设新默认。
		var current bool
		if err := tx.GetContext(ctx, &current, `SELECT is_default FROM user_reply_mailboxes WHERE user_id=$1 AND id=$2`, userID, req.ID); err != nil || current {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE user_reply_mailboxes SET is_default=false WHERE user_id=$1 AND is_default`, userID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE user_reply_mailboxes SET is_default=true WHERE user_id=$1 AND id=$2`, userID, req.ID)
		return err
	case "delete":
		var wasDefault bool
		if err := tx.GetContext(ctx, &wasDefault, `DELETE FROM user_reply_mailboxes WHERE user_id=$1 AND id=$2 RETURNING is_default`, userID, req.ID); err != nil || !wasDefault {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE user_reply_mailboxes SET is_default=true
			WHERE user_id=$1 AND id=(SELECT MIN(id) FROM user_reply_mailboxes WHERE user_id=$1)`, userID)
		return err
	}
	return errors.New("invalid reply mailbox action")
}
