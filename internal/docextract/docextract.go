// Package docextract pulls readable text out of office documents so AI clients can read them.
//
// Supported: Office Open XML (.docx, .xlsx, .pptx) and OpenDocument (.odt, .ods, .odp). Both are
// ZIP archives of XML parts, so extraction needs only the standard library. Formatting, images
// and embedded objects are dropped; headings, list items, table cells and sheet/slide boundaries
// are kept as plain-text structure.
//
// Inputs are untrusted: every XML part is read through a size limit (guarding against
// decompression bombs) and the output stops at a caller-supplied character budget.
package docextract

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

// maxPartBytes caps the decompressed size of any single XML part that is read.
const maxPartBytes = 32 << 20

// ErrUnsupported is returned for content that is not a supported document format.
var ErrUnsupported = errors.New("unsupported document format")

// Format identifies a supported document format.
type Format string

const (
	DOCX Format = "docx"
	XLSX Format = "xlsx"
	PPTX Format = "pptx"
	ODT  Format = "odt"
	ODS  Format = "ods"
	ODP  Format = "odp"
)

var mimeFormats = map[string]Format{
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   DOCX,
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         XLSX,
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": PPTX,
	"application/vnd.oasis.opendocument.text":                                   ODT,
	"application/vnd.oasis.opendocument.spreadsheet":                            ODS,
	"application/vnd.oasis.opendocument.presentation":                           ODP,
}

// Detect returns the document format for a content type (parameters such as charset are
// ignored) or, failing that, for the file name's extension.
func Detect(contentType, name string) (Format, bool) {
	mt := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	if f, ok := mimeFormats[mt]; ok {
		return f, true
	}
	switch f := Format(strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")); f {
	case DOCX, XLSX, PPTX, ODT, ODS, ODP:
		return f, true
	}
	return "", false
}

// Extract returns the text of data in the given format, cut off after maxChars characters
// (truncated reports whether that happened).
func Extract(data []byte, f Format, maxChars int) (text string, truncated bool, err error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", false, fmt.Errorf("reading %s archive: %w", f, err)
	}
	w := &writer{max: maxChars}
	switch f {
	case DOCX:
		err = extractDOCX(zr, w)
	case XLSX:
		err = extractXLSX(zr, w)
	case PPTX:
		err = extractPPTX(zr, w)
	case ODT, ODS, ODP:
		err = extractODF(zr, w, f == ODS)
	default:
		return "", false, ErrUnsupported
	}
	if err != nil && !errors.Is(err, errFull) {
		return "", false, err
	}
	return w.String(), w.full, nil
}

// --- output buffer ---

var errFull = errors.New("output budget reached")

// writer accumulates text, collapsing runs of blank lines, and stops at max characters.
type writer struct {
	b    strings.Builder
	max  int
	n    int
	full bool
	tail [2]rune // last two runes written, for blank-line collapsing
}

func (w *writer) write(s string) error {
	if w.full {
		return errFull
	}
	for _, r := range s {
		if w.n >= w.max {
			w.full = true
			return errFull
		}
		w.b.WriteRune(r)
		w.n++
		w.tail[0], w.tail[1] = w.tail[1], r
	}
	return nil
}

// newline ends the current line, never producing more than one blank line in a row.
func (w *writer) newline() error {
	if w.n == 0 || (w.tail[0] == '\n' && w.tail[1] == '\n') {
		return nil
	}
	return w.write("\n")
}

// blankLine ensures the output ends with an empty line (section separator).
func (w *writer) blankLine() error {
	if err := w.newline(); err != nil {
		return err
	}
	return w.newline()
}

func (w *writer) String() string { return strings.TrimSpace(w.b.String()) + "\n" }

// --- ZIP helpers ---

func findFile(zr *zip.Reader, name string) *zip.File {
	for _, f := range zr.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func openPart(zr *zip.Reader, name string) (io.ReadCloser, error) {
	f := findFile(zr, name)
	if f == nil {
		return nil, fmt.Errorf("missing part %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(rc, maxPartBytes), rc}, nil
}

// numberedParts returns the archive entries matching prefix + N + suffix, ordered by N.
func numberedParts(zr *zip.Reader, prefix, suffix string) []string {
	type part struct {
		name string
		n    int
	}
	var parts []part
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, prefix) || !strings.HasSuffix(f.Name, suffix) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(f.Name, prefix), suffix))
		if err != nil {
			continue
		}
		parts = append(parts, part{f.Name, n})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].n < parts[j].n })
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = p.name
	}
	return names
}

func attr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// --- package relationships ---

// rel is one internal relationship of an OPC (Office Open XML) package, with its target
// resolved to an archive entry name.
type rel struct{ id, typ, target string }

// relsPathFor returns the name of the relationships part that belongs to part.
func relsPathFor(part string) string {
	return path.Join(path.Dir(part), "_rels", path.Base(part)+".rels")
}

// readRels parses the relationships part relsPart. Relative targets are resolved against
// sourceDir, the folder of the part the relationships belong to ("" for the package root).
// A missing relationships part yields no relationships.
func readRels(zr *zip.Reader, relsPart, sourceDir string) ([]rel, error) {
	if findFile(zr, relsPart) == nil {
		return nil, nil
	}
	rc, err := openPart(zr, relsPart)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	var doc struct {
		Rel []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
			Mode   string `xml:"TargetMode,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.NewDecoder(rc).Decode(&doc); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", relsPart, err)
	}
	rels := make([]rel, 0, len(doc.Rel))
	for _, r := range doc.Rel {
		if strings.EqualFold(r.Mode, "External") {
			continue
		}
		t := r.Target
		if strings.HasPrefix(t, "/") {
			t = path.Clean(strings.TrimPrefix(t, "/"))
		} else {
			t = path.Join(sourceDir, t)
		}
		rels = append(rels, rel{id: r.ID, typ: r.Type, target: t})
	}
	return rels, nil
}

// mainPart returns the package's main document part as named in _rels/.rels. Most files use
// the conventional name (fallback), but some producers choose others, such as
// word/document2.xml. The part must have the root element the format calls for (root, such
// as "document" for Word), so that a spreadsheet saved under a .docx name is not read as an
// empty document. If no relationship names a suitable part, fallback is used.
func mainPart(zr *zip.Reader, fallback, root string) string {
	rels, err := readRels(zr, "_rels/.rels", "")
	if err != nil {
		return fallback
	}
	for _, r := range rels {
		// Transitional and Strict OOXML use different namespaces with the same final segment.
		if strings.HasSuffix(r.typ, "/officeDocument") && rootElement(zr, r.target) == root {
			return r.target
		}
	}
	return fallback
}

// rootElement returns the local name of the root element of an XML part, or "" if the part
// is missing or not XML.
func rootElement(zr *zip.Reader, name string) string {
	if findFile(zr, name) == nil {
		return ""
	}
	rc, err := openPart(zr, name)
	if err != nil {
		return ""
	}
	defer func() { _ = rc.Close() }()
	d := xml.NewDecoder(rc)
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se.Name.Local
		}
	}
}

// --- DOCX ---

func extractDOCX(zr *zip.Reader, w *writer) error {
	doc := mainPart(zr, "word/document.xml", "document")
	dir := path.Dir(doc)
	// Headers usually carry the name and contact details on CVs and letterheads.
	for _, h := range numberedParts(zr, path.Join(dir, "header"), ".xml") {
		if err := wordPart(zr, h, w); err != nil {
			return err
		}
	}
	if err := wordPart(zr, doc, w); err != nil {
		return err
	}
	for _, name := range []string{path.Join(dir, "footnotes.xml"), path.Join(dir, "endnotes.xml")} {
		if findFile(zr, name) != nil {
			if err := wordPart(zr, name, w); err != nil {
				return err
			}
		}
	}
	return nil
}

// wordPart renders one WordprocessingML part: paragraphs become lines, headings get "#"
// prefixes, list items "- ", and table cells are separated by " | ".
func wordPart(zr *zip.Reader, name string, w *writer) error {
	rc, err := openPart(zr, name)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()

	d := xml.NewDecoder(rc)
	var (
		inText    bool
		cellDepth int
		para      strings.Builder
		prefix    string
		cellStart bool // next text is the first in the current cell
		cellIdx   int  // index of the current cell within its row
	)
	flush := func() error {
		line := strings.TrimSpace(para.String())
		para.Reset()
		p := prefix
		prefix = ""
		if line == "" {
			return nil
		}
		if cellDepth > 0 {
			if !cellStart || cellIdx > 0 {
				line = " " + line
			}
			cellStart = false
			return w.write(line)
		}
		if err := w.write(p + line); err != nil {
			return err
		}
		return w.newline()
	}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parsing %s: %w", name, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				para.WriteString("\t")
			case "br", "cr":
				para.WriteString("\n")
			case "pStyle":
				prefix = headingPrefix(attr(t, "val"), prefix)
			case "numPr":
				if prefix == "" {
					prefix = "- "
				}
			case "tr":
				cellIdx = 0
			case "tc":
				cellDepth++
				cellStart = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				if err := flush(); err != nil {
					return err
				}
			case "tc":
				cellDepth--
				cellIdx++
				if err := w.write(" |"); err != nil {
					return err
				}
			case "tr":
				if err := w.newline(); err != nil {
					return err
				}
			case "tbl":
				if err := w.blankLine(); err != nil {
					return err
				}
			}
		case xml.CharData:
			if inText {
				para.Write(t)
			}
		}
	}
}

// headingPrefix maps Word paragraph styles such as "Heading1" or "Title" to markdown-style
// prefixes; other styles keep the current prefix.
func headingPrefix(style, current string) string {
	s := strings.ToLower(strings.ReplaceAll(style, " ", ""))
	switch {
	case s == "title":
		return "# "
	case strings.HasPrefix(s, "heading"):
		level, err := strconv.Atoi(strings.TrimPrefix(s, "heading"))
		if err != nil || level < 1 {
			level = 1
		}
		if level > 5 {
			level = 5
		}
		return strings.Repeat("#", level+1) + " "
	}
	return current
}

// --- XLSX ---

func extractXLSX(zr *zip.Reader, w *writer) error {
	workbook := mainPart(zr, "xl/workbook.xml", "workbook")
	dir := path.Dir(workbook)
	rels, err := readRels(zr, relsPathFor(workbook), dir)
	if err != nil {
		return fmt.Errorf("reading workbook relationships: %w", err)
	}
	targets := map[string]string{}
	sharedPart := path.Join(dir, "sharedStrings.xml")
	for _, r := range rels {
		targets[r.id] = r.target
		if strings.HasSuffix(r.typ, "/sharedStrings") {
			sharedPart = r.target
		}
	}
	shared, err := sharedStrings(zr, sharedPart)
	if err != nil {
		return err
	}
	sheets, err := workbookSheets(zr, workbook, targets)
	if err != nil {
		return err
	}
	for _, s := range sheets {
		if err := w.write("## Sheet: " + s.name); err != nil {
			return err
		}
		if err := w.newline(); err != nil {
			return err
		}
		if err := sheetRows(zr, s.part, shared, w); err != nil {
			return err
		}
		if err := w.blankLine(); err != nil {
			return err
		}
	}
	return nil
}

func sharedStrings(zr *zip.Reader, part string) ([]string, error) {
	if findFile(zr, part) == nil {
		return nil, nil
	}
	rc, err := openPart(zr, part)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	d := xml.NewDecoder(rc)
	var (
		out    []string
		cur    strings.Builder
		inT    bool
		inRPh  bool // phonetic runs are annotations, not cell text
		inItem bool
	)
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("parsing shared strings: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inItem = true
				cur.Reset()
			case "t":
				inT = true
			case "rPh":
				inRPh = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				inItem = false
				out = append(out, cur.String())
			case "t":
				inT = false
			case "rPh":
				inRPh = false
			}
		case xml.CharData:
			if inItem && inT && !inRPh {
				cur.Write(t)
			}
		}
	}
}

type sheetRef struct{ name, part string }

// workbookSheets lists the sheets of the workbook part in workbook order, with their part
// names resolved through the workbook relationships (targets, keyed by relationship ID).
func workbookSheets(zr *zip.Reader, workbook string, targets map[string]string) ([]sheetRef, error) {
	rc, err := openPart(zr, workbook)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	var sheets []sheetRef
	d := xml.NewDecoder(rc)
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parsing workbook: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sheet" {
			part := targets[attr(se, "id")]
			if part == "" {
				part = path.Join(path.Dir(workbook), fmt.Sprintf("worksheets/sheet%d.xml", len(sheets)+1))
			}
			sheets = append(sheets, sheetRef{name: attr(se, "name"), part: part})
		}
	}
	return sheets, nil
}

// sheetRows writes one worksheet as tab-separated rows. Empty rows are skipped.
func sheetRows(zr *zip.Reader, part string, shared []string, w *writer) error {
	if findFile(zr, part) == nil {
		return nil
	}
	rc, err := openPart(zr, part)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	d := xml.NewDecoder(rc)
	var (
		row      []string
		cellType string
		val      strings.Builder
		inVal    bool
		inCell   bool
	)
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parsing %s: %w", part, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row = row[:0]
			case "c":
				inCell = true
				cellType = attr(t, "t")
				val.Reset()
			case "v", "t":
				inVal = inCell
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "t":
				inVal = false
			case "c":
				inCell = false
				v := val.String()
				if cellType == "s" {
					if i, err := strconv.Atoi(v); err == nil && i >= 0 && i < len(shared) {
						v = shared[i]
					}
				}
				row = append(row, strings.TrimSpace(v))
			case "row":
				line := strings.TrimRight(strings.Join(row, "\t"), "\t")
				if line != "" {
					if err := w.write(line); err != nil {
						return err
					}
					if err := w.newline(); err != nil {
						return err
					}
				}
			}
		case xml.CharData:
			if inVal {
				val.Write(t)
			}
		}
	}
}

// --- PPTX ---

func extractPPTX(zr *zip.Reader, w *writer) error {
	presentation := mainPart(zr, "ppt/presentation.xml", "presentation")
	for i, slide := range numberedParts(zr, path.Join(path.Dir(presentation), "slides", "slide"), ".xml") {
		if err := w.write(fmt.Sprintf("## Slide %d", i+1)); err != nil {
			return err
		}
		if err := w.newline(); err != nil {
			return err
		}
		if err := drawingText(zr, slide, w); err != nil {
			return err
		}
		if err := w.blankLine(); err != nil {
			return err
		}
	}
	return nil
}

// drawingText writes the DrawingML text of a slide, one paragraph per line.
func drawingText(zr *zip.Reader, part string, w *writer) error {
	rc, err := openPart(zr, part)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	d := xml.NewDecoder(rc)
	var (
		para strings.Builder
		inT  bool
	)
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parsing %s: %w", part, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inT = true
			case "br":
				para.WriteString("\n")
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "p":
				line := strings.TrimSpace(para.String())
				para.Reset()
				if line != "" {
					if err := w.write(line); err != nil {
						return err
					}
					if err := w.newline(); err != nil {
						return err
					}
				}
			}
		case xml.CharData:
			if inT {
				para.Write(t)
			}
		}
	}
}

// --- OpenDocument ---

// extractODF renders content.xml of any OpenDocument file: paragraphs and headings become
// lines, table cells are tab-separated, and sheets/slides get "##" headers.
func extractODF(zr *zip.Reader, w *writer, sheetHeaders bool) error {
	rc, err := openPart(zr, "content.xml")
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	d := xml.NewDecoder(rc)
	var (
		para      strings.Builder
		paraDepth int // text:p / text:h nesting (notes can nest paragraphs)
		prefix    string
		cells     []string
		inCell    bool
		slide     int
	)
	endPara := func() error {
		line := strings.TrimSpace(para.String())
		para.Reset()
		p := prefix
		prefix = ""
		if line == "" {
			return nil
		}
		if inCell {
			if len(cells) == 0 {
				cells = append(cells, "")
			}
			last := &cells[len(cells)-1]
			if *last != "" {
				*last += " "
			}
			*last += line
			return nil
		}
		if err := w.write(p + line); err != nil {
			return err
		}
		return w.newline()
	}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parsing content.xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				paraDepth++
			case "h":
				paraDepth++
				level, err := strconv.Atoi(attr(t, "outline-level"))
				if err != nil || level < 1 {
					level = 1
				}
				if level > 5 {
					level = 5
				}
				prefix = strings.Repeat("#", level+1) + " "
			case "list-item":
				prefix = "- "
			case "s":
				n, err := strconv.Atoi(attr(t, "c"))
				if err != nil || n < 1 {
					n = 1
				}
				para.WriteString(strings.Repeat(" ", min(n, 16)))
			case "tab":
				para.WriteString("\t")
			case "line-break":
				para.WriteString("\n")
			case "table":
				if name := attr(t, "name"); name != "" && sheetHeaders {
					if err := w.blankLine(); err != nil {
						return err
					}
					if err := w.write("## Sheet: " + name); err != nil {
						return err
					}
					if err := w.newline(); err != nil {
						return err
					}
				}
			case "table-row":
				cells = cells[:0]
			case "table-cell", "covered-table-cell":
				inCell = true
				cells = append(cells, "")
			case "page":
				slide++
				if err := w.blankLine(); err != nil {
					return err
				}
				if err := w.write(fmt.Sprintf("## Slide %d", slide)); err != nil {
					return err
				}
				if err := w.newline(); err != nil {
					return err
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "p", "h":
				paraDepth--
				if err := endPara(); err != nil {
					return err
				}
			case "table-cell", "covered-table-cell":
				inCell = false
			case "table-row":
				line := strings.TrimRight(strings.Join(cells, "\t"), "\t")
				if line != "" {
					if err := w.write(line); err != nil {
						return err
					}
					if err := w.newline(); err != nil {
						return err
					}
				}
			}
		case xml.CharData:
			if paraDepth > 0 {
				para.Write(t)
			}
		}
	}
}
