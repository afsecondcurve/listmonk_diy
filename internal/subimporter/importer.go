// Package subimporter implements a bulk ZIP/CSV importer of subscribers.
// It implements a simple queue for buffering imports and committing records
// to DB along with ZIP and CSV handling utilities. It is meant to be used as
// a singleton as each Importer instance is stateful, where it keeps track of
// an import in progress. Only one import should happen on a single importer
// instance at a time.
package subimporter

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/gofrs/uuid/v5"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/internal/utils"
	"github.com/knadh/listmonk/models"
	"github.com/lib/pq"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

const (
	// commitBatchSize is the number of inserts to commit in a single SQL transaction.
	commitBatchSize = 10000

	// Max record size for one record (for memory safety).
	maxRecordBytes = 100 * 1024

	// Max disk usage per ZIP import (for memory safety).
	maxExtractedBytes = 1 << 30
)

// Various import statuses.
const (
	StatusNone      = "none"
	StatusImporting = "importing"
	StatusStopping  = "stopping"
	StatusStopped   = "stopped"
	StatusFinished  = "finished"
	StatusFailed    = "failed"

	ModeSubscribe = "subscribe"
	ModeBlocklist = "blocklist"
)

// rowReader is a simple abstraction that limites bytes read per row in CSV parsing
// to avoid excessive memory usage from very large CSV records.
type rowReader struct {
	io.Reader
	offset int64
	read   int64
}

// Importer represents the bulk CSV subscriber import system.
type Importer struct {
	opt  Options
	db   *sql.DB
	i18n *i18n.I18n

	domainBlocklist       map[string]struct{}
	hasBlocklistWildcards bool
	hasBlocklist          bool

	domainAllowlist       map[string]struct{}
	hasAllowlistWildcards bool
	hasAllowlist          bool

	stop   chan bool
	status Status
	sync.RWMutex
}

// Options represents import options.
type Options struct {
	UpsertStmt         *sql.Stmt
	BlocklistStmt      *sql.Stmt
	UpdateListDateStmt *sql.Stmt
	PostCB             func(subject string, data any) error

	DomainBlocklist []string
	DomainAllowlist []string
}

// Session represents a single import session.
type Session struct {
	im        *Importer
	subQueue  chan SubReq
	log       *log.Logger
	failed    atomic.Bool
	historyID int64
	// 仅由 CSV 读取协程写入；消费端等队列关闭后再读，不使用进度条的物理行数。
	rows, invalid int
	stopped       bool

	opt SessionOpt
}

// SessionOpt represents the options for an importer session.
type SessionOpt struct {
	Filename           string `json:"filename"`
	Mode               string `json:"mode"`
	SubStatus          string `json:"subscription_status"`
	Overwrite          bool   `json:"overwrite"`
	OverwriteUserInfo  bool   `json:"overwrite_userinfo"`
	OverwriteSubStatus bool   `json:"overwrite_subscription_status"`
	Delim              string `json:"delim"`
	ListIDs            []int  `json:"lists"`
	PermittedListIDs   []int  `json:"-"`

	// ID of the user who started the import.
	UserID        int    `json:"-"`
	HistoryFormat string `json:"-"`
}

// Status represents statistics from an ongoing import session.
type Status struct {
	Name     string `json:"name"`
	Total    int    `json:"total"`
	Imported int    `json:"imported"`
	Status   string `json:"status"`
	UserID   int    `json:"-"`
	logBuf   *sessionLog
}

// 日志由读取和入库协程产生，轮询时返回快照，避免与后续追加并发读写。
type sessionLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *sessionLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// SubReq is a wrapper over the Subscriber model.
type SubReq struct {
	models.Subscriber
	Lists          []int    `json:"lists"`
	ListUUIDs      []string `json:"list_uuids"`
	PreconfirmSubs bool     `json:"preconfirm_subscriptions"`
}

type importStatusTpl struct {
	Name     string
	Status   string
	Imported int
	Total    int
}

var (
	// ErrIsImporting is thrown when an import request is made while an
	// import is already running.
	ErrIsImporting    = errors.New("import is already running")
	errRecordTooLarge = errors.New("CSV record exceeds 100 KiB")
	errZIPTooLarge    = errors.New("ZIP expanded data exceeds 1 GiB")

	csvHeaders = map[string]bool{
		"email":      true,
		"name":       true,
		"attributes": true}

	regexCleanStr = regexp.MustCompile("[[:^ascii:]]")
)

// New returns a new instance of Importer.
func New(opt Options, db *sql.DB, i *i18n.I18n) *Importer {
	im := Importer{
		opt:             opt,
		db:              db,
		i18n:            i,
		domainBlocklist: make(map[string]struct{}, len(opt.DomainBlocklist)),
		domainAllowlist: make(map[string]struct{}, len(opt.DomainAllowlist)),
		status:          Status{Status: StatusNone},
		stop:            make(chan bool, 1),
	}

	// Domain blocklist.
	mp, hasWildcards := makeDomainMap(opt.DomainBlocklist)
	im.domainBlocklist = mp
	im.hasBlocklistWildcards = hasWildcards
	im.hasBlocklist = len(mp) > 0

	// Domain allowlist.
	mp, hasWildcards = makeDomainMap(opt.DomainAllowlist)
	im.domainAllowlist = mp
	im.hasAllowlistWildcards = hasWildcards
	im.hasAllowlist = len(mp) > 0

	return &im
}

// NewSession returns an new instance of Session. It takes the name
// of the uploaded file, but doesn't do anything with it but retains it for stats.
func (im *Importer) NewSession(opt SessionOpt) (*Session, error) {
	im.Lock()
	defer im.Unlock()

	if im.status.Status == StatusImporting || im.status.Status == StatusStopping {
		return nil, ErrIsImporting
	}

	var historyID int64
	if opt.HistoryFormat != "" {
		if err := im.db.QueryRow(`INSERT INTO subscriber_imports (user_id,filename,format,status)
			VALUES ($1,$2,$3,$4) RETURNING id`, opt.UserID, opt.Filename, opt.HistoryFormat, StatusImporting).Scan(&historyID); err != nil {
			return nil, err
		}
	}

	// For API backwards compatibility, if the old 'overwrite'
	// field is set, set both overwrite fields to true.
	if opt.Overwrite {
		opt.OverwriteUserInfo = true
		opt.OverwriteSubStatus = true
	}

	// Discard stop request that came after the previous CSV was loaded.
	select {
	case <-im.stop:
	default:
	}

	im.status = Status{Status: StatusImporting,
		Name:   opt.Filename,
		UserID: opt.UserID,
		logBuf: &sessionLog{}}

	s := &Session{
		im:        im,
		historyID: historyID,
		log:       log.New(im.status.logBuf, "", log.Ldate|log.Ltime|log.Lmicroseconds|log.Lshortfile),
		subQueue:  make(chan SubReq, commitBatchSize),
		opt:       opt,
	}

	s.log.Print("processing import")
	return s, nil
}

// GetStats returns the global Stats of the importer.
func (im *Importer) GetStats() Status {
	im.RLock()
	defer im.RUnlock()

	return Status{
		Name:     im.status.Name,
		Status:   im.status.Status,
		Total:    im.status.Total,
		Imported: im.status.Imported,
		UserID:   im.status.UserID,
	}
}

// IsOwner checks whether the given user owns the import session.
// A userID of 0 matches any session.
func (s Status) IsOwner(userID int) bool {
	return userID == 0 || s.UserID == 0 || s.UserID == userID
}

// GetLogs returns the log entries of the last import session
// if it's owned by the given user (0 for any).
func (im *Importer) GetLogs(userID int) []byte {
	im.RLock()
	defer im.RUnlock()

	if im.status.logBuf == nil || !im.status.IsOwner(userID) {
		return []byte{}
	}

	l := im.status.logBuf
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.buf.Bytes())
}

// setStatus sets the Importer's status.
func (im *Importer) setStatus(status string) {
	im.Lock()
	im.status.Status = status
	im.Unlock()
}

// getStatus get's the Importer's status.
func (im *Importer) getStatus() string {
	im.RLock()
	status := im.status.Status
	im.RUnlock()
	return status
}

// isDone returns true if the importer is no longer working.
func (im *Importer) isDone() bool {
	s := im.getStatus()
	return s != StatusImporting && s != StatusStopping
}

// incrementImportCount sets the Importer's "imported" counter.
func (im *Importer) incrementImportCount(n int) {
	im.Lock()
	im.status.Imported += n
	im.Unlock()
}

// sendNotif sends admin notifications for import completions.
func (im *Importer) sendNotif(status string, s Status) error {
	var (
		out = importStatusTpl{
			Name:     s.Name,
			Status:   status,
			Imported: s.Imported,
			Total:    s.Total,
		}
		subject = fmt.Sprintf("%s: %s import", cases.Title(language.Und).String(status), s.Name)
	)
	return im.opt.PostCB(subject, out)
}

// CSV/ZIP 的 imported 是成功提交的处理行数（包括覆盖与拉黑），不是新增人数。
// 同一事务增加计数，提交结果不明确时也不能用内存值覆盖数据库中的已提交计数。
func (s *Session) commitBatch(tx *sql.Tx, n int) error {
	if s.historyID != 0 {
		var id int64
		if err := tx.QueryRow(`UPDATE subscriber_imports SET imported=imported+$1, updated_at=clock_timestamp()
			WHERE id=$2 AND status=$3 RETURNING id`, n, s.historyID, StatusImporting).Scan(&id); err != nil {
			tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.im.incrementImportCount(n)
	return nil
}

func (s *Session) finish(status string) {
	if status == StatusFinished && s.stopped {
		status = StatusStopped
	}
	if s.historyID != 0 {
		// 只结算本次任务；不凭时间推断其他实例的任务已中断。
		var id int64
		if err := s.im.db.QueryRow(`UPDATE subscriber_imports SET status=$1,total=$2,invalid=$3,updated_at=clock_timestamp()
			WHERE id=$4 AND status=$5 RETURNING id`, status, s.rows, s.invalid, s.historyID, StatusImporting).Scan(&id); err != nil {
			s.log.Print("could not confirm import history; check contacts before retrying")
			log.Printf("import history %d: %T", s.historyID, err)
		}
	}
	stats := s.im.GetStats()
	s.im.setStatus(status)
	if err := s.im.sendNotif(status, stats); err != nil {
		s.log.Printf("error sending import notification: %T", err)
	}
}

// Start is a blocking function that selects on a channel queue until all
// subscriber entries in the import session are imported. It should be
// invoked as a goroutine.
func (s *Session) Start() {
	var (
		tx          *sql.Tx
		res         sql.Result
		stmt        *sql.Stmt
		err         error
		writeFailed bool
		cur         = 0
	)

	listIDs := make([]int, len(s.opt.ListIDs))
	copy(listIDs, s.opt.ListIDs)

	for sub := range s.subQueue {
		if cur == 0 {
			// New transaction batch.
			tx, err = s.im.db.Begin()
			if err != nil {
				s.log.Printf("error creating DB transaction: %T", err)
				writeFailed = true
				break
			}

			if s.opt.Mode == ModeSubscribe {
				stmt = tx.Stmt(s.im.opt.UpsertStmt)
			} else {
				stmt = tx.Stmt(s.im.opt.BlocklistStmt)
			}
		}

		uu, err := uuid.NewV4()
		if err != nil {
			s.log.Printf("error generating UUID: %T", err)
			writeFailed = true
			break
		}

		if s.opt.Mode == ModeSubscribe {
			res, err = stmt.Exec(uu, sub.Email, sub.Name, sub.Attribs, pq.Array(listIDs), s.opt.SubStatus, s.opt.OverwriteUserInfo, s.opt.OverwriteSubStatus, pq.Array(s.opt.PermittedListIDs))
		} else if s.opt.Mode == ModeBlocklist {
			res, err = stmt.Exec(uu, sub.Email, sub.Name, sub.Attribs)
		}
		if err != nil {
			s.log.Printf("error executing insert: %T", err)
			writeFailed = true
			break
		}

		// Skip blocklist queries membership check as the count can be 0.
		if s.opt.Mode == ModeSubscribe {
			n, err := res.RowsAffected()
			if err != nil {
				s.log.Printf("cannot confirm subscriber result: %T", err)
				writeFailed = true
				break
			}
			if n == 0 {
				s.log.Print("skipping subscriber outside permitted lists")
				if cur == 0 {
					tx.Rollback()
				}
				continue
			}
		}

		cur++

		// Batch size is met. Commit.
		if cur%commitBatchSize == 0 {
			if err := s.commitBatch(tx, cur); err != nil {
				s.log.Printf("error committing to DB: %T", err)
				writeFailed = true
				break
			}
			s.log.Printf("imported %d", s.im.GetStats().Imported)

			cur = 0
		}
	}

	// On a failed load, rollback the pending db transaction.
	if writeFailed || s.failed.Load() {
		if tx != nil {
			tx.Rollback()
		}
		if writeFailed {
			// 消费端提前退出时通知读取端并排空队列，避免其永久阻塞、临时文件无法清理。
			s.im.Stop(s.opt.UserID)
			for range s.subQueue {
			}
		}
		s.finish(StatusFailed)
		return
	}

	if cur > 0 {
		if err := s.commitBatch(tx, cur); err != nil {
			s.log.Printf("error committing to DB: %T", err)
			s.finish(StatusFailed)
			return
		}
	}
	s.log.Printf("imported finished")
	if _, err := s.im.opt.UpdateListDateStmt.Exec(pq.Array(listIDs)); err != nil {
		s.log.Printf("error updating lists date: %T", err)
	}

	s.finish(StatusFinished)
}

// Stop stops an active import session.
func (s *Session) Stop() {
	close(s.subQueue)
}

// ExtractZIP takes a ZIP file's path and extracts all .csv files in it to
// a temporary directory, and returns the name of the temp directory and the
// list of extracted .csv files.
func (s *Session) ExtractZIP(srcPath string, maxCSVs int) (string, []string, error) {
	if s.im.isDone() {
		return "", nil, ErrIsImporting
	}

	failed := true
	defer func() {
		if failed {
			s.failed.Store(true)
			close(s.subQueue)
		}
	}()

	z, err := zip.OpenReader(srcPath)
	if err != nil {
		return "", nil, err
	}
	defer z.Close()

	// Create a temporary directory to extract the files.
	dir, err := os.MkdirTemp("", "listmonk")
	if err != nil {
		s.log.Printf("error creating temporary directory for extracting ZIP: %T", err)
		return "", nil, err
	}

	defer func() {
		if failed {
			os.RemoveAll(dir)
		}
	}()

	var extracted int64
	files := make([]string, 0, maxCSVs)
	for _, f := range z.File {
		fName := f.FileInfo().Name()

		// Skip directories.
		if f.FileInfo().IsDir() {
			s.log.Print("skipping directory")
			continue
		}

		// Skip files without the .csv extension.
		if !strings.HasSuffix(strings.ToLower(fName), ".csv") {
			s.log.Print("skipping non .csv file")
			continue
		}

		// Sanitize the file name to prevent ZIP slip path traversal.
		fName = filepath.Base(fName)

		if f.UncompressedSize64 > uint64(maxExtractedBytes-extracted) {
			return "", nil, errZIPTooLarge
		}
		s.log.Print("extracting CSV")
		src, err := f.Open()
		if err != nil {
			s.log.Printf("error opening CSV from ZIP: %T", err)
			return "", nil, err
		}
		defer src.Close()

		out, err := os.OpenFile(dir+"/"+fName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			s.log.Printf("error creating temporary file: %T", err)
			return "", nil, err
		}
		defer out.Close()

		n, err := io.Copy(out, io.LimitReader(src, maxExtractedBytes-extracted+1))
		extracted += n
		if err == nil && extracted > maxExtractedBytes {
			err = errZIPTooLarge
		}
		if err != nil {
			s.log.Printf("error extracting CSV: %T", err)
			return "", nil, err
		}
		s.log.Print("extracted CSV")

		files = append(files, fName)
		if len(files) >= maxCSVs {
			s.log.Printf("won't extract any more files. Maximum is %d", maxCSVs)
			break
		}
	}

	if len(files) == 0 {
		s.log.Println("no CSV files found in the ZIP")
		return "", nil, errors.New("no CSV files found in the ZIP")
	}

	failed = false
	return dir, files, nil
}

// LoadCSV loads a CSV file and validates and imports the subscriber entries in it.
func (s *Session) LoadCSV(srcPath string, delim rune) error {
	if s.im.isDone() {
		return ErrIsImporting
	}

	// Default status is "failed" in case the function
	// returns at one of the many possible errors.
	failed := true
	defer func() {
		s.failed.Store(failed)
		close(s.subQueue)
	}()

	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()

	// Count the total number of lines in the file. This doesn't distinguish
	// between "blank" and non "blank" lines, and is only used to derive
	// the progress percentage for the frontend.
	numLines, err := countLines(f)
	if err != nil {
		s.log.Printf("error counting lines: %T", err)
		return err
	}

	if numLines == 0 {
		return errors.New("empty file")
	}

	// Exclude the header from count.
	s.im.Lock()
	s.im.status.Total = numLines - 1
	s.im.Unlock()

	// Rewind, now that we've done a linecount on the same handler.
	_, _ = f.Seek(0, 0)
	input := &rowReader{Reader: f}
	rd := csv.NewReader(input)
	rd.Comma = delim

	// Read the header.
	csvHdr, err := input.ReadRow(rd)
	if err != nil {
		s.log.Printf("error reading header: %T", err)
		return err
	}

	hdrKeys := s.mapCSVHeaders(csvHdr, csvHeaders)
	// email is a required header.
	if _, ok := hdrKeys["email"]; !ok {
		s.log.Print("'email' column not found")
		return errors.New("'email' column not found")
	}

	var (
		lnHdr = len(hdrKeys)
		i     = 0
	)
	for {
		i++

		// Check for the stop signal.
		select {
		case <-s.im.stop:
			failed = false
			s.stopped = true
			s.log.Println("stop request received")
			return nil
		default:
		}

		cols, err := input.ReadRow(rd)
		if err == io.EOF {
			break
		}
		if err != nil {
			var parseErr *csv.ParseError
			if errors.As(err, &parseErr) || errors.Is(err, errRecordTooLarge) {
				s.rows++
				s.invalid++
			}
			if errors.Is(err, csv.ErrFieldCount) {
				s.log.Printf("skipping line %d. %v", i, err)
				continue
			}
			s.log.Printf("error reading CSV on line %d: %T", i, err)
			return err
		}

		s.rows++
		lnCols := len(cols)
		if lnCols < lnHdr {
			s.invalid++
			s.log.Printf("skipping line %d. column count (%d) does not match minimum header count (%d)", i, lnCols, lnHdr)
			continue
		}

		// Iterate the key map and based on the indices mapped earlier,
		// form a map of key: csv_value, eg: email: user@user.com.
		row := make(map[string]string, lnCols)
		valid := true
		for key := range hdrKeys {
			v := cols[hdrKeys[key]]

			// Skip lines with invalid UTF-8 or NUL chars.
			if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				valid = false
				break
			}
			row[key] = v
		}
		if !valid {
			s.invalid++
			s.log.Printf("skipping line %d: %s", i, s.im.i18n.Ts("globals.messages.invalidFields", "name", "non-UTF8 encoding"))
			continue
		}

		sub := SubReq{}
		sub.Email = row["email"]

		if v, ok := row["name"]; ok {
			sub.Name = v
		}

		sub, err = s.im.ValidateFields(sub)
		if err != nil {
			s.invalid++
			s.log.Printf("skipping line %d: %v", i, err)
			continue
		}

		// JSON attributes.
		if len(row["attributes"]) > 0 {
			var (
				attribs models.JSON
				b       = []byte(row["attributes"])
			)
			if err := json.Unmarshal(b, &attribs); err != nil {
				s.log.Printf("skipping invalid attributes JSON on line %d", i)
			} else {
				sub.Attribs = attribs
			}
		}

		// Send the subscriber to the queue.
		s.subQueue <- sub
	}

	failed = false

	return nil
}

// Stop sends a signal to stop the existing import if it's owned by the
// given user (0 for any). It returns false if the user doesn't own it.
func (im *Importer) Stop(userID int) bool {
	im.Lock()
	defer im.Unlock()

	if !im.status.IsOwner(userID) {
		return false
	}
	if im.status.Status == StatusStopping {
		return true
	}
	if im.status.Status != StatusImporting {
		im.status = Status{Status: StatusNone}

		return true
	}

	select {
	case im.stop <- true:
		im.status.Status = StatusStopping
	default:
	}

	return true
}

// SanitizeEmail validates and sanitizes an e-mail string and returns the
// canonical (lowercased, trimmed) address. Domain allowlist/blocklist rules
// are enforced on top of the bare-address validation in utils.SanitizeEmail.
func (im *Importer) SanitizeEmail(email string) (string, error) {
	addr, err := utils.SanitizeEmail(email)
	if err != nil {
		return "", errors.New(im.i18n.T("globals.messages.invalidEmail"))
	}

	// Check if the e-mail's domain is blocklisted. The e-mail domain and blocklist config
	// are always lowercase.
	if im.hasAllowlist || im.hasBlocklist {
		d := strings.Split(addr, "@")
		if len(d) != 2 {
			return addr, nil
		}

		domain := d[1]

		// If there's an allowlist, check if the domain is in it. Checking blocklist after that is moot.
		if im.hasAllowlist {
			if !im.checkInList(domain, im.hasAllowlistWildcards, im.domainAllowlist) {
				return "", errors.New(im.i18n.T("subscribers.domainBlocklisted"))
			}
		} else if im.hasBlocklist {
			if im.checkInList(domain, im.hasBlocklistWildcards, im.domainBlocklist) {
				return "", errors.New(im.i18n.T("subscribers.domainBlocklisted"))
			}
		}
	}

	return addr, nil
}

// ValidateFields validates incoming subscriber field values and returns sanitized fields.
func (im *Importer) ValidateFields(s SubReq) (SubReq, error) {
	if len(s.Email) > 1000 {
		return s, errors.New(im.i18n.T("globals.messages.invalidEmail"))
	}

	em, err := im.SanitizeEmail(s.Email)
	if err != nil {
		return s, err
	}
	s.Email = strings.ToLower(em)

	// If there's no name, use the name part of the e-mail.
	s.Name = strings.TrimSpace(s.Name)
	if len(s.Name) == 0 {
		name := strings.ToLower(strings.Split(s.Email, "@")[0])

		parts := strings.Fields(strings.ReplaceAll(name, ".", " "))
		for n, p := range parts {
			parts[n] = cases.Title(language.Und).String(p)
		}

		s.Name = strings.Join(parts, " ")
	}

	return s, nil
}

// Check the domain against the given map of domains (block/allowlist).
func (im *Importer) checkInList(domain string, hasWildcards bool, mp map[string]struct{}) bool {
	// Check the domain as-is.
	if _, ok := mp[domain]; ok {
		return true
	}

	// If there are wildcards in the list and the email domain has a subdomain, check that.
	if hasWildcards && strings.Count(domain, ".") > 1 {
		parts := strings.Split(domain, ".")

		// Replace the first part of the subdomain with * and check if that exists in the list.
		// Eg: test.mail.example.com => *.mail.example.com
		parts[0] = "*"
		domain = strings.Join(parts, ".")

		if _, ok := mp[domain]; ok {
			return true
		}
	}

	return false
}

// mapCSVHeaders takes a list of headers obtained from a CSV file, a map of known headers,
// and returns a new map with each of the headers in the known map mapped by the position (0-n)
// in the given CSV list.
func (s *Session) mapCSVHeaders(csvHdrs []string, knownHdrs map[string]bool) map[string]int {
	// Map 0-n column index to the header keys, name: 0, email: 1 etc.
	// This is to allow dynamic ordering of columns in th CSV.
	hdrKeys := make(map[string]int)
	for i, h := range csvHdrs {
		// Clean the string of non-ASCII characters (BOM etc.).
		h := regexCleanStr.ReplaceAllString(strings.TrimSpace(h), "")
		if _, ok := knownHdrs[h]; !ok {
			s.log.Printf("ignoring unknown header at column %d", i+1)
			continue
		}
		hdrKeys[h] = i
	}

	return hdrKeys
}

// countLines counts the number of line breaks in a file. This does not
// distinguish between "blank" and non "blank" lines.
// Credit: https://stackoverflow.com/a/24563853
func countLines(r io.Reader) (int, error) {
	var (
		buf      = make([]byte, 32*1024)
		count    = 0
		lineSep  = byte('\n')
		lastByte byte
	)

	for {
		c, err := r.Read(buf)
		if c > 0 {
			count += bytes.Count(buf[:c], []byte{lineSep})
			lastByte = buf[c-1]
		}

		if err == io.EOF {
			break
		}
		if err != nil {
			return count, err
		}
	}

	if lastByte != 0 && lastByte != lineSep {
		count++
	}

	return count, nil
}

func makeDomainMap(domains []string) (map[string]struct{}, bool) {
	var (
		out          = make(map[string]struct{}, len(domains))
		hasWildCards = false
	)
	for _, d := range domains {
		out[d] = struct{}{}

		// Domains with *. as the subdomain prefix, strip that
		// and add the full domain to the blocklist as well.
		// eg: *.example.com => example.com
		if strings.Contains(d, "*.") {
			hasWildCards = true
			out[strings.TrimPrefix(d, "*.")] = struct{}{}
		}
	}

	return out, hasWildCards
}

func (r *rowReader) ReadRow(csvReader *csv.Reader) ([]string, error) {
	r.offset = csvReader.InputOffset()
	record, err := csvReader.Read()
	if csvReader.InputOffset()-r.offset > maxRecordBytes {
		return nil, errRecordTooLarge
	}

	return record, err
}

func (r *rowReader) Read(p []byte) (int, error) {
	remaining := int64(maxRecordBytes+1) - (r.read - r.offset)
	if remaining <= 0 {
		return 0, errRecordTooLarge
	}

	if int64(len(p)) > remaining {
		p = p[:remaining]
	}

	n, err := r.Reader.Read(p)
	r.read += int64(n)

	return n, err
}
