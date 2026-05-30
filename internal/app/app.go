package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rp/dlp-content-extraction-service/internal/config"
	"github.com/rp/dlp-content-extraction-service/internal/extract"
	"github.com/rp/dlp-content-extraction-service/internal/metrics"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
)

type Handler struct {
	cfg       config.Config
	logger    *slog.Logger
	extractor *extract.Service
	tika      *extract.TikaClient
}

type extractResponse struct {
	Content     []string           `json:"content"`
	ContentHash string             `json:"contentHash"`
	Metadata    extract.Metadata   `json:"metadata"`
	SourceCode  extract.SourceCode `json:"sourceCode"`
	TraceID     string             `json:"traceId"`
}

type errorResponse struct {
	Error   string `json:"error"`
	TraceID string `json:"traceId,omitempty"`
}

func New(cfg config.Config, logger *slog.Logger) http.Handler {
	var tika *extract.TikaClient
	if cfg.TikaFallbackEnabled {
		tika = extract.NewTikaClient(cfg.TikaURL)
	}
	handler := &Handler{
		cfg:    cfg,
		logger: logger,
		tika:   tika,
		extractor: extract.NewService(extract.ServiceOptions{
			Tika:        tika,
			SLO:         cfg.SLO,
			UseTika:     cfg.TikaFallbackEnabled,
			TikaTimeout: cfg.TikaTimeout,
			OCREnabled:  cfg.OCREnabled,
			OCRCommand:  cfg.OCRCommand,
			OCRTimeout:  cfg.OCRTimeout,
		}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handler.health)
	mux.HandleFunc("GET /readyz", handler.ready)
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("POST /v1/extract", handler.extract)

	return otelhttp.NewHandler(mux, "http.server")
}

func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) ready(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.TikaFallbackEnabled {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "tikaFallback": "disabled"})
		return
	}
	if h.tika == nil {
		writeError(w, r.Context(), http.StatusServiceUnavailable, "tika fallback enabled but client is not configured")
		return
	}
	ctx, cancel := contextWithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := h.tika.Ready(ctx); err != nil {
		writeError(w, ctx, http.StatusServiceUnavailable, "tika unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (h *Handler) extract(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx, span := otel.Tracer("http").Start(r.Context(), "handler.extract")
	defer span.End()

	request, err := h.readUpload(w, r)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errFileTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, ctx, status, err.Error())
		return
	}

	result, err := h.extractor.Extract(ctx, request)
	if err != nil {
		metrics.RecordExtraction(request.MIMEType, "error", time.Since(start), false)
		span.RecordError(err)
		h.logger.Error("extract failed", "error", err, "file", request.FileName)
		writeError(w, ctx, http.StatusBadGateway, "content extraction failed")
		return
	}

	status := "ok"
	if result.SLOExceeded {
		status = "slo_exceeded"
		h.logger.Warn("extraction exceeded latency slo", "duration_ms", result.Duration.Milliseconds(), "slo_ms", h.cfg.SLO.Milliseconds(), "file", request.FileName)
	}
	metrics.RecordExtraction(result.Metadata.MIMEType, status, result.Duration, result.SLOExceeded)
	span.SetAttributes(
		attribute.Bool("slo.exceeded", result.SLOExceeded),
		attribute.Int64("duration.ms", result.Duration.Milliseconds()),
	)

	writeJSON(w, http.StatusOK, extractResponse{
		Content:     result.Content,
		ContentHash: result.ContentHash,
		Metadata:    result.Metadata,
		SourceCode:  result.SourceCode,
		TraceID:     traceID(ctx),
	})
}

var errFileTooLarge = errors.New("file exceeds 100 MB limit")

func (h *Handler) readUpload(w http.ResponseWriter, r *http.Request) (extract.Request, error) {
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxFileBytes+1)
	reader, err := r.MultipartReader()
	if err != nil {
		return extract.Request{}, fmt.Errorf("expected multipart upload with file field")
	}

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if strings.Contains(err.Error(), "request body too large") {
				return extract.Request{}, errFileTooLarge
			}
			return extract.Request{}, err
		}
		if part.FormName() != "file" {
			continue
		}
		return h.readFilePart(part)
	}

	return extract.Request{}, fmt.Errorf("missing file field")
}

func (h *Handler) readFilePart(part *multipart.Part) (extract.Request, error) {
	defer part.Close()
	limited := io.LimitReader(part, h.cfg.MaxFileBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		if strings.Contains(err.Error(), "request body too large") {
			return extract.Request{}, errFileTooLarge
		}
		return extract.Request{}, err
	}
	if int64(len(data)) > h.cfg.MaxFileBytes {
		return extract.Request{}, errFileTooLarge
	}

	mimeType := part.Header.Get("Content-Type")
	mimeType = extract.NormalizeMIME(part.FileName(), mimeType, data)

	return extract.Request{
		FileName: part.FileName(),
		MIMEType: mimeType,
		Size:     int64(len(data)),
		Data:     data,
	}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, ctx context.Context, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message, TraceID: traceID(ctx)})
}

func traceID(ctx context.Context) string {
	return traceSpanContext(ctx)
}
