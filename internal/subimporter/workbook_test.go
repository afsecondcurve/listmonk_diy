package subimporter

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestWorkbookTemplate(t *testing.T) {
	for zh, header := range map[bool][]string{
		true:  {"邮箱", "姓名", "公司", "国家", "城市", "等级"},
		false: {"email", "name", "company", "country", "city", "tier"},
	} {
		data, err := WorkbookTemplate(zh)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := ReadWorkbook(bytes.NewReader(data))
		if err != nil || len(rows) < 2 || !slices.Equal(rows[0], header) {
			t.Fatalf("zh=%t rows=%v err=%v", zh, rows, err)
		}
		for _, row := range rows[1:] {
			if len(row) != 6 || !strings.HasSuffix(row[0], ".invalid") {
				t.Fatalf("unexpected example: %v", row)
			}
		}
	}
}

func TestWorkbookArchive(t *testing.T) {
	var expanded bytes.Buffer
	z := zip.NewWriter(&expanded)
	part := strings.Repeat("a", 1<<20)
	for _, name := range []string{"one", "two"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		for range 17 {
			if _, err := io.WriteString(w, part); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"upload", make([]byte, 5<<20+1), ErrWorkbookLimit},
		{"expanded", expanded.Bytes(), ErrWorkbookLimit},
		{"broken", []byte("not an xlsx"), ErrWorkbookInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rows, err := ReadWorkbook(bytes.NewReader(tc.data)); err != tc.want || rows != nil {
				t.Fatalf("rows=%d err=%v want=%v", len(rows), err, tc.want)
			}
		})
	}
}

func TestWorkbookRejectsUnexpectedParts(t *testing.T) {
	data, err := WorkbookTemplate(false)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"xl/vbaProject.bin", "xl/workbook.xml", "xl/worksheets/broken.xml"} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			out := zip.NewWriter(&buf)
			for _, part := range archive.File {
				if err := out.Copy(part); err != nil {
					t.Fatal(err)
				}
			}
			w, err := out.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(w, "<broken>"); err != nil {
				t.Fatal(err)
			}
			if err = out.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err = ReadWorkbook(&buf); err != ErrWorkbookInvalid {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func workbookBytes(t *testing.T, f *excelize.File) []byte {
	t.Helper()
	defer f.Close()
	data, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestWorkbookSheet(t *testing.T) {
	for _, tc := range []struct {
		name, ref, formula string
		want               error
		wantRows           int
	}{
		{"no row limit", "AN6001", "", nil, 6001},
		{"column", "AO2", "", ErrWorkbookLimit, 0},
		{"sparse", "XFD2", "", ErrWorkbookLimit, 0},
		{"sparse dimension", "A2", "", ErrWorkbookLimit, 0},
		{"formula", "A2", "Sheet1", ErrWorkbookFormula, 0},
		{"formula on other sheet", "A2", "Other", ErrWorkbookFormula, 0},
		{"no header", "", "", ErrWorkbookInvalid, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := excelize.NewFile()
			if tc.name == "sparse dimension" {
				if err := f.SetSheetDimension("Sheet1", "A1:XFD1048576"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.NewSheet("Other"); err != nil {
				t.Fatal(err)
			}
			if err := f.SetCellStr("Other", "A1", "other"); err != nil {
				t.Fatal(err)
			}
			if tc.ref != "" {
				if err := f.SetCellStr("Sheet1", "A1", "email"); err != nil {
					t.Fatal(err)
				}
				if err := f.SetCellStr("Sheet1", tc.ref, "=literal"); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.SetCellStr("Sheet1", "A3", "test@example.invalid"); err != nil {
				t.Fatal(err)
			}
			if tc.formula != "" {
				if err := f.SetCellFormula(tc.formula, "A4", "1+1"); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := ReadWorkbook(bytes.NewReader(workbookBytes(t, f)))
			if err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if err == nil {
				last := tc.wantRows - 1
				if len(rows) != tc.wantRows || len(rows[1]) != 0 || len(rows[2]) == 0 || rows[2][0] != "test@example.invalid" || len(rows[last]) != 40 || rows[last][39] != "=literal" {
					t.Fatalf("unexpected first sheet data: %d rows", len(rows))
				}
			}
		})
	}
}

func TestWorkbookNoRowLimit(t *testing.T) {
	f := excelize.NewFile()
	if err := f.SetCellStr("Sheet1", "A1", "email"); err != nil {
		t.Fatal(err)
	}
	const total = 6000
	for row := 2; row <= total; row++ {
		ref, err := excelize.CoordinatesToCellName(1, row)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStr("Sheet1", ref, fmt.Sprintf("user%d@example.invalid", row)); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := ReadWorkbook(bytes.NewReader(workbookBytes(t, f)))
	if err != nil || len(rows) != total || rows[total-1][0] != fmt.Sprintf("user%d@example.invalid", total) {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
}

func TestWorkbookRepeatedText(t *testing.T) {
	f := excelize.NewFile()
	text := strings.Repeat("a", 32767)
	for n := 1; n <= 1025; n++ {
		ref, err := excelize.CoordinatesToCellName(1, n)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStr("Sheet1", ref, text); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadWorkbook(bytes.NewReader(workbookBytes(t, f))); err != ErrWorkbookLimit {
		t.Fatalf("repeated shared strings: %v", err)
	}
}
