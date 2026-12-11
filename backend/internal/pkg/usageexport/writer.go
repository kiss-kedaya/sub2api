package usageexport

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// ErrOutputLimitExceeded is returned when an export exceeds its configured
// output byte ceiling.
var ErrOutputLimitExceeded = errors.New("export output size limit exceeded")

// CellStyle selects a built-in numeric/header style in generated XLSX sheets.
type CellStyle int

const (
	StyleDefault CellStyle = 0
	StyleFixed6  CellStyle = 1 // 0.000000
	StyleFixed8  CellStyle = 2 // 0.00000000
	StyleHeader  CellStyle = 3 // bold header
)

// Cell represents one typed spreadsheet cell for CSV or XLSX export.
type Cell struct {
	Text     string
	Number   float64
	IsNumber bool
	Style    CellStyle
	// CSVText optionally overrides the string representation when writing CSV
	// for numeric cells (e.g. fixed-precision cost strings like "0.00012300").
	CSVText string
}

// TextCell constructs a text cell.
func TextCell(s string) Cell {
	return Cell{Text: s}
}

// IntCell constructs an integer numeric cell.
func IntCell(n int64) Cell {
	return Cell{
		Number:   float64(n),
		IsNumber: true,
		CSVText:  strconv.FormatInt(n, 10),
	}
}

// OptionalIntCell constructs an integer cell when p != nil, else an empty text cell.
func OptionalIntCell(p *int) Cell {
	if p == nil {
		return TextCell("")
	}
	return IntCell(int64(*p))
}

// FloatCell constructs a numeric cell with explicit style and CSV precision.
func FloatCell(v float64, style CellStyle, csvDecimals int) Cell {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = 0
	}
	csvText := strconv.FormatFloat(v, 'f', csvDecimals, 64)
	if csvDecimals < 0 {
		csvText = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return Cell{
		Number:   v,
		IsNumber: true,
		Style:    style,
		CSVText:  csvText,
	}
}

// SanitizeSpreadsheetCell neutralizes CSV/Excel formula injection without
// altering ordinary strings.
func SanitizeSpreadsheetCell(value string) string {
	if value == "" {
		return ""
	}
	switch value[0] {
	case '\t', '\r', '\n', '=', '+', '-', '@':
		return "'" + value
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + value
		}
	}
	return value
}

// Output holds the finalized export payload ready for storage or download.
type Output struct {
	Data       []byte
	Compressed bool  // true for gzip-compressed CSV; false for XLSX (already ZIP)
	RawSize    int64 // uncompressed byte length
}

// Writer streams rows into either a gzip-compressed UTF-8 BOM CSV or an OOXML XLSX archive.
type Writer interface {
	WriteHeader(headers []string) error
	WriteRow(cells []Cell) error
	Close() (*Output, error)
	CurrentSize() int64
}

// NewWriter constructs a streaming Writer for "csv" or "xlsx" bounded by maxBytes.
func NewWriter(format string, maxBytes int64) (Writer, error) {
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "csv":
		return newCSVWriter(maxBytes)
	case "xlsx":
		return newXLSXWriter(maxBytes)
	default:
		return nil, fmt.Errorf("unsupported export format %q", format)
	}
}

// --- Gzipped UTF-8 BOM CSV Writer ---

type countingWriter struct {
	w     io.Writer
	count int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.count += int64(n)
	return n, err
}

type csvExportWriter struct {
	buf      bytes.Buffer
	gz       *gzip.Writer
	counter  *countingWriter
	csvw     *csv.Writer
	maxBytes int64
	closed   bool
}

func newCSVWriter(maxBytes int64) (*csvExportWriter, error) {
	w := &csvExportWriter{maxBytes: maxBytes}
	gz, err := gzip.NewWriterLevel(&w.buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	w.gz = gz
	w.counter = &countingWriter{w: gz}
	// UTF-8 BOM so Excel/WPS opens multi-byte Chinese headers cleanly.
	if _, err := w.counter.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return nil, err
	}
	w.csvw = csv.NewWriter(w.counter)
	return w, nil
}

func (w *csvExportWriter) WriteHeader(headers []string) error {
	row := make([]string, len(headers))
	for i, h := range headers {
		row[i] = SanitizeSpreadsheetCell(h)
	}
	if err := w.csvw.Write(row); err != nil {
		return err
	}
	return w.checkLimit()
}

func (w *csvExportWriter) WriteRow(cells []Cell) error {
	row := make([]string, len(cells))
	for i, c := range cells {
		if c.IsNumber {
			if c.CSVText != "" {
				row[i] = c.CSVText
			} else {
				row[i] = strconv.FormatFloat(c.Number, 'f', -1, 64)
			}
		} else {
			row[i] = SanitizeSpreadsheetCell(c.Text)
		}
	}
	if err := w.csvw.Write(row); err != nil {
		return err
	}
	return w.checkLimit()
}

func (w *csvExportWriter) checkLimit() error {
	if int64(w.buf.Len()) > w.maxBytes {
		return ErrOutputLimitExceeded
	}
	return nil
}

func (w *csvExportWriter) CurrentSize() int64 {
	return int64(w.buf.Len())
}

func (w *csvExportWriter) Close() (*Output, error) {
	if w.closed {
		return nil, errors.New("csv writer already closed")
	}
	w.closed = true
	w.csvw.Flush()
	if err := w.csvw.Error(); err != nil {
		return nil, err
	}
	if err := w.gz.Close(); err != nil {
		return nil, err
	}
	if int64(w.buf.Len()) > w.maxBytes {
		return nil, ErrOutputLimitExceeded
	}
	return &Output{
		Data:       w.buf.Bytes(),
		Compressed: true,
		RawSize:    w.counter.count,
	}, nil
}

// --- Streaming Pure-Stdlib OOXML XLSX Writer ---

const (
	xlsxContentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.worksheet+xml"/>` +
		`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
		`</Types>`

	xlsxRootRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
		`</Relationships>`

	xlsxWorkbook = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		`<sheets><sheet name="Usage" sheetId="1" r:id="rId1"/></sheets>` +
		`</workbook>`

	xlsxWorkbookRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`</Relationships>`

	// Style indices:
	// 0: default general
	// 1: 0.000000 (admin 6-decimal cost)
	// 2: 0.00000000 (user 8-decimal cost)
	// 3: bold header
	xlsxStyles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<numFmts count="2">` +
		`<numFmt numFmtId="164" formatCode="0.000000"/>` +
		`<numFmt numFmtId="165" formatCode="0.00000000"/>` +
		`</numFmts>` +
		`<fonts count="2">` +
		`<font><sz val="11"/><name val="Calibri"/></font>` +
		`<font><b/><sz val="11"/><name val="Calibri"/></font>` +
		`</fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
		`<cellXfs count="4">` +
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
		`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
		`<xf numFmtId="165" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
		`</cellXfs>` +
		`</styleSheet>`

	xlsxSheetPrefix = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`

	xlsxSheetSuffix = `</sheetData></worksheet>`
)

type xlsxExportWriter struct {
	buf      bytes.Buffer
	zw       *zip.Writer
	sheetBW  *bufio.Writer
	rowIndex int
	maxBytes int64
	closed   bool
	colCache []string
}

func newXLSXWriter(maxBytes int64) (*xlsxExportWriter, error) {
	w := &xlsxExportWriter{maxBytes: maxBytes}
	w.zw = zip.NewWriter(&w.buf)
	staticParts := []struct {
		name string
		body string
	}{
		{"[Content_Types].xml", xlsxContentTypes},
		{"_rels/.rels", xlsxRootRels},
		{"xl/workbook.xml", xlsxWorkbook},
		{"xl/_rels/workbook.xml.rels", xlsxWorkbookRels},
		{"xl/styles.xml", xlsxStyles},
	}
	for _, p := range staticParts {
		entry, err := w.zw.Create(p.name)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(entry, p.body); err != nil {
			return nil, err
		}
	}
	sheetEntry, err := w.zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		return nil, err
	}
	w.sheetBW = bufio.NewWriterSize(sheetEntry, 64<<10)
	if _, err := w.sheetBW.WriteString(xlsxSheetPrefix); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *xlsxExportWriter) colName(idx int) string {
	for len(w.colCache) <= idx {
		n := len(w.colCache)
		w.colCache = append(w.colCache, excelColumnName(n))
	}
	return w.colCache[idx]
}

func excelColumnName(index int) string {
	var buf [8]byte
	pos := len(buf)
	n := index + 1
	for n > 0 {
		n--
		pos--
		buf[pos] = byte('A' + (n % 26))
		n /= 26
	}
	return string(buf[pos:])
}

func (w *xlsxExportWriter) WriteHeader(headers []string) error {
	cells := make([]Cell, len(headers))
	for i, h := range headers {
		cells[i] = Cell{Text: h, Style: StyleHeader}
	}
	return w.WriteRow(cells)
}

func (w *xlsxExportWriter) WriteRow(cells []Cell) error {
	w.rowIndex++
	rowNum := strconv.Itoa(w.rowIndex)
	bw := w.sheetBW
	if _, err := bw.WriteString(`<row r="`); err != nil {
		return err
	}
	if _, err := bw.WriteString(rowNum); err != nil {
		return err
	}
	if _, err := bw.WriteString(`">`); err != nil {
		return err
	}

	for i, c := range cells {
		colRef := w.colName(i)
		if c.IsNumber {
			if _, err := bw.WriteString(`<c r="`); err != nil {
				return err
			}
			if _, err := bw.WriteString(colRef); err != nil {
				return err
			}
			if _, err := bw.WriteString(rowNum); err != nil {
				return err
			}
			if c.Style != StyleDefault {
				if _, err := bw.WriteString(`" s="`); err != nil {
					return err
				}
				if _, err := bw.WriteString(strconv.Itoa(int(c.Style))); err != nil {
					return err
				}
			}
			if _, err := bw.WriteString(`"><v>`); err != nil {
				return err
			}
			val := c.Number
			if math.IsNaN(val) || math.IsInf(val, 0) {
				val = 0
			}
			if _, err := bw.WriteString(strconv.FormatFloat(val, 'f', -1, 64)); err != nil {
				return err
			}
			if _, err := bw.WriteString(`</v></c>`); err != nil {
				return err
			}
			continue
		}

		// XLSX inlineStr cells are explicitly typed as strings (not formulas),
		// so preserve literal text and rely on XML escaping instead of mutating
		// values like "-prod" with a leading apostrophe.
		if c.Text == "" && c.Style == StyleDefault {
			// Skip blank unstyled cells to keep worksheet XML compact.
			continue
		}
		if _, err := bw.WriteString(`<c r="`); err != nil {
			return err
		}
		if _, err := bw.WriteString(colRef); err != nil {
			return err
		}
		if _, err := bw.WriteString(rowNum); err != nil {
			return err
		}
		if c.Style != StyleDefault {
			if _, err := bw.WriteString(`" s="`); err != nil {
				return err
			}
			if _, err := bw.WriteString(strconv.Itoa(int(c.Style))); err != nil {
				return err
			}
		}
		if _, err := bw.WriteString(`" t="inlineStr"><is><t xml:space="preserve">`); err != nil {
			return err
		}
		if err := writeXMLSanitizedText(bw, c.Text); err != nil {
			return err
		}
		if _, err := bw.WriteString(`</t></is></c>`); err != nil {
			return err
		}
	}

	if _, err := bw.WriteString(`</row>`); err != nil {
		return err
	}
	if int64(w.buf.Len()) > w.maxBytes {
		return ErrOutputLimitExceeded
	}
	return nil
}

// writeXMLSanitizedText escapes XML special chars and drops XML 1.0 illegal
// control characters (0x00-0x08, 0x0B, 0x0C, 0x0E-0x1F) so Excel/WPS always
// opens generated workbooks without repair warnings.
func writeXMLSanitizedText(w *bufio.Writer, s string) error {
	for _, r := range s {
		switch {
		case r == '&':
			if _, err := w.WriteString("&amp;"); err != nil {
				return err
			}
		case r == '<':
			if _, err := w.WriteString("&lt;"); err != nil {
				return err
			}
		case r == '>':
			if _, err := w.WriteString("&gt;"); err != nil {
				return err
			}
		case r == '"':
			if _, err := w.WriteString("&quot;"); err != nil {
				return err
			}
		case r == '\'':
			if _, err := w.WriteString("&apos;"); err != nil {
				return err
			}
		case r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF):
			if _, err := w.WriteRune(r); err != nil {
				return err
			}
		default:
			// Strip invalid XML 1.0 control characters.
		}
	}
	return nil
}

func (w *xlsxExportWriter) CurrentSize() int64 {
	return int64(w.buf.Len())
}

func (w *xlsxExportWriter) Close() (*Output, error) {
	if w.closed {
		return nil, errors.New("xlsx writer already closed")
	}
	w.closed = true
	if _, err := w.sheetBW.WriteString(xlsxSheetSuffix); err != nil {
		return nil, err
	}
	if err := w.sheetBW.Flush(); err != nil {
		return nil, err
	}
	if err := w.zw.Close(); err != nil {
		return nil, err
	}
	if int64(w.buf.Len()) > w.maxBytes {
		return nil, ErrOutputLimitExceeded
	}
	data := w.buf.Bytes()
	return &Output{
		Data:       data,
		Compressed: false,
		RawSize:    int64(len(data)),
	}, nil
}
