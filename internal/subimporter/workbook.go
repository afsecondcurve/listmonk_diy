package subimporter

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

const (
	workbookUpload   = 5 << 20
	workbookExpanded = 32 << 20
	workbookRows     = 5001 // 含首行表头；空行也占用行号。
	workbookColumns  = 40
)

var (
	ErrWorkbookInvalid = errors.New("invalid workbook")
	ErrWorkbookLimit   = errors.New("workbook exceeds limits")
	ErrWorkbookFormula = errors.New("workbook contains formulas")
)

// ReadWorkbook 仅读取首个工作表的原始值，保留表头与原始行号。
func ReadWorkbook(src io.Reader) ([][]string, error) {
	if src == nil {
		return nil, ErrWorkbookInvalid
	}
	data, err := io.ReadAll(io.LimitReader(src, workbookUpload+1))
	if err != nil {
		return nil, ErrWorkbookInvalid
	}
	if len(data) > workbookUpload {
		return nil, ErrWorkbookLimit
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, ErrWorkbookInvalid
	}
	remaining := uint64(workbookExpanded)
	seen := make(map[string]bool)
	for _, part := range archive.File {
		if part.UncompressedSize64 > remaining {
			return nil, ErrWorkbookLimit
		}
		remaining -= part.UncompressedSize64
		name := strings.ToLower(strings.ReplaceAll(part.Name, `\`, "/"))
		if seen[name] || strings.HasSuffix(name, "/vbaproject.bin") {
			return nil, ErrWorkbookInvalid
		}
		seen[name] = true
	}
	if !seen["[content_types].xml"] || !seen["xl/workbook.xml"] {
		return nil, ErrWorkbookInvalid
	}
	for _, part := range archive.File {
		name := strings.ToLower(part.Name)
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			if err := checkWorkbookXML(part); err != nil {
				return nil, err
			}
		}
	}
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit: workbookExpanded, UnzipXMLSizeLimit: workbookExpanded,
	})
	if err != nil {
		return nil, ErrWorkbookInvalid
	}
	defer f.Close()
	iter, err := f.Rows(f.GetSheetName(0))
	if err != nil {
		return nil, ErrWorkbookInvalid
	}
	defer iter.Close()
	var rows [][]string
	// 共享字符串可能被反复引用，单独限制交给后续预览和导入的文本总量。
	textBudget := workbookExpanded
	for iter.Next() {
		if len(rows) >= workbookRows {
			return nil, ErrWorkbookLimit
		}
		row, err := iter.Columns(excelize.Options{RawCellValue: true})
		if err != nil {
			return nil, ErrWorkbookInvalid
		}
		if len(row) > workbookColumns {
			return nil, ErrWorkbookLimit
		}
		for _, value := range row {
			textBudget -= len(value)
			if textBudget < 0 {
				return nil, ErrWorkbookLimit
			}
		}
		rows = append(rows, row)
	}
	if iter.Error() != nil || len(rows) == 0 || strings.TrimSpace(strings.Join(rows[0], "")) == "" {
		return nil, ErrWorkbookInvalid
	}
	return rows, nil
}

// 在物化行列之前逐个检查坐标；不能依赖 dimension 声明，也不能把公式缓存当作原始值。
func checkWorkbookXML(part *zip.File) error {
	r, err := part.Open()
	if err != nil {
		return ErrWorkbookInvalid
	}
	defer r.Close()
	dec := xml.NewDecoder(r)
	var row, col, depth int
	var worksheet bool
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return ErrWorkbookInvalid
		}
		if _, ok := token.(xml.EndElement); ok {
			depth--
			continue
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		depth++
		if depth > 128 {
			return ErrWorkbookLimit
		}
		if depth == 1 {
			worksheet = start.Name.Local == "worksheet"
		}
		if start.Name.Local == "f" {
			return ErrWorkbookFormula
		}
		if !worksheet {
			continue
		}
		switch start.Name.Local {
		case "dimension":
			for _, a := range start.Attr {
				if a.Name.Local != "ref" {
					continue
				}
				for ref := range strings.SplitSeq(a.Value, ":") {
					x, y, err := excelize.CellNameToCoordinates(ref)
					if err != nil {
						return ErrWorkbookInvalid
					}
					if x > workbookColumns || y > workbookRows {
						return ErrWorkbookLimit
					}
				}
			}
		case "row":
			next := row + 1
			for _, a := range start.Attr {
				if a.Name.Local == "r" {
					next, err = strconv.Atoi(a.Value)
					if err != nil || next <= row {
						return ErrWorkbookInvalid
					}
				}
			}
			if next > workbookRows {
				return ErrWorkbookLimit
			}
			row, col = next, 0
		case "c":
			next := col + 1
			for _, a := range start.Attr {
				if a.Name.Local == "r" {
					var n int
					next, n, err = excelize.CellNameToCoordinates(a.Value)
					if err != nil || next <= col || n != row {
						return ErrWorkbookInvalid
					}
				}
			}
			if next > workbookColumns {
				return ErrWorkbookLimit
			}
			col = next
		}
	}
}

// WorkbookTemplate 返回仅含虚构联系人的双语导入示例。
func WorkbookTemplate(zh bool) ([]byte, error) {
	header := []string{"email", "name", "company", "country", "city", "tier"}
	example := []string{"alex@example.invalid", "Alex", "Example", "China", "Shanghai", "A"}
	if zh {
		header = []string{"邮箱", "姓名", "公司", "国家", "城市", "等级"}
		example = []string{"lin@example.invalid", "小林", "示例公司", "中国", "上海", "A"}
	}
	f := excelize.NewFile()
	defer f.Close()
	sheet := f.GetSheetName(0)
	if err := f.SetSheetRow(sheet, "A1", &header); err != nil {
		return nil, ErrWorkbookInvalid
	}
	if err := f.SetSheetRow(sheet, "A2", &example); err != nil {
		return nil, ErrWorkbookInvalid
	}
	if err := f.SetColWidth(sheet, "A", "A", 30); err != nil {
		return nil, ErrWorkbookInvalid
	}
	if err := f.SetColWidth(sheet, "B", "F", 16); err != nil {
		return nil, ErrWorkbookInvalid
	}
	b, err := f.WriteToBuffer()
	if err != nil {
		return nil, ErrWorkbookInvalid
	}
	return b.Bytes(), nil
}
