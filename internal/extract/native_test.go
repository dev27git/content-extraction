package extract

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"os"
	"strings"
	"testing"
)

func TestXMLTextExtractsCharacterData(t *testing.T) {
	got := XMLText([]byte(`<root><p>Hello</p><p>world</p></root>`))
	if got != "Hello\nworld" {
		t.Fatalf("XMLText() = %q, want extracted text", got)
	}
}

func TestExtractNativeOOXMLDocx(t *testing.T) {
	body := &bytes.Buffer{}
	writer := zip.NewWriter(body)
	addZipFile(t, writer, "word/document.xml", `<w:document><w:body>
		<w:p><w:r><w:t>Hello</w:t></w:r><w:r><w:t xml:space="preserve"> docx</w:t></w:r></w:p>
		<w:p><w:r><w:t>Personal</w:t></w:r><w:r><w:t xml:space="preserve"> Information</w:t></w:r></w:p>
		<w:tbl><w:tr>
			<w:tc><w:p><w:r><w:t>Full Name:</w:t></w:r></w:p></w:tc>
			<w:tc><w:p><w:r><w:t>Father</w:t></w:r><w:r><w:t>`+"\u2019"+`s</w:t></w:r><w:r><w:t xml:space="preserve"> Name:</w:t></w:r></w:p></w:tc>
		</w:tr></w:tbl>
	</w:body></w:document>`)
	addZipFile(t, writer, "docProps/core.xml", `<cp:coreProperties><dc:subject>Legal</dc:subject><cp:category>Contract</cp:category></cp:coreProperties>`)
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	text, meta, ok := ExtractNative(t.Context(), Request{FileName: "sample.docx", Data: body.Bytes()})
	want := "Hello docx\nPersonal Information\nFull Name:\tFather\u2019s Name:"
	if !ok || text != want || meta["category"][0] != "Contract" {
		t.Fatalf("ExtractNative() text=%q meta=%#v ok=%v", text, meta, ok)
	}
}

func TestExtractNativeXLSXRowsAndMSIPMetadata(t *testing.T) {
	body := &bytes.Buffer{}
	writer := zip.NewWriter(body)
	addZipFile(t, writer, "docProps/core.xml", `<cp:coreProperties><cp:category>Data Governance Audit</cp:category></cp:coreProperties>`)
	addZipFile(t, writer, "xl/worksheets/sheet1.xml", `<worksheet><sheetData>
		<row r="1"><c r="A1" t="inlineStr"><is><t>Classification Domain</t></is></c><c r="B1" t="inlineStr"><is><t>Metadata Property String</t></is></c><c r="C1" t="inlineStr"><is><t>Value Assignment Token</t></is></c></row>
		<row r="2"><c r="A2" t="inlineStr"><is><t>MIP Label Classification</t></is></c><c r="B2" t="inlineStr"><is><t>MSIP_Label_Name</t></is></c><c r="C2" t="inlineStr"><is><t>Confidential</t></is></c></row>
	</sheetData></worksheet>`)
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	text, meta, ok := ExtractNative(t.Context(), Request{FileName: "sample.xlsx", Data: body.Bytes()})
	if !ok {
		t.Fatalf("ExtractNative() ok=false")
	}
	lines := SplitLines(text)
	if len(lines) != 2 || lines[0] != "Classification Domain\tMetadata Property String\tValue Assignment Token" || lines[1] != "MIP Label Classification\tMSIP_Label_Name\tConfidential" {
		t.Fatalf("lines = %#v", lines)
	}
	if meta["category"][0] != "Data Governance Audit" || meta["MSIP_Label_Name"][0] != "Confidential" {
		t.Fatalf("meta = %#v", meta)
	}
}

func TestExtractPrintableStrings(t *testing.T) {
	got := ExtractPrintableStrings([]byte{0, 1, 'a', 'b', 'c', 'd', 0, 'e', 'f', 'g', 'h'})
	if got != "abcd\nefgh" {
		t.Fatalf("ExtractPrintableStrings() = %q", got)
	}
}

func TestExtractNativePDFDecodesFlateTextStream(t *testing.T) {
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	_, _ = writer.Write([]byte("BT /F1 12 Tf 72 720 Td (Hello PDF) Tj ET"))
	_ = writer.Close()

	pdf := append([]byte("%PDF-1.7\n1 0 obj << /Length 0 /Filter /FlateDecode >> stream\n"), compressed.Bytes()...)
	pdf = append(pdf, []byte("\nendstream\nendobj\n")...)

	text, _, ok := ExtractNative(t.Context(), Request{FileName: "sample.pdf", MIMEType: "application/pdf", Data: pdf})
	if !ok || text != "Hello PDF" {
		t.Fatalf("ExtractNative() text=%q ok=%v, want decoded PDF text", text, ok)
	}
}

func TestExtractNativePDFDoesNotReturnCompressedNoise(t *testing.T) {
	text, _, ok := ExtractNative(t.Context(), Request{FileName: "sample.pdf", MIMEType: "application/pdf", Data: []byte("%PDF-1.7\nstream\n&\x00\xff\xab\nendstream")})
	if ok || text != "" {
		t.Fatalf("ExtractNative() text=%q ok=%v, want no noisy fallback", text, ok)
	}
}

func TestExtractNativePDFSample(t *testing.T) {
	path := os.Getenv("PDF_SAMPLE")
	if path == "" {
		t.Skip("set PDF_SAMPLE to run against a local PDF")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	text, meta, ok := ExtractNative(t.Context(), Request{FileName: path, MIMEType: "application/pdf", Data: data})
	if !ok {
		t.Fatalf("ExtractNative() ok=false meta=%#v", meta)
	}
	if strings.ContainsRune(text, unicodeReplacementRune) {
		t.Fatalf("ExtractNative() returned replacement characters: %.120q", text)
	}
	t.Logf("extracted %d bytes, first line %.120q, metadata keys %d", len(text), firstLine(text), len(meta))
}

func TestExtractNativeXLSXSample(t *testing.T) {
	path := os.Getenv("XLSX_SAMPLE")
	if path == "" {
		t.Skip("set XLSX_SAMPLE to run against a local XLSX")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	text, meta, ok := ExtractNative(t.Context(), Request{FileName: path, MIMEType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Data: data})
	if !ok {
		t.Fatalf("ExtractNative() ok=false meta=%#v", meta)
	}
	lines := SplitLines(text)
	t.Logf("extracted %d lines, first lines %#v, metadata %#v", len(lines), lines[:min(len(lines), 5)], meta)
	if len(lines) < 10 {
		t.Fatalf("expected many row lines, got %d", len(lines))
	}
	if len(lines) > 20000 {
		t.Fatalf("expected row-level extraction, got suspiciously many lines: %d", len(lines))
	}
}

const unicodeReplacementRune = '\ufffd'

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

func addZipFile(t *testing.T, writer *zip.Writer, name, content string) {
	t.Helper()
	file, err := writer.Create(name)
	if err != nil {
		t.Fatalf("create zip file: %v", err)
	}
	if _, err := file.Write([]byte(content)); err != nil {
		t.Fatalf("write zip file: %v", err)
	}
}
