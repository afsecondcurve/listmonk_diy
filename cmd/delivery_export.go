package main

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/labstack/echo/v5"
)

const deliveryExportLimit = 50000

func (a *App) ExportDeliveries(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "private, no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	if !newAdminView(c, "", "", "campaigns.all").CanViewDeliveries() {
		return auth.ErrPermDenied
	}
	l := a.adminLanguage(c).L
	f, err := parseDeliveryFilter(c.QueryParams())
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, l.T(err.Error()))
	}
	loadErr := func(err error) error {
		a.log.Printf("delivery export: %T", err)
		return echo.NewHTTPError(http.StatusInternalServerError, l.T("deliveries.loadError"))
	}
	rows, err := a.queries.DeliveryExport.QueryContext(c.Request().Context(), f.Query, f.Status, f.Messenger, f.SubscriberID, f.Start, f.End, f.Reason, deliveryExportLimit)
	if err != nil {
		return loadErr(err)
	}
	defer rows.Close()
	var w *csv.Writer
	for rows.Next() {
		var count int
		var raw []byte
		if err := rows.Scan(&count, &raw); err != nil {
			return loadErr(err)
		}
		if w == nil {
			w, err = startDeliveryCSV(c.Response(), count, l)
			if err != nil {
				return err
			}
			if count == 0 {
				break
			}
		}
		var r deliveryRow
		if err := json.Unmarshal(raw, &r); err != nil {
			return loadErr(err)
		}
		if err := w.Write(deliveryCSVRecord(r, l)); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return loadErr(err)
	}
	if w == nil {
		return loadErr(io.ErrUnexpectedEOF)
	}
	w.Flush()
	return w.Error()
}

func startDeliveryCSV(out http.ResponseWriter, count int, l *i18n.I18n) (*csv.Writer, error) {
	if count > deliveryExportLimit {
		return nil, echo.NewHTTPError(http.StatusRequestEntityTooLarge, l.T("deliveries.exportTooLarge"))
	}
	out.Header().Set(echo.HeaderContentType, "text/csv; charset=utf-8")
	out.Header().Set(echo.HeaderContentDisposition, "attachment; filename=deliveries.csv")
	if _, err := io.WriteString(out, "\ufeff"); err != nil {
		return nil, err
	}
	w := csv.NewWriter(out)
	return w, w.Write([]string{"campaign_id", "subscriber_id", "campaign_name", "subject", "email", "status", "attempt_count", "messenger", "message_id", "smtp_code", "reason", "created_at", "claimed_at", "accepted_at", "updated_at"})
}

func deliveryCSVRecord(r deliveryRow, l *i18n.I18n) []string {
	datetime := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Local().Format(time.RFC3339Nano)
	}
	var code, reason string
	if r.SMTPCode != 0 {
		code = strconv.Itoa(r.SMTPCode)
	}
	if key := r.ReasonKey(); key != "" {
		reason = l.T(key)
	}
	fields := []string{strconv.Itoa(r.CampaignID), strconv.Itoa(r.SubscriberID), r.CampaignName, r.Subject, r.Email, r.Status,
		strconv.Itoa(r.AttemptCount), r.Messenger, r.MessageID, code, reason, datetime(r.CreatedAt), datetime(r.ClaimedAt), datetime(r.AcceptedAt), datetime(r.UpdatedAt)}
	return protectCSVFields(fields)
}

func protectCSVFields(fields []string) []string {
	// CSV 引号只处理分隔符，表格软件仍可能把去掉前导空白后的内容识别为公式。
	for i, v := range fields {
		trimmed := strings.TrimLeftFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '\ufeff' })
		if strings.IndexAny(v, "\t\r\n") == 0 || strings.IndexAny(trimmed, "=+-@＝＋－＠") == 0 {
			fields[i] = "'" + v
		}
	}
	return fields
}
