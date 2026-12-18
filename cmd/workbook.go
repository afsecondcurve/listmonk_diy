package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/internal/subimporter"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

type workbookOptions struct {
	Stage     string   `json:"stage"`
	Mapping   []string `json:"mapping"`
	Lists     []int    `json:"lists"`
	Token     string   `json:"token"`
	Confirmed bool     `json:"confirmed"`
	Quality   bool     `json:"quality"`
}
type workbookIssue struct {
	Row    int    `json:"row"`
	Reason string `json:"reason"`
}
type workbookResult struct {
	Targets      []models.List   `json:"targets"`
	Headers      []string        `json:"headers"`
	Mapping      []string        `json:"mapping"`
	Sample       [][]string      `json:"sample"`
	Issues       []workbookIssue `json:"issues"`
	Total        int             `json:"total"`
	Valid        int             `json:"valid"`
	Existing     int             `json:"existing"`
	Invalid      int             `json:"invalid"`
	Duplicates   int             `json:"duplicates"`
	Imported     int             `json:"imported"`
	Token        string          `json:"token"`
	Quality      bool            `json:"quality"`
	QualityJobID int64           `json:"quality_job_id,omitempty,string"`
}
type workbookContact struct {
	Row        int               `json:"-"`
	Email      string            `json:"email"`
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes"`
}

// 预检会识别全库重复地址，只允许具备全局联系人读取权的导入人员使用。
func canImportWorkbook(u auth.User) bool {
	return u.ID > 0 && u.HasPerm(auth.PermSubscribersImport) && u.HasPerm(auth.PermSubscribersGetAll)
}

func suggestWorkbookFields(headers []string) []string {
	out := make([]string, len(headers))
	used := map[string]bool{}
	normalize := strings.NewReplacer(" ", "", "-", "", "_", "", "\ufeff", "")
	for i, h := range headers {
		field := "ignore"
		switch normalize.Replace(strings.ToLower(strings.TrimSpace(h))) {
		case "email", "emailaddress", "邮箱", "电子邮箱", "邮箱地址", "电子邮件", "客户邮箱", "电子邮件地址":
			field = "email"
		case "name", "fullname", "customername", "姓名", "联系人", "客户姓名", "名字", "名称":
			field = "name"
		case "company", "companyname", "公司", "企业名称", "公司名称":
			field = "attr:company"
		case "country", "国家", "国家地区":
			field = "attr:country"
		case "city", "城市", "所在城市":
			field = "attr:city"
		case "tier", "level", "等级", "客户等级":
			field = "attr:tier"
		case "source", "来源", "注册来源":
			field = "attr:source"
		case "phone", "手机号", "手机", "电话":
			field = "attr:phone"
		}
		if used[field] {
			field = "ignore"
		}
		used[field] = true
		out[i] = field
	}
	return out
}

var workbookKey = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,64}$`)

func validWorkbookFields(mapping []string, width int) bool {
	if len(mapping) != width {
		return false
	}
	used := map[string]bool{}
	for _, field := range mapping {
		if field == "ignore" {
			continue
		}
		key := strings.ToLower(field)
		if used[key] {
			return false
		}
		used[key] = true
		if field == "email" || field == "name" {
			continue
		}
		attr, ok := strings.CutPrefix(field, "attr:")
		if !ok || !workbookKey.MatchString(attr) || slices.Contains([]string{"__proto__", "constructor", "prototype"}, strings.ToLower(attr)) {
			return false
		}
	}
	return used["email"]
}
func mapWorkbookRows(rows [][]string, mapping []string, im *subimporter.Importer, l *i18n.I18n) (workbookResult, []workbookContact) {
	result := workbookResult{Issues: []workbookIssue{}}
	seen := make(map[string]bool)
	contacts := make([]workbookContact, 0, len(rows)-1)
	for i, row := range rows[1:] {
		c := workbookContact{Row: i + 2, Attributes: map[string]string{}}
		empty := true
		size := 0
		for j, raw := range row {
			v := strings.TrimSpace(raw)
			if v == "" {
				continue
			}
			empty = false
			size += len(v)
			if j >= len(mapping) {
				continue
			}
			switch field := mapping[j]; field {
			case "email":
				c.Email = v
			case "name":
				c.Name = v
			case "ignore":
			default:
				c.Attributes[strings.TrimPrefix(field, "attr:")] = v
			}
		}
		if empty {
			continue
		}
		result.Total++
		sub, err := im.ValidateFields(subimporter.SubReq{Subscriber: models.Subscriber{Email: c.Email, Name: c.Name}})
		switch {
		case err != nil || size > 100*1024 || len(c.Name) > 1000:
			result.Invalid++
			result.Issues = append(result.Issues, workbookIssue{c.Row, l.T("workbook.invalidRow")})
		case seen[sub.Email]:
			result.Duplicates++
			result.Issues = append(result.Issues, workbookIssue{c.Row, l.T("workbook.duplicates")})
		default:
			c.Email = sub.Email
			c.Name = sub.Name
			seen[c.Email] = true
			contacts = append(contacts, c)
		}
	}
	return result, contacts
}

// 不落盘保存工作簿；确认时重新读取并校验文件、字段、操作者、名单设置和待新增集合。
func workbookDigest(key []byte, userID int, raw []byte, opt workbookOptions, lists, emails []string, stamp int64) string {
	mac := hmac.New(sha256.New, key)
	_ = json.NewEncoder(mac).Encode([]any{"workbook-v2", userID, sha256.Sum256(raw), opt.Mapping, opt.Lists, opt.Quality, lists, emails, stamp})
	return strconv.FormatInt(stamp, 10) + "." + hex.EncodeToString(mac.Sum(nil))
}
func validWorkbookToken(token string, key []byte, userID int, raw []byte, opt workbookOptions, lists, emails []string, now time.Time) bool {
	prefix, _, ok := strings.Cut(token, ".")
	stamp, err := strconv.ParseInt(prefix, 10, 64)
	if !ok || err != nil || stamp > now.Unix() || stamp < now.Add(-15*time.Minute).Unix() {
		return false
	}
	return hmac.Equal([]byte(token), []byte(workbookDigest(key, userID, raw, opt, lists, emails, stamp)))
}

func (a *App) WorkbookTemplate(c *echo.Context) error {
	if !canImportWorkbook(auth.GetUser(c)) {
		return auth.ErrPermDenied
	}
	b, err := subimporter.WorkbookTemplate(a.adminLanguage(c).code == "zh-CN")
	if err != nil {
		return err
	}
	c.Response().Header().Set("Content-Disposition", `attachment; filename="contacts.xlsx"`)
	return c.Blob(200, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", b)
}

// 限制同时展开的工作簿数量，避免多个上传同时占用大量内存。
var workbookSlots = make(chan struct{}, 2)

func (a *App) ImportWorkbook(c *echo.Context) error {
	user := auth.GetUser(c)
	r := c.Request()
	l := a.adminLanguage(c).L
	c.Response().Header().Set("Cache-Control", "private, no-store")
	fail := func(code int, key string) error {
		return c.JSON(code, map[string]string{"message": l.T("workbook." + key)})
	}
	if !canImportWorkbook(user) || r.Header.Get("X-Workbook-Import") != "1" || http.NewCrossOriginProtection().Check(r) != nil {
		return fail(403, "permission")
	}
	select {
	case workbookSlots <- struct{}{}:
		defer func() { <-workbookSlots }()
	default:
		return fail(429, "busy")
	}
	r.Body = http.MaxBytesReader(c.Response(), r.Body, 6<<20)
	if err := r.ParseMultipartForm(6 << 20); err != nil || r.MultipartForm == nil {
		return fail(400, "fileError")
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["file"]
	if len(files) != 1 || files[0].Size <= 0 || files[0].Size > 5<<20 || !strings.EqualFold(filepath.Ext(files[0].Filename), ".xlsx") {
		return fail(400, "fileError")
	}
	var opt workbookOptions
	if err := json.Unmarshal([]byte(r.PostForm.Get("params")), &opt); err != nil || !slices.Contains([]string{"inspect", "preview", "commit"}, opt.Stage) {
		return fail(400, "badMapping")
	}
	if opt.Stage != "inspect" {
		if opt.Quality && !(adminView{Profile: user}).CanRunQuality() {
			return fail(403, "qualityDenied")
		}
		if len(opt.Lists) == 0 || len(opt.Lists) > 20 || user.HasListPerm(auth.PermTypeManage, opt.Lists...) != nil {
			return fail(403, "permission")
		}
		slices.Sort(opt.Lists)
		if opt.Lists[0] <= 0 || len(slices.Compact(slices.Clone(opt.Lists))) != len(opt.Lists) {
			return fail(400, "permission")
		}
	}
	file, err := files[0].Open()
	if err != nil {
		return fail(400, "fileError")
	}
	defer file.Close()
	raw, err := io.ReadAll(file)
	if err != nil {
		return fail(400, "fileError")
	}
	rows, err := subimporter.ReadWorkbook(bytes.NewReader(raw))
	if errors.Is(err, subimporter.ErrWorkbookFormula) {
		return fail(400, "formula")
	}
	if errors.Is(err, subimporter.ErrWorkbookLimit) {
		return fail(400, "limits")
	}
	if err != nil || len(rows) < 2 || len(rows[0]) == 0 {
		return fail(400, "badFile")
	}
	if opt.Stage == "inspect" {
		sample := [][]string{}
		for _, row := range rows[1:] {
			if len(row) == 0 {
				continue
			}
			sample = append(sample, row)
			if len(sample) == 3 {
				break
			}
		}
		return c.JSON(200, okResp{workbookResult{Headers: rows[0], Mapping: suggestWorkbookFields(rows[0]), Sample: sample}})
	}
	if !validWorkbookFields(opt.Mapping, len(rows[0])) {
		return fail(400, "badMapping")
	}
	result, contacts := mapWorkbookRows(rows, opt.Mapping, a.importer, l)
	ctx := r.Context()
	tx, err := a.db.BeginTxx(ctx, nil)
	if err != nil {
		return fail(500, "requestError")
	}
	defer tx.Rollback()
	ids := pq.Array(opt.Lists)
	var lists []models.List
	if err := tx.Stmtx(a.queries.WorkbookLists).SelectContext(ctx, &lists, ids); err != nil {
		return fail(500, "requestError")
	}
	if len(lists) != len(opt.Lists) {
		return fail(403, "permission")
	}
	result.Targets = lists
	var scope []string
	for _, list := range lists {
		scope = append(scope, strconv.Itoa(list.ID)+":"+list.Optin+":"+list.Name)
	}
	emails := make([]string, len(contacts))
	for i, s := range contacts {
		emails[i] = s.Email
	}
	var existing []string
	if err := tx.Stmtx(a.queries.WorkbookExisting).SelectContext(ctx, &existing, pq.Array(emails)); err != nil {
		return fail(500, "requestError")
	}
	known := map[string]bool{}
	for _, e := range existing {
		known[e] = true
	}
	fresh := contacts[:0]
	emails = emails[:0]
	for _, s := range contacts {
		if known[s.Email] {
			result.Existing++
			result.Issues = append(result.Issues, workbookIssue{s.Row, l.T("workbook.existing")})
			continue
		}
		fresh = append(fresh, s)
		emails = append(emails, s.Email)
	}
	result.Valid = len(fresh)
	result.Quality = opt.Quality
	slices.SortFunc(result.Issues, func(a, b workbookIssue) int { return a.Row - b.Row })
	key := []byte(ko.String("internal.secret_key"))
	if len(key) < 32 {
		return fail(500, "requestError")
	}
	if opt.Stage == "preview" {
		result.Token = workbookDigest(key, user.ID, raw, opt, scope, emails, time.Now().Unix())
		return c.JSON(200, okResp{result})
	}
	if !opt.Confirmed || result.Valid == 0 || !validWorkbookToken(opt.Token, key, user.ID, raw, opt, scope, emails, time.Now()) {
		return fail(409, "stale")
	}
	payload, err := json.Marshal(fresh)
	if err != nil {
		return fail(400, "badFile")
	}
	if err := tx.Stmtx(a.queries.WorkbookInsert).GetContext(ctx, &result.Imported, string(payload), ids); err != nil {
		a.log.Printf("workbook import: %T", err)
		return fail(500, "commitError")
	}
	if result.Imported != result.Valid {
		return fail(409, "stale")
	}
	// 仅在确认写入时记录，与联系人共用事务；预检、过期请求和冲突回滚不留成功记录。
	importID, err := recordWorkbookImport(ctx, tx, user.ID, files[0].Filename, result)
	if err != nil {
		a.log.Printf("workbook import history: %T", err)
		return fail(500, "commitError")
	}
	// 新增数量已核对，emails 仅含本次新增地址。任务与导入一起提交或回滚。
	if opt.Quality {
		result.QualityJobID, err = enqueueWorkbookQuality(ctx, tx, user.ID, importID, emails)
		if err != nil {
			a.log.Printf("workbook quality: %T", err)
			return fail(500, "commitError")
		}
	}
	if err := tx.Commit(); err != nil {
		return fail(500, "commitError")
	}
	if err := a.core.RefreshMatViews(true); err != nil {
		a.log.Printf("refresh after workbook import: %T", err)
	}
	return c.JSON(200, okResp{result})
}
