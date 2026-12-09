package docextract

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const wNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`

func TestDetect(t *testing.T) {
	tests := []struct {
		ct, name string
		want     Format
		ok       bool
	}{
		{"application/vnd.openxmlformats-officedocument.wordprocessingml.document; charset=UTF-8", "x", DOCX, true},
		{"application/vnd.oasis.opendocument.spreadsheet", "", ODS, true},
		{"application/octet-stream", "Deck.PPTX", PPTX, true},
		{"", "notes.odt", ODT, true},
		{"text/plain", "a.txt", "", false},
		{"application/pdf", "cv.pdf", "", false},
	}
	for _, tt := range tests {
		got, ok := Detect(tt.ct, tt.name)
		if got != tt.want || ok != tt.ok {
			t.Errorf("Detect(%q, %q) = %q, %v; want %q, %v", tt.ct, tt.name, got, ok, tt.want, tt.ok)
		}
	}
}

func TestExtractDOCX(t *testing.T) {
	data := makeZip(t, map[string]string{
		"word/header1.xml": `<w:hdr ` + wNS + `><w:p><w:r><w:t>Jane Doe · jane@example.com</w:t></w:r></w:p></w:hdr>`,
		"word/document.xml": `<w:document ` + wNS + `><w:body>
			<w:p><w:pPr><w:pStyle w:val="Title"/></w:pPr><w:r><w:t>Curriculum Vitae</w:t></w:r></w:p>
			<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Experience</w:t></w:r></w:p>
			<w:p><w:r><w:t xml:space="preserve">Senior </w:t></w:r><w:r><w:t>Engineer</w:t></w:r><w:r><w:tab/><w:t>2020</w:t></w:r></w:p>
			<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/></w:numPr></w:pPr><w:r><w:t>Led the platform team</w:t></w:r></w:p>
			<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Skill</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Go</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
			<w:p><w:r><w:delText>deleted</w:delText><w:t>After table</w:t></w:r></w:p>
		</w:body></w:document>`,
	})
	text, truncated, err := Extract(data, DOCX, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if truncated {
		t.Error("unexpected truncation")
	}
	for _, want := range []string{
		"Jane Doe · jane@example.com\n",
		"# Curriculum Vitae\n",
		"## Experience\n",
		"Senior Engineer\t2020\n",
		"- Led the platform team\n",
		"Skill | Go |",
		"After table\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "deleted") {
		t.Errorf("tracked-deletion text leaked into output:\n%s", text)
	}
	if strings.Index(text, "Jane Doe") > strings.Index(text, "Curriculum") {
		t.Error("header should come before the body")
	}
}

func TestExtractXLSX(t *testing.T) {
	ns := `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	data := makeZip(t, map[string]string{
		"xl/workbook.xml": `<workbook ` + ns + `><sheets>
			<sheet name="Budget" sheetId="1" r:id="rId1"/><sheet name="Notes" sheetId="2" r:id="rId2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
			<Relationship Id="rId1" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Target="/xl/worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml": `<sst ` + ns + `><si><t>Item</t></si><si><t>Cost</t></si><si><r><t>Ser</t></r><r><t>vers</t></r></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet ` + ns + `><sheetData>
			<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
			<row r="2"><c r="A2" t="s"><v>2</v></c><c r="B2"><f>SUM(1,2)</f><v>1200</v></c></row>
			<row r="3"></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<worksheet ` + ns + `><sheetData>
			<row r="1"><c r="A1" t="inlineStr"><is><t>Inline note</t></is></c></row></sheetData></worksheet>`,
	})
	text, _, err := Extract(data, XLSX, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Sheet: Budget\n", "Item\tCost\n", "Servers\t1200\n", "## Sheet: Notes\n", "Inline note\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "SUM") {
		t.Errorf("formula leaked into output:\n%s", text)
	}
}

func TestExtractPPTXOrdersSlidesNumerically(t *testing.T) {
	slide := func(s string) string {
		return `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>` + s + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
	}
	data := makeZip(t, map[string]string{
		"ppt/slides/slide10.xml":           slide("Tenth"),
		"ppt/slides/slide2.xml":            slide("Second"),
		"ppt/slides/slide1.xml":            slide("First"),
		"ppt/slides/_rels/slide1.xml.rels": `<Relationships/>`,
	})
	text, _, err := Extract(data, PPTX, 10000)
	if err != nil {
		t.Fatal(err)
	}
	i1, i2, i10 := strings.Index(text, "First"), strings.Index(text, "Second"), strings.Index(text, "Tenth")
	if i1 < 0 || i2 < 0 || i10 < 0 || i1 > i2 || i2 > i10 {
		t.Errorf("slides out of order:\n%s", text)
	}
	if !strings.Contains(text, "## Slide 3\nTenth") {
		t.Errorf("want slide headers numbered by position:\n%s", text)
	}
}

func TestExtractODT(t *testing.T) {
	data := makeZip(t, map[string]string{
		"content.xml": `<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"><office:body><office:text>
			<text:h text:outline-level="1">Profile</text:h>
			<text:p>Hello<text:s text:c="2"/>world<text:tab/>!</text:p>
			<text:list><text:list-item><text:p>Item one</text:p></text:list-item></text:list>
			<table:table table:name="Table1"><table:table-row><table:table-cell><text:p>A</text:p></table:table-cell><table:table-cell><text:p>B</text:p></table:table-cell></table:table-row></table:table>
		</office:text></office:body></office:document-content>`,
	})
	text, _, err := Extract(data, ODT, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Profile\n", "Hello  world\t!\n", "- Item one\n", "A\tB\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Table1") {
		t.Errorf("text documents should not get table-name headers:\n%s", text)
	}
}

func TestExtractODSSheetHeaders(t *testing.T) {
	data := makeZip(t, map[string]string{
		"content.xml": `<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"><office:body><office:spreadsheet>
			<table:table table:name="Q1"><table:table-row><table:table-cell><text:p>Revenue</text:p></table:table-cell><table:table-cell><text:p>10</text:p></table:table-cell></table:table-row></table:table>
		</office:spreadsheet></office:body></office:document-content>`,
	})
	text, _, err := Extract(data, ODS, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "## Sheet: Q1\nRevenue\t10\n") {
		t.Errorf("unexpected output:\n%s", text)
	}
}

func TestExtractTruncates(t *testing.T) {
	var body strings.Builder
	for range 200 {
		body.WriteString(`<w:p><w:r><w:t>0123456789</w:t></w:r></w:p>`)
	}
	data := makeZip(t, map[string]string{
		"word/document.xml": `<w:document ` + wNS + `><w:body>` + body.String() + `</w:body></w:document>`,
	})
	text, truncated, err := Extract(data, DOCX, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Error("want truncated = true")
	}
	if n := len([]rune(text)); n > 101 { // 100 chars plus the trailing newline
		t.Errorf("output has %d runes, want <= 101", n)
	}
}

func TestExtractRejectsBadInput(t *testing.T) {
	if _, _, err := Extract([]byte("not a zip"), DOCX, 100); err == nil {
		t.Error("want error for non-zip input")
	}
	if _, _, err := Extract(makeZip(t, map[string]string{"x.txt": "y"}), DOCX, 100); err == nil {
		t.Error("want error for zip without word/document.xml")
	}
}

// rootRels names the main document part the way _rels/.rels does in a real package.
func rootRels(relType, target string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>
  <Relationship Id="rId1" Type="` + relType + `" Target="` + target + `"/>
</Relationships>`
}

const (
	transitionalOfficeDocument = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument"
	strictOfficeDocument       = "http://purl.oclc.org/ooxml/officeDocument/relationships/officeDocument"
)

// Word Online and some converters store the body as word/document2.xml; the name is only
// found through _rels/.rels.
func TestExtractDOCXMainPartFromRelationships(t *testing.T) {
	body := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>Royal Air Force</w:t></w:r></w:p></w:body></w:document>`
	for name, rels := range map[string]string{
		"relative target":    rootRels(transitionalOfficeDocument, "word/document2.xml"),
		"absolute target":    rootRels(transitionalOfficeDocument, "/word/document2.xml"),
		"strict OOXML types": rootRels(strictOfficeDocument, "word/document2.xml"),
	} {
		t.Run(name, func(t *testing.T) {
			data := makeZip(t, map[string]string{
				"_rels/.rels":        rels,
				"word/document2.xml": body,
			})
			text, _, err := Extract(data, DOCX, 1000)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if !strings.Contains(text, "Royal Air Force") {
				t.Errorf("text = %q, want the body of word/document2.xml", text)
			}
		})
	}
}

func TestExtractFallsBackWhenRelationshipsAreUnusable(t *testing.T) {
	body := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>fallback body</w:t></w:r></w:p></w:body></w:document>`
	for name, rels := range map[string]string{
		"malformed":      "<Relationships",
		"missing target": rootRels(transitionalOfficeDocument, "word/nothing-here.xml"),
		// An external relationship whose target happens to exist inside the package must
		// still be skipped.
		"external mode": rootRels(transitionalOfficeDocument, `word/decoy.xml" TargetMode="External`),
	} {
		t.Run(name, func(t *testing.T) {
			data := makeZip(t, map[string]string{
				"_rels/.rels":       rels,
				"word/document.xml": body,
				"word/decoy.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>decoy</w:t></w:r></w:p></w:body></w:document>`,
			})
			text, _, err := Extract(data, DOCX, 1000)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if !strings.Contains(text, "fallback body") || strings.Contains(text, "decoy") {
				t.Errorf("text = %q, want word/document.xml only", text)
			}
		})
	}
}

func TestExtractXLSXWorkbookFromRelationships(t *testing.T) {
	data := makeZip(t, map[string]string{
		"_rels/.rels": rootRels(transitionalOfficeDocument, "xl/workbook2.xml"),
		"xl/workbook2.xml": `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"
 xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets><sheet name="Budget" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook2.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/data.xml"/>
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="strings.xml"/>
</Relationships>`,
		"xl/strings.xml": `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Total</t></si></sst>`,
		"xl/worksheets/data.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1"><v>42</v></c></row></sheetData></worksheet>`,
	})
	text, _, err := Extract(data, XLSX, 1000)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	for _, want := range []string{"## Sheet: Budget", "Total\t42"} {
		if !strings.Contains(text, want) {
			t.Errorf("text = %q, missing %q", text, want)
		}
	}
}

// A workbook saved under a .docx name must fail as before rather than extract as an empty
// Word document.
func TestExtractDOCXRejectsOtherFormats(t *testing.T) {
	data := makeZip(t, map[string]string{
		"_rels/.rels": rootRels(transitionalOfficeDocument, "xl/workbook.xml"),
		"xl/workbook.xml": `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<sheets><sheet name="S" sheetId="1"/></sheets></workbook>`,
	})
	if text, _, err := Extract(data, DOCX, 1000); err == nil {
		t.Errorf("Extract = %q, nil; want an error for a spreadsheet read as DOCX", text)
	}
}
