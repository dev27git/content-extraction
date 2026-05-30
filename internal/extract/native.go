package extract

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/hex"
	"encoding/xml"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	ledongpdf "github.com/ledongthuc/pdf"
	"go.opentelemetry.io/otel"
)

const maxNativeReadBytes = 8 * 1024 * 1024

func ExtractNative(ctx context.Context, req Request) (string, TikaMetadata, bool) {
	_, span := otel.Tracer("extract").Start(ctx, "extract.native.bounded")
	defer span.End()

	ext := strings.ToLower(filepath.Ext(req.FileName))
	switch ext {
	case ".docx", ".docm", ".xlsx", ".xlsm", ".pptx", ".pptm":
		text, meta, err := extractOOXML(req.Data, ext)
		return text, meta, err == nil
	case ".pdf":
		text, meta, highConfidence := extractPDF(req.Data)
		return text, meta, highConfidence
	default:
		if LooksTextual(req.Data) {
			return string(req.Data), TikaMetadata{}, true
		}
		return ExtractPrintableStrings(req.Data), TikaMetadata{}, false
	}
}

func extractOOXML(data []byte, ext string) (string, TikaMetadata, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", nil, err
	}
	if ext == ".xlsx" || ext == ".xlsm" {
		return extractXLSX(reader)
	}
	if ext == ".docx" || ext == ".docm" {
		return extractDOCX(reader)
	}

	var parts []string
	meta := TikaMetadata{}
	for _, file := range reader.File {
		name := strings.ToLower(file.Name)
		switch {
		case isOOXMLContentPart(name, ext):
			if text := readZipXMLText(file); text != "" {
				parts = append(parts, text)
			}
		case strings.HasPrefix(name, "docprops/"):
			mergeMetadata(meta, readZipXMLMetadata(file))
		case strings.Contains(name, "msip") || strings.Contains(name, "sensitivity"):
			if text := readZipXMLText(file); text != "" {
				meta[file.Name] = append(meta[file.Name], SplitLines(text)...)
			}
		}
	}

	return strings.Join(parts, "\n"), meta, nil
}

func extractXLSX(reader *zip.Reader) (string, TikaMetadata, error) {
	meta := TikaMetadata{}
	sharedStrings := []string{}
	var sheets []*zip.File

	for _, file := range reader.File {
		name := strings.ToLower(file.Name)
		switch {
		case name == "xl/sharedstrings.xml":
			body, err := readZipFile(file)
			if err != nil {
				return "", nil, err
			}
			sharedStrings = parseXLSXSharedStrings(body)
		case strings.HasPrefix(name, "xl/worksheets/") && strings.HasSuffix(name, ".xml"):
			sheets = append(sheets, file)
		case strings.HasPrefix(name, "docprops/"):
			mergeMetadata(meta, readZipXMLMetadata(file))
		}
	}

	sort.Slice(sheets, func(i, j int) bool {
		return sheetNumber(sheets[i].Name) < sheetNumber(sheets[j].Name)
	})

	var lines []string
	for _, sheet := range sheets {
		body, err := readZipFile(sheet)
		if err != nil {
			return "", nil, err
		}
		rows := parseXLSXRows(body, sharedStrings)
		for _, row := range rows {
			lineCells := trimTrailingEmptyCells(row)
			if len(compactCells(lineCells)) == 0 {
				continue
			}
			lines = append(lines, strings.Join(lineCells, "\t"))
			mergeXLSXRowMetadata(meta, lineCells)
		}
	}

	return strings.Join(lines, "\n"), meta, nil
}

func extractDOCX(reader *zip.Reader) (string, TikaMetadata, error) {
	meta := TikaMetadata{}
	var contentParts []*zip.File

	for _, file := range reader.File {
		name := strings.ToLower(file.Name)
		switch {
		case isDOCXTextPart(name):
			contentParts = append(contentParts, file)
		case strings.HasPrefix(name, "docprops/"):
			mergeMetadata(meta, readZipXMLMetadata(file))
		case strings.Contains(name, "msip") || strings.Contains(name, "sensitivity"):
			if text := readZipXMLText(file); text != "" {
				meta[file.Name] = append(meta[file.Name], SplitLines(text)...)
			}
		}
	}

	sort.Slice(contentParts, func(i, j int) bool {
		return docxPartRank(contentParts[i].Name) < docxPartRank(contentParts[j].Name)
	})

	var lines []string
	for _, part := range contentParts {
		body, err := readZipFile(part)
		if err != nil {
			return "", nil, err
		}
		lines = append(lines, parseDOCXLines(body)...)
	}

	return strings.Join(lines, "\n"), meta, nil
}

func isDOCXTextPart(name string) bool {
	if strings.Contains(name, "/_rels/") || strings.HasSuffix(name, ".rels") {
		return false
	}
	if name == "word/document.xml" {
		return true
	}
	return strings.HasPrefix(name, "word/") && strings.HasSuffix(name, ".xml") &&
		(strings.HasPrefix(name, "word/header") ||
			strings.HasPrefix(name, "word/footer") ||
			strings.HasPrefix(name, "word/footnotes") ||
			strings.HasPrefix(name, "word/endnotes") ||
			strings.HasPrefix(name, "word/comments"))
}

func docxPartRank(path string) int {
	name := strings.ToLower(path)
	switch {
	case name == "word/document.xml":
		return 0
	case strings.HasPrefix(name, "word/header"):
		return 10 + trailingNumber(name)
	case strings.HasPrefix(name, "word/footer"):
		return 20 + trailingNumber(name)
	case strings.HasPrefix(name, "word/footnotes"):
		return 30
	case strings.HasPrefix(name, "word/endnotes"):
		return 40
	case strings.HasPrefix(name, "word/comments"):
		return 50
	default:
		return 100
	}
}

func trailingNumber(path string) int {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	for i := len(base) - 1; i >= 0; i-- {
		if base[i] < '0' || base[i] > '9' {
			if i == len(base)-1 {
				return 0
			}
			value, err := strconv.Atoi(base[i+1:])
			if err != nil {
				return 0
			}
			return value
		}
	}
	value, err := strconv.Atoi(base)
	if err != nil {
		return 0
	}
	return value
}

func parseDOCXLines(data []byte) []string {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var lines []string
	var paragraph strings.Builder
	var rowCells []string
	var cellParagraphs []string
	tableDepth := 0
	inParagraph := false
	inRow := false
	inCell := false
	captureText := false

	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch typed := token.(type) {
		case xml.StartElement:
			switch typed.Name.Local {
			case "tbl":
				tableDepth++
			case "tr":
				if tableDepth > 0 && !inRow {
					inRow = true
					rowCells = nil
				}
			case "tc":
				if inRow && !inCell {
					inCell = true
					cellParagraphs = nil
				}
			case "p":
				inParagraph = true
				paragraph.Reset()
			case "t":
				if inParagraph {
					captureText = true
				}
			case "tab":
				if inParagraph {
					paragraph.WriteByte('\t')
				}
			case "br", "cr":
				if inParagraph {
					paragraph.WriteByte(' ')
				}
			}
		case xml.EndElement:
			switch typed.Name.Local {
			case "t":
				captureText = false
			case "p":
				text := normalizeDOCXText(paragraph.String())
				if text != "" {
					if tableDepth > 0 && inCell {
						cellParagraphs = append(cellParagraphs, text)
					} else {
						lines = append(lines, text)
					}
				}
				inParagraph = false
				captureText = false
			case "tc":
				if inCell {
					rowCells = append(rowCells, strings.Join(cellParagraphs, " "))
					inCell = false
				}
			case "tr":
				if inRow {
					lineCells := trimTrailingEmptyCells(rowCells)
					if len(compactCells(lineCells)) > 0 {
						lines = append(lines, strings.Join(lineCells, "\t"))
					}
					inRow = false
				}
			case "tbl":
				if tableDepth > 0 {
					tableDepth--
				}
			}
		case xml.CharData:
			if captureText {
				paragraph.WriteString(string(typed))
			}
		}
	}

	return lines
}

func normalizeDOCXText(text string) string {
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.NewReplacer("\u00a0", " ", "\u200b", "").Replace(text)
	parts := strings.Split(text, "\t")
	for i, part := range parts {
		parts[i] = strings.Join(strings.Fields(part), " ")
	}
	return strings.TrimSpace(strings.Join(parts, "\t"))
}

func sheetNumber(path string) int {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	base = strings.TrimPrefix(base, "sheet")
	value, err := strconv.Atoi(base)
	if err != nil {
		return 0
	}
	return value
}

func parseXLSXSharedStrings(data []byte) []string {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var values []string
	var current strings.Builder
	inSI := false
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch typed := token.(type) {
		case xml.StartElement:
			if typed.Name.Local == "si" {
				inSI = true
				current.Reset()
			}
		case xml.EndElement:
			if typed.Name.Local == "si" && inSI {
				values = append(values, strings.TrimSpace(current.String()))
				inSI = false
			}
		case xml.CharData:
			if inSI {
				current.WriteString(string(typed))
			}
		}
	}
	return values
}

func parseXLSXRows(data []byte, sharedStrings []string) [][]string {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var rows [][]string
	var row []string
	var cell xlsxCell
	var text strings.Builder
	inRow := false
	inCell := false
	captureText := false

	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch typed := token.(type) {
		case xml.StartElement:
			switch typed.Name.Local {
			case "row":
				inRow = true
				row = nil
			case "c":
				if !inRow {
					continue
				}
				inCell = true
				cell = xlsxCell{}
				text.Reset()
				for _, attr := range typed.Attr {
					switch attr.Name.Local {
					case "r":
						cell.ref = attr.Value
					case "t":
						cell.kind = attr.Value
					}
				}
			case "v", "t":
				if inCell {
					captureText = true
					text.Reset()
				}
			}
		case xml.EndElement:
			switch typed.Name.Local {
			case "v", "t":
				if inCell && captureText {
					cell.raw = text.String()
					captureText = false
				}
			case "c":
				if inCell {
					row = setCellValue(row, cell.columnIndex(), cell.value(sharedStrings))
					inCell = false
				}
			case "row":
				if inRow {
					rows = append(rows, row)
					inRow = false
				}
			}
		case xml.CharData:
			if captureText {
				text.WriteString(string(typed))
			}
		}
	}

	return rows
}

type xlsxCell struct {
	ref  string
	kind string
	raw  string
}

func (c xlsxCell) columnIndex() int {
	column := 0
	for _, r := range c.ref {
		if r < 'A' || r > 'Z' {
			break
		}
		column = column*26 + int(r-'A'+1)
	}
	if column == 0 {
		return 0
	}
	return column - 1
}

func (c xlsxCell) value(sharedStrings []string) string {
	raw := strings.TrimSpace(c.raw)
	if raw == "" {
		return ""
	}
	if c.kind == "s" {
		index, err := strconv.Atoi(raw)
		if err == nil && index >= 0 && index < len(sharedStrings) {
			return sharedStrings[index]
		}
	}
	return raw
}

func setCellValue(row []string, index int, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return row
	}
	for len(row) <= index {
		row = append(row, "")
	}
	row[index] = value
	return row
}

func compactCells(cells []string) []string {
	compacted := make([]string, 0, len(cells))
	for _, cell := range cells {
		cell = strings.TrimSpace(cell)
		if cell != "" {
			compacted = append(compacted, cell)
		}
	}
	return compacted
}

func trimTrailingEmptyCells(cells []string) []string {
	end := len(cells)
	for end > 0 && strings.TrimSpace(cells[end-1]) == "" {
		end--
	}
	trimmed := make([]string, end)
	for i := 0; i < end; i++ {
		trimmed[i] = strings.TrimSpace(cells[i])
	}
	return trimmed
}

func mergeXLSXRowMetadata(meta TikaMetadata, cells []string) {
	if len(cells) < 3 {
		return
	}
	key := strings.TrimSpace(cells[1])
	value := strings.TrimSpace(cells[2])
	if key == "" || value == "" {
		return
	}
	keyLower := strings.ToLower(key)
	if strings.Contains(keyLower, "msip") ||
		strings.Contains(keyLower, "sensitivity") ||
		strings.Contains(keyLower, "classification") ||
		strings.Contains(keyLower, "category") {
		meta[key] = append(meta[key], value)
	}
}

func isOOXMLContentPart(name, ext string) bool {
	if strings.Contains(name, "/_rels/") || strings.HasSuffix(name, ".rels") {
		return false
	}
	switch ext {
	case ".docx", ".docm":
		return strings.HasPrefix(name, "word/") && strings.HasSuffix(name, ".xml") &&
			(strings.Contains(name, "document") || strings.Contains(name, "header") ||
				strings.Contains(name, "footer") || strings.Contains(name, "footnotes") ||
				strings.Contains(name, "endnotes") || strings.Contains(name, "comments"))
	case ".xlsx", ".xlsm":
		return strings.HasPrefix(name, "xl/sharedstrings") ||
			(strings.HasPrefix(name, "xl/worksheets/") && strings.HasSuffix(name, ".xml"))
	case ".pptx", ".pptm":
		return strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml")
	default:
		return false
	}
}

func readZipXMLText(file *zip.File) string {
	body, err := readZipFile(file)
	if err != nil {
		return ""
	}
	return XMLText(body)
}

func readZipXMLMetadata(file *zip.File) TikaMetadata {
	body, err := readZipFile(file)
	if err != nil {
		return nil
	}
	return XMLMetadata(body)
}

func readZipFile(file *zip.File) ([]byte, error) {
	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxNativeReadBytes))
}

func XMLText(data []byte) string {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var values []string
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		charData, ok := token.(xml.CharData)
		if !ok {
			continue
		}
		value := strings.TrimSpace(string(charData))
		if value != "" {
			values = append(values, value)
		}
	}
	return strings.Join(values, "\n")
}

func XMLMetadata(data []byte) TikaMetadata {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	meta := TikaMetadata{}
	var stack []xml.StartElement
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch typed := token.(type) {
		case xml.StartElement:
			stack = append(stack, typed)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			value := strings.TrimSpace(string(typed))
			if value == "" || len(stack) == 0 {
				continue
			}
			key := stack[len(stack)-1].Name.Local
			for _, attr := range stack[len(stack)-1].Attr {
				if attr.Name.Local == "name" && strings.TrimSpace(attr.Value) != "" {
					key = attr.Value
					break
				}
			}
			meta[key] = append(meta[key], value)
		}
	}
	return meta
}

func extractPDF(data []byte) (string, TikaMetadata, bool) {
	meta := pdfMetadata(data)

	text := extractPDFWithLibrary(data)
	if text != "" {
		return text, meta, true
	}

	text = extractPDFTextStreams(data)
	if text != "" {
		return text, meta, true
	}

	text = pdfLiteralStrings(data)
	if text != "" {
		return text, meta, true
	}
	return "", meta, false
}

func extractPDFWithLibrary(data []byte) string {
	reader, err := ledongpdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return ""
	}

	lines := extractPDFDecodedRows(reader)

	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if text == "" {
		plain, err := reader.GetPlainText()
		if err != nil {
			return ""
		}
		var out bytes.Buffer
		if _, err := out.ReadFrom(io.LimitReader(plain, maxNativeReadBytes)); err != nil {
			return ""
		}
		text = strings.TrimSpace(out.String())
	}
	if text == "" || !looksHumanTextSample(text) {
		return ""
	}
	return text
}

func extractPDFDecodedRows(reader *ledongpdf.Reader) []string {
	var lines []string
	for pageIndex := 1; pageIndex <= reader.NumPage(); pageIndex++ {
		page := reader.Page(pageIndex)
		if page.V.IsNull() || page.V.Key("Contents").Kind() == ledongpdf.Null {
			continue
		}
		rows, err := page.GetTextByRow()
		if err != nil {
			continue
		}
		for _, row := range rows {
			if line := joinPDFDecodedRow(row.Content); line != "" {
				lines = append(lines, line)
			}
		}
	}
	return reconstructPDFTableLines(lines)
}

func joinPDFDecodedRow(row []ledongpdf.Text) string {
	if len(row) == 0 {
		return ""
	}
	var parts []string
	for _, text := range row {
		part := strings.TrimSpace(text.S)
		if part == "" {
			continue
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

func reconstructPDFTableLines(lines []string) []string {
	var out []string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		chunkSize := inferRepeatedPDFRowWidth(fields)
		if chunkSize == 0 {
			out = append(out, strings.Join(fields, " "))
			continue
		}
		for start := 0; start < len(fields); start += chunkSize {
			end := min(start+chunkSize, len(fields))
			out = append(out, strings.Join(fields[start:end], " "))
		}
	}
	return out
}

func inferRepeatedPDFRowWidth(fields []string) int {
	for _, size := range []int{6, 5} {
		if len(fields) >= size*2 && looksLikePDFTableRow(fields[size:size*2], size) {
			return size
		}
	}
	return 0
}

func looksLikePDFTableRow(fields []string, size int) bool {
	if len(fields) < size {
		return false
	}
	switch size {
	case 6:
		return looksSSN(fields[0]) && len(fields[1]) <= 2
	case 5:
		return looksAddressStart(fields[0]) || strings.Contains(fields[0], "@") || looksCardType(fields[1])
	default:
		return false
	}
}

func looksSSN(value string) bool {
	if len(value) != 11 {
		return false
	}
	for i, r := range value {
		if i == 3 || i == 6 {
			if r != '-' {
				return false
			}
			continue
		}
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func looksAddressStart(value string) bool {
	for _, r := range value {
		return unicode.IsDigit(r)
	}
	return false
}

func looksCardType(value string) bool {
	return value == "m" || value == "v" || value == "a" || value == "d"
}

func pdfMetadata(data []byte) TikaMetadata {
	meta := TikaMetadata{}
	for _, key := range []string{"Title", "Subject", "Keywords", "Author", "Creator", "Producer", "MSIP_Label_Name", "Sensitivity"} {
		if value := pdfNameValue(data, key); value != "" {
			meta[key] = []string{value}
		}
	}

	for _, xmp := range pdfXMLMetadata(data) {
		mergeMetadata(meta, XMLMetadata([]byte(xmp)))
	}
	return meta
}

func extractPDFTextStreams(data []byte) string {
	limit := min(len(data), maxNativeReadBytes)
	var values []string
	offset := 0
	for offset < limit {
		streamIdx := bytes.Index(data[offset:limit], []byte("stream"))
		if streamIdx < 0 {
			break
		}
		streamStartMarker := offset + streamIdx
		streamBodyStart := streamStartMarker + len("stream")
		if streamBodyStart < limit && data[streamBodyStart] == '\r' {
			streamBodyStart++
		}
		if streamBodyStart < limit && data[streamBodyStart] == '\n' {
			streamBodyStart++
		}

		endRel := bytes.Index(data[streamBodyStart:limit], []byte("endstream"))
		if endRel < 0 {
			break
		}
		streamEnd := streamBodyStart + endRel
		streamBody := bytes.TrimRight(data[streamBodyStart:streamEnd], "\r\n")

		dict := pdfStreamDictionary(data[:streamStartMarker])
		decoded, ok := decodePDFStream(dict, streamBody)
		if ok && isPDFTextStream(decoded) {
			if text := parsePDFContentText(decoded); text != "" {
				values = append(values, text)
			}
		}
		offset = streamEnd + len("endstream")
	}
	return strings.Join(values, "\n")
}

func pdfStreamDictionary(prefix []byte) []byte {
	end := bytes.LastIndex(prefix, []byte(">>"))
	if end < 0 {
		return nil
	}
	start := bytes.LastIndex(prefix[:end], []byte("<<"))
	if start < 0 {
		return nil
	}
	return prefix[start : end+2]
}

func decodePDFStream(dict, body []byte) ([]byte, bool) {
	if len(body) == 0 {
		return nil, false
	}
	if bytes.Contains(dict, []byte("/FlateDecode")) || bytes.Contains(dict, []byte("/Fl")) {
		reader, err := zlib.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, false
		}
		defer reader.Close()
		decoded, err := io.ReadAll(io.LimitReader(reader, maxNativeReadBytes))
		return decoded, err == nil
	}
	if bytes.Contains(body, []byte(" BT")) || bytes.Contains(body, []byte("BT\n")) || bytes.Contains(body, []byte("Tj")) || bytes.Contains(body, []byte("TJ")) {
		return body, true
	}
	return nil, false
}

func isPDFTextStream(data []byte) bool {
	return bytes.Contains(data, []byte("BT")) &&
		(bytes.Contains(data, []byte("Tj")) || bytes.Contains(data, []byte("TJ")) ||
			bytes.Contains(data, []byte("'")) || bytes.Contains(data, []byte("\"")))
}

func parsePDFContentText(data []byte) string {
	var values []string
	inTextObject := false
	for i := 0; i < len(data); i++ {
		if hasPDFOperatorAt(data, i, "BT") {
			inTextObject = true
			i++
			continue
		}
		if hasPDFOperatorAt(data, i, "ET") {
			inTextObject = false
			i++
			continue
		}
		if !inTextObject {
			continue
		}

		switch data[i] {
		case '(':
			value, next := readPDFLiteral(data, i+1, len(data))
			i = next
			if looksHumanText(value) {
				values = append(values, value)
			}
		case '<':
			if i+1 < len(data) && data[i+1] == '<' {
				continue
			}
			value, next := readPDFHexString(data, i+1, len(data))
			i = next
			if looksHumanText(value) {
				values = append(values, value)
			}
		}
	}
	return strings.Join(values, "\n")
}

func hasPDFOperatorAt(data []byte, idx int, operator string) bool {
	if idx+len(operator) > len(data) || string(data[idx:idx+len(operator)]) != operator {
		return false
	}
	beforeOK := idx == 0 || isPDFDelimiter(data[idx-1])
	after := idx + len(operator)
	afterOK := after == len(data) || isPDFDelimiter(data[after])
	return beforeOK && afterOK
}

func isPDFDelimiter(b byte) bool {
	return unicode.IsSpace(rune(b)) || strings.ContainsRune("[]<>()/{}", rune(b))
}

func pdfXMLMetadata(data []byte) []string {
	var values []string
	limit := min(len(data), maxNativeReadBytes)
	offset := 0
	for offset < limit {
		startRel := bytes.Index(data[offset:limit], []byte("<?xpacket"))
		if startRel < 0 {
			startRel = bytes.Index(data[offset:limit], []byte("<x:xmpmeta"))
		}
		if startRel < 0 {
			break
		}
		start := offset + startRel
		endRel := bytes.Index(data[start:limit], []byte("</x:xmpmeta>"))
		if endRel < 0 {
			break
		}
		end := start + endRel + len("</x:xmpmeta>")
		values = append(values, string(data[start:end]))
		offset = end
	}
	return values
}

func pdfNameValue(data []byte, name string) string {
	marker := []byte("/" + name)
	idx := bytes.Index(data, marker)
	if idx < 0 {
		return ""
	}
	return readPDFLiteralAfter(data[idx+len(marker):])
}

func pdfLiteralStrings(data []byte) string {
	limit := min(len(data), maxNativeReadBytes)
	var values []string
	for i := 0; i < limit; i++ {
		switch data[i] {
		case '(':
			value, next := readPDFLiteral(data, i+1, limit)
			i = next
			if looksHumanText(value) {
				values = append(values, value)
			}
		case '<':
			if i+1 < limit && data[i+1] == '<' {
				continue
			}
			value, next := readPDFHexString(data, i+1, limit)
			i = next
			if looksHumanText(value) {
				values = append(values, value)
			}
		}
	}
	return strings.Join(values, "\n")
}

func readPDFLiteralAfter(data []byte) string {
	for i, b := range data {
		if unicode.IsSpace(rune(b)) {
			continue
		}
		if b == '(' {
			value, _ := readPDFLiteral(data, i+1, len(data))
			return value
		}
		if b == '<' {
			value, _ := readPDFHexString(data, i+1, len(data))
			return value
		}
		break
	}
	return ""
}

func readPDFLiteral(data []byte, start, limit int) (string, int) {
	var out strings.Builder
	escaped := false
	depth := 1
	for i := start; i < limit; i++ {
		b := data[i]
		if escaped {
			switch b {
			case 'n':
				out.WriteByte('\n')
			case 'r':
				out.WriteByte('\r')
			case 't':
				out.WriteByte('\t')
			default:
				out.WriteByte(b)
			}
			escaped = false
			continue
		}
		switch b {
		case '\\':
			escaped = true
		case '(':
			depth++
			out.WriteByte(b)
		case ')':
			depth--
			if depth == 0 {
				return strings.TrimSpace(out.String()), i
			}
			out.WriteByte(b)
		default:
			out.WriteByte(b)
		}
	}
	return strings.TrimSpace(out.String()), limit
}

func readPDFHexString(data []byte, start, limit int) (string, int) {
	var hexBytes []byte
	for i := start; i < limit; i++ {
		if data[i] == '>' {
			if len(hexBytes)%2 == 1 {
				hexBytes = append(hexBytes, '0')
			}
			decoded := make([]byte, hex.DecodedLen(len(hexBytes)))
			n, err := hex.Decode(decoded, hexBytes)
			if err != nil {
				return "", i
			}
			return strings.TrimSpace(decodePDFTextBytes(decoded[:n])), i
		}
		if !unicode.IsSpace(rune(data[i])) {
			hexBytes = append(hexBytes, data[i])
		}
	}
	return "", limit
}

func decodePDFTextBytes(data []byte) string {
	if len(data) >= 2 && data[0] == 0xfe && data[1] == 0xff {
		var out strings.Builder
		for i := 2; i+1 < len(data); i += 2 {
			r := rune(data[i])<<8 | rune(data[i+1])
			if r != 0 {
				out.WriteRune(r)
			}
		}
		return out.String()
	}
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xfe {
		var out strings.Builder
		for i := 2; i+1 < len(data); i += 2 {
			r := rune(data[i+1])<<8 | rune(data[i])
			if r != 0 {
				out.WriteRune(r)
			}
		}
		return out.String()
	}
	if likelyUTF16BE(data) {
		var out strings.Builder
		for i := 0; i+1 < len(data); i += 2 {
			r := rune(data[i])<<8 | rune(data[i+1])
			if r != 0 {
				out.WriteRune(r)
			}
		}
		return out.String()
	}
	return string(data)
}

func likelyUTF16BE(data []byte) bool {
	if len(data) < 4 || len(data)%2 != 0 {
		return false
	}
	zeros := 0
	for i := 0; i < len(data); i += 2 {
		if data[i] == 0 {
			zeros++
		}
	}
	return zeros >= len(data)/4
}

func ExtractPrintableStrings(data []byte) string {
	limit := min(len(data), maxNativeReadBytes)
	var values []string
	var current strings.Builder
	flush := func() {
		if current.Len() >= 4 {
			values = append(values, strings.TrimSpace(current.String()))
		}
		current.Reset()
	}
	for _, b := range data[:limit] {
		if b >= 32 && b <= 126 || b == '\t' {
			current.WriteByte(b)
			continue
		}
		flush()
	}
	flush()
	return strings.Join(values, "\n")
}

func looksHumanText(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) < 2 {
		return false
	}
	printable := 0
	total := 0
	replacement := 0
	for _, r := range value {
		total++
		if r == unicode.ReplacementChar {
			replacement++
		}
		if unicode.IsPrint(r) || unicode.IsSpace(r) {
			printable++
		}
	}
	if total == 0 {
		return false
	}
	return printable == total && replacement == 0 && !looksLikeCompressedNoise(value)
}

func looksHumanTextSample(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	runes := []rune(value)
	if len(runes) > 4096 {
		runes = runes[:4096]
	}
	printable := 0
	lettersOrDigits := 0
	replacement := 0
	for _, r := range runes {
		if unicode.IsPrint(r) || unicode.IsSpace(r) {
			printable++
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			lettersOrDigits++
		}
		if r == unicode.ReplacementChar {
			replacement++
		}
	}
	total := len(runes)
	return total > 0 &&
		float64(printable)/float64(total) > 0.95 &&
		float64(lettersOrDigits)/float64(total) > 0.25 &&
		replacement == 0
}

func looksLikeCompressedNoise(value string) bool {
	nonText := 0
	total := 0
	for _, r := range value {
		total++
		if r < 32 && !unicode.IsSpace(r) {
			nonText++
		}
	}
	return total > 0 && float64(nonText)/float64(total) > 0.05
}

func mergeMetadata(dst, src TikaMetadata) {
	if src == nil {
		return
	}
	for key, values := range src {
		dst[key] = append(dst[key], values...)
	}
}

func absFloat(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
