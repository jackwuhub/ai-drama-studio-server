package activation

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func testCodeService(t *testing.T, key byte) *Service {
	t.Helper()
	s, err := NewWithSecret(nil, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{key}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestShortCodeCryptoAndLegacyCompatibility(t *testing.T) {
	for _, invalid := range []string{"", "not-a-key", base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if _, err := NewWithSecret(nil, invalid); err == nil {
			t.Fatal("accepted missing or invalid key")
		}
	}
	s, other := testCodeService(t, 1), testCodeService(t, 2)
	for i := 0; i < 100; i++ {
		code, err := generateShortCode()
		if got, ok := canonicalShortCode(code); err != nil || len(code) != 10 || !ok || got != code {
			t.Fatal("invalid generated code")
		}
	}
	newCode := "00ABC9DE12"
	if digest, err := s.codeDigest(newCode); err != nil || digest != keyedDigest(s.keys.lookup[:], newCode) {
		t.Fatal("new short code digest failed")
	} else if lower, err := s.codeDigest(strings.ToLower(newCode)); err != nil || lower != digest {
		t.Fatal("new short code digest is case-sensitive")
	}
	code := "00ABC9"
	digest, err := s.codeDigest(code)
	lower, lowerErr := s.codeDigest(strings.ToLower(code))
	wrong, wrongErr := other.codeDigest(code)
	if err != nil || lowerErr != nil || wrongErr != nil || digest != lower || wrong == digest || digest == sha256.Sum256([]byte(code)) {
		t.Fatal("short code digest failed")
	}
	legacy := "ADS-" + strings.Repeat("fe", 32)
	if d, err := s.codeDigest(legacy); err != nil || d != sha256.Sum256([]byte(legacy)) {
		t.Fatal("legacy digest changed")
	}
	for _, invalid := range []string{"中A1A", " 0ABC9", "00ABC_", "0000000", "00ABC9DE1_", "00ABC9DE1", "00ABC9DE123"} {
		if _, err := s.codeDigest(invalid); !errors.Is(err, ErrUnavailable) {
			t.Fatal("invalid code accepted")
		}
	}
	first, err := s.keys.seal("row-id", code)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.keys.seal("row-id", code)
	if err != nil || len(first) != 34 || bytes.Equal(first, second) {
		t.Fatal("ciphertext must use a fresh nonce")
	}
	if got, err := s.keys.open("row-id", first); err != nil || got != code {
		t.Fatal("ciphertext failed to round-trip")
	}
	if _, err := other.keys.open("row-id", first); err == nil {
		t.Fatal("wrong key accepted")
	}
	if _, err := s.keys.open("another-row", first); err == nil {
		t.Fatal("ciphertext swap accepted")
	}
	first[len(first)-1] ^= 1
	if _, err := s.keys.open("row-id", first); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}

func TestInventoryProjectionAndExport(t *testing.T) {
	s := testCodeService(t, 3)
	at := time.Date(2026, 12, 18, 12, 34, 56, 0, time.FixedZone("CST", 8*60*60))
	data, err := s.keys.seal("code-id", "000ABC1234")
	if err != nil || len(data) != 38 {
		t.Fatal("invalid 10-character code ciphertext", err)
	}
	oldData, err := s.keys.seal("code-6", "000ABC")
	if err != nil {
		t.Fatal(err)
	}
	rows := &readRowsStub{values: [][]any{
		{"code-id", "00********", "7d", "unused", (*string)(nil), (*string)(nil), (*time.Time)(nil), at, data},
		{"code-6", "00****", "7d", "redeemed", (*string)(nil), (*string)(nil), &at, at, oldData},
		{"code-old", "ADS-historical", "1mo", "unused", (*string)(nil), (*string)(nil), (*time.Time)(nil), at, []byte(nil)},
	}}
	q := &readQueryStub{rows: rows}
	records, err := (readRepository{q: q, keys: s.keys}).operatorCodes(context.Background(), 20, 0)
	if err != nil || len(records) != 3 || records[0].Code != "000ABC1234" || records[1].Code != "000ABC" || records[2].Code != "" {
		t.Fatal("wrong inventory projection", err)
	}
	records = append(records, CodeRecord{Code: "HIDDEN", Prefix: "XX****", Status: "revoked", Duration: OneDay, CreatedAt: at})
	file, err := buildWorkbook(func(emit func(CodeRecord) error) error {
		for _, row := range records {
			if err := emit(row); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	book, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil || len(book.File) != 5 {
		t.Fatal("expected complete XLSX container", err)
	}
	sheet, err := book.Open("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer sheet.Close()
	contents, err := io.ReadAll(sheet)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Rows []struct {
			Cells []struct {
				Text string `xml:"is>t"`
				Type string `xml:"t,attr"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	if err := xml.Unmarshal(contents, &document); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"激活码", "000ABC1234", "00****", "ADS-historical", "XX****"} {
		if document.Rows[i].Cells[0].Text != want || document.Rows[i].Cells[0].Type != "inlineStr" {
			t.Fatal("invalid code cell")
		}
	}
	if document.Rows[0].Cells[3].Text != "创建时间（UTC+8）" || document.Rows[0].Cells[5].Text != "兑换时间（UTC+8）" || document.Rows[2].Cells[5].Text != "2026-12-18 12:34:56" {
		t.Fatal("workbook creation and redemption times must use UTC+8")
	}
	if document.Rows[2].Cells[2].Text != "已兑换" || document.Rows[4].Cells[2].Text != "已撤销" || document.Rows[1].Cells[3].Text != "2026-12-18 12:34:56" || bytes.Contains(contents, []byte("HIDDEN")) {
		t.Fatal("workbook diverges from displayed inventory")
	}
}
