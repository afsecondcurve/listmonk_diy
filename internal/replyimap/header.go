package replyimap

import (
	"bytes"
	"mime"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-message/charset"
	"golang.org/x/net/http/httpguts"
)

// Message 仅包含归因所需的头信息；ID 保留原始大小写和尖括号。
type Message struct {
	UID, Validity                   uint32
	From, ID, Parent, Subject, Kind string
	References                      []string
	Date                            time.Time
}

const fields = "FROM MESSAGE-ID IN-REPLY-TO REFERENCES SUBJECT DATE AUTO-SUBMITTED PRECEDENCE X-AUTOREPLY X-AUTORESPOND RETURN-PATH CONTENT-TYPE X-FAILED-RECIPIENTS"

// 只接受常见的 dot-atom 标识符，不能从损坏的头中提取局部匹配来归因。
const atom = "[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+"

var messageID = regexp.MustCompile(`^<` + atom + `(?:\.` + atom + `)*@` + atom + `(?:\.` + atom + `)*>$`)

func parseHeader(data []byte) (Message, bool) {
	var m Message
	if bytes.IndexByte(data, 0) >= 0 {
		return m, false
	}
	msg, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		return m, false
	}
	h := textproto.MIMEHeader(msg.Header)
	// net/mail 会把 “From :” 当成不同的键，不能只查规范化后的 From。
	for name, values := range h {
		if !httpguts.ValidHeaderFieldName(name) || len(values) != 1 {
			return m, false
		}
	}
	decoder := &mime.WordDecoder{CharsetReader: charset.Reader}
	parser := mail.AddressParser{WordDecoder: decoder}
	from, err := parser.Parse(h.Get("From"))
	if err != nil || strings.Count(from.Address, "@") != 1 || strings.ContainsAny(from.Address, " \t\r\n<>,;") {
		return m, false
	}
	m.From = strings.ToLower(from.Address)
	m.ID = h.Get("Message-ID")
	if !messageID.MatchString(m.ID) {
		return m, false
	}
	if h.Values("In-Reply-To") != nil {
		m.Parent = h.Get("In-Reply-To")
		if !messageID.MatchString(m.Parent) || m.Parent == m.ID {
			return m, false
		}
	}
	m.References = strings.Fields(h.Get("References"))
	for _, ref := range m.References {
		if !messageID.MatchString(ref) || ref == m.ID {
			return m, false
		}
	}
	if m.Parent == "" && len(m.References) == 0 {
		return m, false
	}
	if date := h.Get("Date"); date != "" {
		m.Date, err = mail.ParseDate(date)
		if err != nil {
			return m, false
		}
	}
	m.Subject, err = decoder.DecodeHeader(h.Get("Subject"))
	if err != nil || !utf8.ValidString(m.Subject) || strings.ContainsAny(m.Subject, "\r\n\x00") {
		return m, false
	}
	m.Kind = classify(h, m.From)
	return m, true
}

func classify(h textproto.MIMEHeader, from string) string {
	local, _, _ := strings.Cut(from, "@")
	media, params, _ := mime.ParseMediaType(h.Get("Content-Type"))
	switch {
	case local == "mailer-daemon" || local == "postmaster" || h.Get("Return-Path") == "<>" || h.Get("X-Failed-Recipients") != "" || media == "message/delivery-status" || strings.EqualFold(params["report-type"], "delivery-status"):
		return "bounce"
	case media == "multipart/report" || h.Get("X-Autoreply") != "" || h.Get("X-Autorespond") != "":
		return "auto"
	}
	if auto := h.Get("Auto-Submitted"); auto != "" && !strings.EqualFold(auto, "no") {
		return "auto"
	}
	switch strings.ToLower(h.Get("Precedence")) {
	case "auto_reply", "bulk", "list", "junk":
		return "auto"
	}
	return "human"
}
