package app

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/rp/dlp-content-extraction-service/internal/config"
)

func TestExtractEndpointReturnsContentForMultipartUpload(t *testing.T) {
	handler := New(config.Config{
		Addr: ":0", TikaURL: "http://127.0.0.1:1", MaxFileBytes: 1024, SLO: 600 * time.Millisecond, ServiceName: "test",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	body, contentType := multipartBody(t, "hello.txt", "text/plain", "one\n\ntwo\n")
	req := httptest.NewRequest(http.MethodPost, "/v1/extract", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var response struct {
		Content []string `json:"content"`
		Hash    string   `json:"contentHash"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if strings.Join(response.Content, ",") != "one,two" {
		t.Fatalf("content = %#v, want one/two", response.Content)
	}
	if !strings.HasPrefix(response.Hash, "sha256:") {
		t.Fatalf("hash = %q, want sha256 prefix", response.Hash)
	}
}

func TestExtractEndpointRejectsFilesOverLimit(t *testing.T) {
	handler := New(config.Config{
		Addr: ":0", TikaURL: "http://127.0.0.1:1", MaxFileBytes: 4, SLO: 600 * time.Millisecond, ServiceName: "test",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	body, contentType := multipartBody(t, "large.txt", "text/plain", "12345")
	req := httptest.NewRequest(http.MethodPost, "/v1/extract", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func multipartBody(t *testing.T, fileName, contentType, content string) (*bytes.Buffer, string) {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="` + fileName + `"`},
		"Content-Type":        {contentType},
	})
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	return body, writer.FormDataContentType()
}
