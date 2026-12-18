package replyimap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// 只模拟允许的读操作。任何额外命令（包括 SELECT、STORE、读取正文）均令测试失败。
func serve(t *testing.T, start, end int, deny bool) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LISTMONK_IMAP_TEST_ADDR", ln.Addr().String())
	done := make(chan struct{})
	t.Cleanup(func() { ln.Close(); <-done })
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(conn, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
		logged, examined, searched := false, false, false
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			tag, cmd, _ := strings.Cut(sc.Text(), " ")
			switch {
			case cmd == "CAPABILITY":
				fmt.Fprint(conn, "* CAPABILITY IMAP4rev1\r\n")
			case strings.HasPrefix(cmd, "LOGIN ") && !logged:
				logged = true
				if deny {
					fmt.Fprintf(conn, "%s NO %s %s\r\n", tag, audit.Username, audit.Password)
					continue
				}
			case strings.ReplaceAll(cmd, `"`, ``) == "EXAMINE INBOX" && logged && !examined:
				examined = true
				fmt.Fprintf(conn, "* 120 EXISTS\r\n* OK [UIDVALIDITY 7] valid\r\n* OK [UIDNEXT 121] next\r\n%s OK [READ-ONLY] done\r\n", tag)
				continue
			case cmd == fmt.Sprintf("UID SEARCH UID %d:* UNSEEN", start) && examined && start != 0:
				searched = true
				fmt.Fprint(conn, "* SEARCH")
				for i := 120; i >= 1; i-- {
					fmt.Fprintf(conn, " %d", i)
				}
				fmt.Fprint(conn, "\r\n")
			case strings.HasPrefix(cmd, fmt.Sprintf("UID FETCH %d:%d (UID BODY.PEEK[HEADER.FIELDS (", start, end)) && searched && strings.HasSuffix(cmd, ")])"):
				section := strings.Replace(strings.TrimSuffix(cmd[strings.Index(cmd, "BODY"):], ")"), ".PEEK", "", 1)
				for i := end; i >= start; i-- {
					data := reply + "\r\n"
					if i == end {
						data = "From: unknown\r\n\r\n"
					}
					fmt.Fprintf(conn, "* %d FETCH (UID %d %s {%d}\r\n%s)\r\n", i, i, section, len(data), data)
				}
			case cmd == "LOGOUT":
				fmt.Fprint(conn, "* BYE bye\r\n")
			default:
				t.Errorf("unexpected command %q", cmd)
				return
			}
			fmt.Fprintf(conn, "%s OK done\r\n", tag)
		}
	}()
}

func TestReadOnlySync(t *testing.T) {
	for _, tc := range []struct{ validity, after, start, end int }{{6, 119, 1, 100}, {7, 100, 101, 120}, {7, 120, 121, 120}} {
		t.Run(fmt.Sprint(tc.start), func(t *testing.T) {
			serve(t, tc.start, tc.end, false)
			next := tc.start
			v, last, err := Sync(t.Context(), audit, uint32(tc.validity), uint32(tc.after), func(m Message) error {
				if m.UID != uint32(next) || m.Validity != 7 {
					t.Errorf("unexpected UID %d/%d", m.Validity, m.UID)
				}
				next++
				return nil
			})
			if err != nil || v != 7 || last != uint32(tc.end) || next != max(tc.start, tc.end) {
				t.Fatalf("cursor %d/%d next %d err %v", v, last, next, err)
			}
		})
	}
}

func TestConnectionPrivacy(t *testing.T) {
	serve(t, 0, 0, true)
	if err := TestConnection(t.Context(), audit); err == nil || strings.Contains(err.Error(), audit.Username) || strings.Contains(err.Error(), audit.Password) {
		t.Fatal("unsafe login result")
	}
}
func TestProbeNoFetch(t *testing.T) {
	serve(t, 0, 0, false)
	if err := TestConnection(t.Context(), audit); err != nil {
		t.Fatal(err)
	}
}
func TestCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := TestConnection(ctx, audit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
