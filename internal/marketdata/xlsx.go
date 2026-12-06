package marketdata

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// An .xlsx workbook is a zip of XML parts (ECMA-376). xlsx reads the one
// worksheet of a workbook with the standard library: cell values, shared and
// inline strings, and error cells. Styles, formulas and dates are not
// interpreted; a cell's cached value is read as text.

const (
	maxXLSXPart  = 256 << 20 // uncompressed bytes of one XML part
	maxXLSXRows  = 100_000
	maxXLSXCols  = 16_384 // Excel's column limit
	maxXLSXCells = 4_000_000
)

var errXLSX = errors.New("malformed xlsx")

type xlsxKind byte

const (
	xlsxMissing xlsxKind = iota
	xlsxNumber
	xlsxString
	xlsxError
	xlsxOther // boolean or ISO date cell
)

type xlsxCell struct {
	Kind xlsxKind
	Text string
}

// readXLSX returns the cells of the workbook's only worksheet, by zero-based
// row and column. Rows and cells absent from the sheet are missing. A workbook
// with more or fewer than one worksheet is refused.
func readXLSX(body []byte) ([][]xlsxCell, error) {
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errXLSX, err)
	}
	parts := map[string]*zip.File{}
	for _, f := range z.File {
		parts[f.Name] = f
	}
	sheets, err := xlsxSheetIDs(parts["xl/workbook.xml"])
	if err != nil {
		return nil, err
	}
	if len(sheets) != 1 {
		return nil, fmt.Errorf("%w: %d worksheets, want 1", errXLSX, len(sheets))
	}
	rels, err := xlsxRels(parts["xl/_rels/workbook.xml.rels"])
	if err != nil {
		return nil, err
	}
	sheet, ok := rels[sheets[0]]
	if !ok || !strings.HasSuffix(sheet.Type, "/worksheet") {
		return nil, fmt.Errorf("%w: worksheet relationship", errXLSX)
	}
	var shared []string
	for _, r := range rels {
		if strings.HasSuffix(r.Type, "/sharedStrings") {
			if shared, err = xlsxSharedStrings(parts[xlsxTarget(r.Target)]); err != nil {
				return nil, err
			}
		}
	}
	return xlsxSheet(parts[xlsxTarget(sheet.Target)], shared)
}

type xlsxRel struct{ Type, Target string }

func xlsxTarget(target string) string {
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(target, "/")
	}
	return path.Join("xl", target)
}

// limited fails a read that would pass the part limit, so a small zip cannot
// expand without bound.
type limited struct {
	r io.Reader
	n int64
}

func (l *limited) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, fmt.Errorf("%w: part exceeds %d bytes", errXLSX, maxXLSXPart)
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// xlsxDecode walks one part's XML tokens.
func xlsxDecode(f *zip.File, visit func(*xml.Decoder, xml.Token) error) error {
	if f == nil {
		return fmt.Errorf("%w: missing part", errXLSX)
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %v", errXLSX, err)
	}
	defer rc.Close()
	d := xml.NewDecoder(&limited{r: rc, n: maxXLSXPart})
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", errXLSX, err)
		}
		if err := visit(d, tok); err != nil {
			return err
		}
	}
}

func xlsxAttr(e xml.StartElement, local string, namespaced bool) string {
	for _, a := range e.Attr {
		if a.Name.Local == local && (a.Name.Space != "") == namespaced {
			return a.Value
		}
	}
	return ""
}

// xlsxSheetIDs returns the relationship IDs of the workbook's sheets in order.
func xlsxSheetIDs(f *zip.File) ([]string, error) {
	var ids []string
	err := xlsxDecode(f, func(_ *xml.Decoder, tok xml.Token) error {
		if e, ok := tok.(xml.StartElement); ok && e.Name.Local == "sheet" {
			ids = append(ids, xlsxAttr(e, "id", true))
		}
		return nil
	})
	return ids, err
}

func xlsxRels(f *zip.File) (map[string]xlsxRel, error) {
	rels := map[string]xlsxRel{}
	err := xlsxDecode(f, func(_ *xml.Decoder, tok xml.Token) error {
		if e, ok := tok.(xml.StartElement); ok && e.Name.Local == "Relationship" {
			rels[xlsxAttr(e, "Id", false)] = xlsxRel{Type: xlsxAttr(e, "Type", false), Target: xlsxAttr(e, "Target", false)}
		}
		return nil
	})
	return rels, err
}

// xlsxText reads the text of a shared or inline string element (si or is):
// its t elements, directly or in rich-text runs, without phonetic hints.
func xlsxText(d *xml.Decoder, start xml.StartElement) (string, error) {
	var b strings.Builder
	depth, inT, phonetic := 0, false, 0
	for {
		tok, err := d.Token()
		if err != nil {
			return "", fmt.Errorf("%w: %v", errXLSX, err)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			depth++
			switch e.Name.Local {
			case "rPh":
				phonetic++
			case "t":
				inT = phonetic == 0
			}
		case xml.EndElement:
			if depth == 0 && e.Name == start.Name {
				return b.String(), nil
			}
			depth--
			switch e.Name.Local {
			case "rPh":
				phonetic--
			case "t":
				inT = false
			}
		case xml.CharData:
			if inT {
				b.Write(e)
			}
		}
	}
}

func xlsxSharedStrings(f *zip.File) ([]string, error) {
	var out []string
	err := xlsxDecode(f, func(d *xml.Decoder, tok xml.Token) error {
		e, ok := tok.(xml.StartElement)
		if !ok || e.Name.Local != "si" {
			return nil
		}
		if len(out) >= maxXLSXCells {
			return fmt.Errorf("%w: too many shared strings", errXLSX)
		}
		s, err := xlsxText(d, e)
		out = append(out, s)
		return err
	})
	return out, err
}

// xlsxRef parses a cell reference such as "B12" into zero-based column and
// row.
func xlsxRef(ref string) (col, row int, ok bool) {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' && i < 3 {
		col = col*26 + int(ref[i]-'A'+1)
		i++
	}
	r, err := strconv.Atoi(ref[i:])
	if i == 0 || err != nil || r < 1 || ref[i] == '0' || col > maxXLSXCols {
		return 0, 0, false
	}
	return col - 1, r - 1, true
}

func xlsxSheet(f *zip.File, shared []string) ([][]xlsxCell, error) {
	var rows [][]xlsxCell
	row, col, cells := -1, -1, 0
	var cell *xlsxCell
	var kind string
	inValue := false
	var value strings.Builder
	err := xlsxDecode(f, func(d *xml.Decoder, tok xml.Token) error {
		switch e := tok.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "row":
				next := row + 1
				if r := xlsxAttr(e, "r", false); r != "" {
					n, err := strconv.Atoi(r)
					if err != nil || n < 1 {
						return fmt.Errorf("%w: row %q", errXLSX, r)
					}
					next = n - 1
				}
				if next <= row || next >= maxXLSXRows {
					return fmt.Errorf("%w: row %d out of order or beyond the limit", errXLSX, next+1)
				}
				row, col = next, -1
				for len(rows) <= row {
					rows = append(rows, nil)
				}
			case "c":
				if row < 0 {
					return fmt.Errorf("%w: cell outside a row", errXLSX)
				}
				next := col + 1
				if ref := xlsxAttr(e, "r", false); ref != "" {
					c, r, ok := xlsxRef(ref)
					if !ok || r != row {
						return fmt.Errorf("%w: cell %q", errXLSX, ref)
					}
					next = c
				}
				if next <= col || next >= maxXLSXCols {
					return fmt.Errorf("%w: cell out of order in row %d", errXLSX, row+1)
				}
				if cells++; cells > maxXLSXCells {
					return fmt.Errorf("%w: more than %d cells", errXLSX, maxXLSXCells)
				}
				col, kind = next, xlsxAttr(e, "t", false)
				for len(rows[row]) <= col {
					rows[row] = append(rows[row], xlsxCell{})
				}
				cell = &rows[row][col]
			case "v":
				inValue = cell != nil
				value.Reset()
			case "is":
				if cell == nil || kind != "inlineStr" {
					return fmt.Errorf("%w: inline string outside an inlineStr cell", errXLSX)
				}
				s, err := xlsxText(d, e)
				if err != nil {
					return err
				}
				*cell = xlsxCell{Kind: xlsxString, Text: s}
			}
		case xml.CharData:
			if inValue {
				value.Write(e)
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "v":
				if !inValue {
					return nil
				}
				inValue = false
				v := value.String()
				switch kind {
				case "", "n":
					*cell = xlsxCell{Kind: xlsxNumber, Text: v}
				case "s":
					i, err := strconv.Atoi(v)
					if err != nil || i < 0 || i >= len(shared) {
						return fmt.Errorf("%w: shared string %q", errXLSX, v)
					}
					*cell = xlsxCell{Kind: xlsxString, Text: shared[i]}
				case "str", "inlineStr":
					*cell = xlsxCell{Kind: xlsxString, Text: v}
				case "e":
					*cell = xlsxCell{Kind: xlsxError, Text: v}
				default:
					*cell = xlsxCell{Kind: xlsxOther, Text: v}
				}
			case "c":
				cell = nil
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}
