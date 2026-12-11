package usageexport

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCSVWriter_UTF8BOMFormulaNeutralizationAndGzip(t *testing.T) {
	w, err := NewWriter("csv", 1<<20)
	require.NoError(t, err)
	require.NoError(t, w.WriteHeader([]string{"时间", "模型", "倍率", "费用"}))
	require.NoError(t, w.WriteRow([]Cell{
		TextCell("2026-12-11T17:00:00Z"),
		TextCell("=SUM(A1:A2)"),
		FloatCell(1.23456, StyleDefault, -1),
		FloatCell(0.01234567, StyleFixed8, 8),
	}))
	out, err := w.Close()
	require.NoError(t, err)
	require.True(t, out.Compressed)
	require.Greater(t, out.RawSize, int64(0))

	gz, err := gzip.NewReader(bytes.NewReader(out.Data))
	require.NoError(t, err)
	raw, err := io.ReadAll(gz)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	require.Equal(t, int64(len(raw)), out.RawSize)

	// Must start with UTF-8 BOM.
	require.True(t, bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	records, err := csv.NewReader(bytes.NewReader(raw[3:])).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 2)
	require.Equal(t, []string{"时间", "模型", "倍率", "费用"}, records[0])
	require.Equal(t, []string{"2026-12-11T17:00:00Z", "'=SUM(A1:A2)", "1.23456", "0.01234567"}, records[1])
}

func TestXLSXWriter_ValidOOXMLNumbersChineseAndControlCharStrip(t *testing.T) {
	w, err := NewWriter("xlsx", 4<<20)
	require.NoError(t, err)
	require.NoError(t, w.WriteHeader([]string{"时间", "模型", "输入", "费用"}))
	require.NoError(t, w.WriteRow([]Cell{
		TextCell("2026-12-11T17:00:00Z"),
		TextCell("+cmd\x00\x07&<test>"),
		IntCell(12345),
		FloatCell(0.01234567, StyleFixed8, 8),
	}))
	out, err := w.Close()
	require.NoError(t, err)
	require.False(t, out.Compressed)
	require.Equal(t, int64(len(out.Data)), out.RawSize)

	zr, err := zip.NewReader(bytes.NewReader(out.Data), int64(len(out.Data)))
	require.NoError(t, err)

	files := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, openErr := f.Open()
		require.NoError(t, openErr)
		body, readErr := io.ReadAll(rc)
		require.NoError(t, readErr)
		require.NoError(t, rc.Close())
		files[f.Name] = string(body)
		// Every XML part must parse cleanly under strict Go XML decoder.
		dec := xml.NewDecoder(bytes.NewReader(body))
		for {
			_, tokErr := dec.Token()
			if tokErr == io.EOF {
				break
			}
			require.NoError(t, tokErr, "invalid XML in %s", f.Name)
		}
	}

	require.Contains(t, files, "[Content_Types].xml")
	require.Contains(t, files, "_rels/.rels")
	require.Contains(t, files, "xl/workbook.xml")
	require.Contains(t, files, "xl/_rels/workbook.xml.rels")
	require.Contains(t, files, "xl/styles.xml")
	require.Contains(t, files, "xl/worksheets/sheet1.xml")

	sheet := files["xl/worksheets/sheet1.xml"]
	require.Contains(t, sheet, `<c r="A1" s="3" t="inlineStr"><is><t xml:space="preserve">时间</t></is></c>`)
	// inlineStr preserves literal text without adding a leading apostrophe.
	require.Contains(t, sheet, `<t xml:space="preserve">+cmd&amp;&lt;test&gt;</t>`)
	require.NotContains(t, sheet, `&apos;+cmd`)
	require.NotContains(t, sheet, "\x00")
	require.NotContains(t, sheet, "\x07")
	require.Contains(t, sheet, `<c r="C2"><v>12345</v></c>`)
	require.Contains(t, sheet, `<c r="D2" s="2"><v>0.01234567</v></c>`)
}

func TestExcelColumnName(t *testing.T) {
	require.Equal(t, "A", excelColumnName(0))
	require.Equal(t, "Z", excelColumnName(25))
	require.Equal(t, "AA", excelColumnName(26))
	require.Equal(t, "AJ", excelColumnName(35))
}

func TestWriter_EnforcesMaxBytes(t *testing.T) {
	for _, format := range []string{"csv", "xlsx"} {
		t.Run(format, func(t *testing.T) {
			w, err := NewWriter(format, 2048)
			require.NoError(t, err)
			require.NoError(t, w.WriteHeader([]string{"col"}))
			var hitErr error
			for i := 0; i < 200; i++ {
				sum := sha256.Sum256([]byte(fmt.Sprintf("row-%d-entropy", i)))
				payload := hex.EncodeToString(sum[:])
				if err := w.WriteRow([]Cell{TextCell(payload)}); err != nil {
					hitErr = err
					break
				}
			}
			if hitErr == nil {
				_, hitErr = w.Close()
			}
			require.ErrorIs(t, hitErr, ErrOutputLimitExceeded)
		})
	}
}

func TestWriter_EnforcesMaxBytesAtClose(t *testing.T) {
	// Measure final archive size for a 1-row workbook/CSV, then configure a limit
	// that lets WriteHeader/WriteRow succeed (buffered) while Close crosses the cap.
	for _, format := range []string{"csv", "xlsx"} {
		t.Run(format, func(t *testing.T) {
			probe, err := NewWriter(format, 1<<20)
			require.NoError(t, err)
			require.NoError(t, probe.WriteHeader([]string{"col1", "col2"}))
			require.NoError(t, probe.WriteRow([]Cell{TextCell("alpha-row"), TextCell("beta-row")}))
			beforeClose := probe.CurrentSize()
			out, err := probe.Close()
			require.NoError(t, err)
			finalSize := int64(len(out.Data))
			require.Greater(t, finalSize, beforeClose, "finalization must flush buffered archive bytes")

			tightLimit := finalSize - 1
			if tightLimit < beforeClose {
				tightLimit = beforeClose
			}
			w, err := NewWriter(format, tightLimit)
			require.NoError(t, err)
			require.NoError(t, w.WriteHeader([]string{"col1", "col2"}))
			require.NoError(t, w.WriteRow([]Cell{TextCell("alpha-row"), TextCell("beta-row")}))
			_, closeErr := w.Close()
			require.ErrorIs(t, closeErr, ErrOutputLimitExceeded)
		})
	}
}
