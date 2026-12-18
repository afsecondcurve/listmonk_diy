// Package replyimap 只读检查个人收件箱中的未读回复，不请求正文或附件。
package replyimap

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

const (
	pageSize  = 100
	maxHeader = 64 << 10
)

var errSync = errors.New("IMAP sync failed")

// 限制整个会话的入站流量，包括 SEARCH 结果、异常响应及超大字面量。
type limitedConn struct {
	net.Conn
	reader io.Reader
}

func (c *limitedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func TestConnection(ctx context.Context, cfg Config) error {
	_, _, err := run(ctx, cfg, 0, 0, nil)
	return err
}

// Sync 每轮按 UID 升序处理最多 100 封；只有整轮成功才能保存返回的游标。
func Sync(ctx context.Context, cfg Config, afterValidity, afterUID uint32, visit func(Message) error) (validity, lastUID uint32, err error) {
	if visit == nil {
		return 0, 0, errSync
	}
	return run(ctx, cfg, afterValidity, afterUID, visit)
}

func run(ctx context.Context, cfg Config, validity, last uint32, visit func(Message) error) (uint32, uint32, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	conn, err := dial(ctx, cfg)
	if err != nil {
		return 0, 0, safeError(ctx, errConnect)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	c := imapclient.New(&limitedConn{conn, io.LimitReader(conn, 12<<20)}, nil)
	defer c.Close()
	if c.WaitGreeting() != nil || c.State() != imap.ConnStateNotAuthenticated || c.Login(cfg.Username, cfg.Password).Wait() != nil {
		return 0, 0, safeError(ctx, errConnect)
	}
	box, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || box.UIDValidity == 0 {
		return 0, 0, safeError(ctx, errConnect)
	}
	if validity != box.UIDValidity {
		validity, last = box.UIDValidity, 0
	}
	if visit == nil || last == math.MaxUint32 {
		return validity, last, ctx.Err()
	}

	result, err := c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{{{Start: imap.UID(last + 1)}}}, NotFlag: []imap.Flag{imap.FlagSeen}}, nil).Wait()
	if err != nil {
		return 0, 0, safeError(ctx, errSync)
	}
	ranges, ok := result.All.(imap.UIDSet)
	if !ok || ranges.Dynamic() {
		return 0, 0, errSync
	}
	// n:* 在 n 超出最大 UID 时仍可能包含最后一封；不能重读旧 UID，也不展开整箱范围。
	var page []imap.UID
	for _, r := range ranges {
		for n := max(r.Start, imap.UID(last+1)); n != 0 && n <= r.Stop && len(page) < pageSize; n++ {
			page = append(page, n)
		}
		if len(page) == pageSize {
			break
		}
	}
	if len(page) == 0 {
		return validity, last, ctx.Err()
	}
	messages, err := fetch(c, imap.UIDSetNum(page...))
	if err != nil {
		return 0, 0, safeError(ctx, errSync)
	}
	for _, uid := range page {
		if ctx.Err() != nil {
			return 0, 0, ctx.Err()
		}
		if m, ok := messages[uid]; ok {
			m.UID, m.Validity = uint32(uid), validity
			if visit(m) != nil {
				return 0, 0, errSync
			}
		}
		last = uint32(uid)
	}
	return validity, last, ctx.Err()
}

// 服务端文本可能回显登录参数、地址或主题，不能向外传播。
func safeError(ctx context.Context, fallback error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fallback
}

func fetch(c *imapclient.Client, set imap.UIDSet) (map[imap.UID]Message, error) {
	section := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, HeaderFields: strings.Fields(fields), Peek: true}
	cmd := c.Fetch(set, &imap.FetchOptions{BodySection: []*imap.FetchItemBodySection{section}})
	messages := make(map[imap.UID]Message)
	for row := cmd.Next(); row != nil; row = cmd.Next() {
		var uid imap.UID
		var data []byte
		for item := row.Next(); item != nil; item = row.Next() {
			switch v := item.(type) {
			case imapclient.FetchItemDataUID:
				uid = v.UID
			case imapclient.FetchItemDataBodySection:
				if v.Literal == nil || !v.MatchCommand(section) || v.Literal.Size() > maxHeader {
					continue
				}
				var err error
				data, err = io.ReadAll(io.LimitReader(v.Literal, maxHeader+1))
				if err != nil {
					cmd.Close()
					return nil, errSync
				}
			}
		}
		if uid != 0 && set.Contains(uid) && len(data) > 0 && len(data) <= maxHeader {
			if m, ok := parseHeader(data); ok {
				messages[uid] = m
			}
		}
	}
	return messages, cmd.Close()
}
