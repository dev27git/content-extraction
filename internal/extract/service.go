package extract

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	_ "image/jpeg"
	_ "image/png"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
)

type Service struct {
	tika        TikaExtractor
	slo         time.Duration
	useTika     bool
	tikaTimeout time.Duration
	ocrEnabled  bool
	ocrCommand  string
	ocrTimeout  time.Duration
}

type TikaExtractor interface {
	Extract(context.Context, Request) (string, TikaMetadata, error)
}

type ServiceOptions struct {
	Tika        TikaExtractor
	SLO         time.Duration
	UseTika     bool
	TikaTimeout time.Duration
	OCREnabled  bool
	OCRCommand  string
	OCRTimeout  time.Duration
}

func NewService(options ServiceOptions) *Service {
	ocrCommand := options.OCRCommand
	if ocrCommand == "" {
		ocrCommand = "tesseract"
	}
	return &Service{
		tika:        options.Tika,
		slo:         options.SLO,
		useTika:     options.UseTika,
		tikaTimeout: options.TikaTimeout,
		ocrEnabled:  options.OCREnabled,
		ocrCommand:  ocrCommand,
		ocrTimeout:  options.OCRTimeout,
	}
}

func (s *Service) Extract(ctx context.Context, req Request) (Result, error) {
	start := time.Now()
	ctx, span := otel.Tracer("extract").Start(ctx, "extract.service")
	defer span.End()

	req.MIMEType = NormalizeMIME(req.FileName, req.MIMEType, req.Data)
	source := DetectSourceCode(req.FileName, req.MIMEType, req.Data)
	span.SetAttributes(
		attribute.String("file.name", req.FileName),
		attribute.Int64("file.size", req.Size),
		attribute.String("file.mime_type", req.MIMEType),
		attribute.Bool("source_code", source.IsSourceCode),
	)

	var text string
	var tikaMeta TikaMetadata
	var ok bool
	if useNativePath(req, source) {
		_, nativeSpan := otel.Tracer("extract").Start(ctx, "extract.native")
		text = string(req.Data)
		tikaMeta = TikaMetadata{}
		nativeSpan.End()
	} else {
		if isImage(req) {
			text, ok = s.extractImageOCR(ctx, req)
			tikaMeta = TikaMetadata{}
		}
		if !ok && shouldPreferTika(req) {
			text, tikaMeta, ok = s.extractWithTika(ctx, req)
		}
		if !ok {
			text, tikaMeta, ok = ExtractNative(ctx, req)
		}
		if !ok {
			text, tikaMeta, ok = s.extractWithTika(ctx, req)
		}
		if text == "" {
			text = fallbackText(req)
		}
	}

	text = cleanExtractedText(req.FileName, text)
	lines := SplitLines(text)
	if lines == nil {
		lines = []string{}
	}
	hash := HashLines(lines)
	metadata := BuildMetadata(req, tikaMeta, source)
	duration := time.Since(start)
	sloExceeded := duration > s.slo

	span.SetAttributes(
		attribute.Int("content.lines", len(lines)),
		attribute.String("content.hash", hash),
		attribute.Int64("duration.ms", duration.Milliseconds()),
		attribute.Bool("slo.exceeded", sloExceeded),
	)

	return Result{
		Content:     lines,
		ContentHash: hash,
		Metadata:    metadata,
		SourceCode:  source,
		Duration:    duration,
		SLOExceeded: sloExceeded,
	}, nil
}

func (s *Service) extractWithTika(ctx context.Context, req Request) (string, TikaMetadata, bool) {
	if !s.useTika || s.tika == nil {
		return "", nil, false
	}
	tikaCtx := ctx
	var cancel context.CancelFunc
	if s.tikaTimeout > 0 {
		tikaCtx, cancel = context.WithTimeout(ctx, s.tikaTimeout)
		defer cancel()
	}
	text, meta, err := s.tika.Extract(tikaCtx, req)
	if err != nil || strings.TrimSpace(text) == "" {
		return "", nil, false
	}
	return text, meta, true
}

func (s *Service) extractImageOCR(ctx context.Context, req Request) (string, bool) {
	if !s.ocrEnabled {
		return "", false
	}
	ctx, span := otel.Tracer("extract").Start(ctx, "extract.image_ocr")
	defer span.End()

	ocrCtx := ctx
	var cancel context.CancelFunc
	if s.ocrTimeout > 0 {
		ocrCtx, cancel = context.WithTimeout(ctx, s.ocrTimeout)
		defer cancel()
	}

	ext := strings.ToLower(filepath.Ext(req.FileName))
	if ext == "" {
		ext = imageExtensionFromMIME(req.MIMEType)
	}
	if ext == "" {
		ext = ".img"
	}

	ocrData, ocrExt := prepareOCRImage(req.Data)
	if ocrExt != "" {
		ext = ocrExt
	}

	tmp, err := os.CreateTemp("", "content-extract-*"+ext)
	if err != nil {
		span.RecordError(err)
		return "", false
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(ocrData); err != nil {
		_ = tmp.Close()
		span.RecordError(err)
		return "", false
	}
	if err := tmp.Close(); err != nil {
		span.RecordError(err)
		return "", false
	}

	cmd := exec.CommandContext(ocrCtx, s.ocrCommand, tmpName, "stdout", "--psm", "6", "-l", "eng")
	output, err := cmd.Output()
	if err != nil {
		span.RecordError(err)
		return "", false
	}
	text := strings.TrimSpace(string(output))
	if text == "" {
		return "", false
	}
	return cleanOCRText(text), true
}

func cleanOCRText(text string) string {
	var lines []string
	for _, line := range SplitLines(text) {
		line = strings.TrimSpace(line)
		if isMeaningfulOCRLine(line) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func isMeaningfulOCRLine(line string) bool {
	runes := []rune(line)
	if len(runes) < 4 {
		return false
	}
	alphaNum := 0
	for _, r := range runes {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			alphaNum++
		}
	}
	return alphaNum >= 3 && float64(alphaNum)/float64(len(runes)) >= 0.25
}

func prepareOCRImage(data []byte) ([]byte, string) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, ""
	}

	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	if width <= 0 || height <= 0 {
		return data, ""
	}

	const maxDimension = 2400
	scale := 1.0
	if width > maxDimension || height > maxDimension {
		if width >= height {
			scale = float64(maxDimension) / float64(width)
		} else {
			scale = float64(maxDimension) / float64(height)
		}
	}

	dstWidth := max(1, int(float64(width)*scale))
	dstHeight := max(1, int(float64(height)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, dstWidth, dstHeight))
	for y := 0; y < dstHeight; y++ {
		srcY := bounds.Min.Y + int(float64(y)/scale)
		if srcY >= bounds.Max.Y {
			srcY = bounds.Max.Y - 1
		}
		for x := 0; x < dstWidth; x++ {
			srcX := bounds.Min.X + int(float64(x)/scale)
			if srcX >= bounds.Max.X {
				srcX = bounds.Max.X - 1
			}
			dst.Set(x, y, flattenOnWhite(src.At(srcX, srcY)))
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return data, ""
	}
	return out.Bytes(), ".png"
}

func flattenOnWhite(c color.Color) color.Color {
	r, g, b, a := c.RGBA()
	if a == 0xffff {
		return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 0xff}
	}
	alpha := float64(a) / 65535.0
	blend := func(v uint32) uint8 {
		return uint8((float64(v>>8) * alpha) + (255.0 * (1.0 - alpha)))
	}
	return color.RGBA{R: blend(r), G: blend(g), B: blend(b), A: 0xff}
}

func DetectMIME(data []byte) string {
	if len(data) == 0 {
		return "text/plain; charset=utf-8"
	}
	return http.DetectContentType(data[:min(len(data), 512)])
}

func NormalizeMIME(fileName, provided string, data []byte) string {
	provided = strings.TrimSpace(provided)
	if provided != "" && !isGenericMIME(provided) {
		return provided
	}

	if extType := knownMIMEByExtension(fileName); extType != "" {
		return extType
	}

	if extType := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName))); extType != "" && !isGenericMIME(extType) {
		return extType
	}

	detected := DetectMIME(data)
	if isGenericMIME(detected) && LooksTextual(data) {
		return "text/plain; charset=utf-8"
	}
	return detected
}

func knownMIMEByExtension(fileName string) string {
	switch strings.ToLower(filepath.Ext(fileName)) {
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".doc":
		return "application/msword"
	case ".xls":
		return "application/vnd.ms-excel"
	case ".ppt":
		return "application/vnd.ms-powerpoint"
	case ".pdf":
		return "application/pdf"
	default:
		return ""
	}
}

func isGenericMIME(mimeType string) bool {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	return mimeType == "" ||
		mimeType == "application/octet-stream" ||
		strings.HasPrefix(mimeType, "application/octet-stream;")
}

func useNativePath(req Request, source SourceCode) bool {
	mimeType := strings.ToLower(req.MIMEType)
	if source.IsSourceCode {
		return LooksTextual(req.Data)
	}
	return isNativeTextMIME(mimeType) && LooksTextual(req.Data)
}

func shouldPreferTika(req Request) bool {
	ext := strings.ToLower(filepath.Ext(req.FileName))
	mimeType := strings.ToLower(req.MIMEType)
	switch ext {
	case ".docx", ".docm", ".xlsx", ".xlsm", ".pptx", ".pptm":
		return false
	case ".pdf", ".doc", ".xls", ".ppt", ".rtf", ".odt", ".ods", ".odp":
		return true
	}
	return strings.HasPrefix(mimeType, "application/pdf") ||
		strings.Contains(mimeType, "msword") ||
		strings.Contains(mimeType, "ms-excel") ||
		strings.Contains(mimeType, "ms-powerpoint") ||
		strings.Contains(mimeType, "opendocument") ||
		strings.HasPrefix(mimeType, "application/rtf")
}

func isImage(req Request) bool {
	mimeType := strings.ToLower(req.MIMEType)
	if strings.HasPrefix(mimeType, "image/") && !strings.HasPrefix(mimeType, "image/svg") {
		return true
	}
	switch strings.ToLower(filepath.Ext(req.FileName)) {
	case ".png", ".jpg", ".jpeg", ".tif", ".tiff", ".bmp":
		return true
	default:
		return false
	}
}

func imageExtensionFromMIME(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/tiff":
		return ".tif"
	case "image/bmp":
		return ".bmp"
	default:
		return ""
	}
}

func isNativeTextMIME(mimeType string) bool {
	mimeType = strings.ToLower(mimeType)
	if strings.HasPrefix(mimeType, "text/") {
		return true
	}
	for _, native := range []string{
		"application/json",
		"application/ld+json",
		"application/x-ndjson",
		"application/xml",
		"application/xhtml+xml",
		"application/yaml",
		"application/x-yaml",
		"application/javascript",
		"application/typescript",
		"image/svg+xml",
	} {
		if strings.HasPrefix(mimeType, native) {
			return true
		}
	}
	return false
}

func fallbackText(req Request) string {
	if isImage(req) || strings.EqualFold(filepath.Ext(req.FileName), ".pdf") || strings.HasPrefix(strings.ToLower(req.MIMEType), "application/pdf") {
		return ""
	}
	return ExtractPrintableStrings(req.Data)
}

func cleanExtractedText(fileName, text string) string {
	lines := SplitLines(text)
	if len(lines) < 2 {
		return text
	}
	first := strings.TrimSpace(lines[0])
	uploadedBase := strings.TrimSuffix(strings.ToLower(filepath.Base(fileName)), strings.ToLower(filepath.Ext(fileName)))
	firstBase := strings.TrimSuffix(strings.ToLower(filepath.Base(first)), strings.ToLower(filepath.Ext(first)))
	if uploadedBase != "" && uploadedBase == firstBase && filepath.Ext(first) != "" {
		return strings.Join(lines[1:], "\n")
	}
	return text
}
