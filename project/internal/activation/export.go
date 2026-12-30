package activation

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"ai-drama-studio-server/internal/businesstime"
)

const ExcelContentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
const maxExcelDataRows = 1_048_575 // Excel's row limit, less one header row.

var ErrExportTooLarge = errors.New("activation inventory exceeds Excel worksheet limit")

// ExportOperatorCodes reads one inventory snapshot with the same operator-only
// projection as the list. It does not write plaintext export files to disk.
func (s *Service) ExportOperatorCodes(ctx context.Context, operatorID string) ([]byte, error) {
	return s.ExportOperatorCodesFiltered(ctx, operatorID, "all")
}

func (s *Service) ExportOperatorCodesFiltered(ctx context.Context, operatorID, status string) ([]byte, error) {
	if status != "all" && status != "unused" && status != "redeemed" {
		return nil, ErrInvalid
	}
	if !s.Available() || !canonicalUUID(operatorID) {
		return nil, ErrInvalid
	}
	if err := s.activeOperator(ctx, operatorID); err != nil {
		return nil, err
	}
	repo := readRepository{q: s.db, keys: s.keys}
	return buildWorkbook(func(emit func(CodeRecord) error) error {
		return repo.visitCodesFiltered(ctx, status, maxExcelDataRows+1, emit)
	})
}

var workbookParts = []struct{ name, text string }{
	{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
	{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
	{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="运营激活码库存" sheetId="1" r:id="rId1"/></sheets></workbook>`},
	{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
}

func buildWorkbook(collect func(func(CodeRecord) error) error) ([]byte, error) {
	return buildSheet("运营激活码库存", []string{"激活码", "有效期", "状态", "创建时间", "兑换用户 ID", "兑换时间"}, func(emit func([]string) error) error {
		return collect(func(record CodeRecord) error { return emit(displayRecord(record)) })
	})
}

func buildSheet(name string, headers []string, collect func(func([]string) error) error) ([]byte, error) {
	var payload bytes.Buffer
	archive := zip.NewWriter(&payload)
	for _, part := range workbookParts {
		writer, err := archive.Create(part.name)
		if err != nil {
			return nil, err
		}
		if part.name == "xl/workbook.xml" {
			part.text = strings.ReplaceAll(part.text, "运营激活码库存", name)
		}
		if _, err := io.WriteString(writer, part.text); err != nil {
			return nil, err
		}
	}
	sheet, err := archive.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(sheet, `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`); err != nil {
		return nil, err
	}
	if err := writeRow(sheet, headers); err != nil {
		return nil, err
	}
	count := 0
	if err := collect(func(cells []string) error {
		count++
		if count > maxExcelDataRows {
			return ErrExportTooLarge
		}
		return writeRow(sheet, cells)
	}); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(sheet, `</sheetData></worksheet>`); err != nil {
		return nil, err
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return payload.Bytes(), nil
}

func displayRecord(record CodeRecord) []string {
	code := record.Prefix
	if record.Code != "" {
		code = record.Code
	}
	duration := map[Duration]string{OneDay: "1 天", SevenDays: "7 天", OneMonth: "1 个月", OneYear: "1 年"}[record.Duration]
	if duration == "" {
		duration = "未知期限"
	}
	status := map[string]string{"unused": "未使用", "redeemed": "已兑换", "revoked": "已撤销"}[record.Status]
	if status == "" {
		status = "未知状态"
	}
	user, redeemed := "—", "—"
	if record.RedeemedUserID != nil {
		user = *record.RedeemedUserID
	}
	if record.RedeemedAt != nil {
		redeemed = businesstime.Format(*record.RedeemedAt)
	}
	return []string{code, duration, status, businesstime.Format(record.CreatedAt), user, redeemed}
}

func writeRow(w io.Writer, cells []string) error {
	if _, err := io.WriteString(w, `<row>`); err != nil {
		return err
	}
	for _, cell := range cells {
		// Explicit inline strings protect leading zeros and prevent formula interpretation.
		if _, err := io.WriteString(w, `<c t="inlineStr"><is><t xml:space="preserve">`); err != nil {
			return err
		}
		if err := xml.EscapeText(w, []byte(cell)); err != nil {
			return err
		}
		if _, err := io.WriteString(w, `</t></is></c>`); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, `</row>`)
	return err
}
