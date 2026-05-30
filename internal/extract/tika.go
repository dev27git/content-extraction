package extract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
)

type TikaClient struct {
	baseURL string
	client  *http.Client
}

func NewTikaClient(baseURL string) *TikaClient {
	return &TikaClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client: &http.Client{
			Timeout: 2 * time.Minute,
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 32,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

func (c *TikaClient) Ready(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/version", nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("tika ready returned %d", resp.StatusCode)
	}
	return nil
}

func (c *TikaClient) Extract(ctx context.Context, req Request) (string, TikaMetadata, error) {
	ctx, span := otel.Tracer("extract").Start(ctx, "tika.extract")
	defer span.End()

	body, err := c.call(ctx, http.MethodPut, "/rmeta/text", "application/json", req)
	if err != nil {
		return "", nil, err
	}

	return parseTikaRecursiveMetadata(body)
}

func parseTikaMetadata(body string) (TikaMetadata, error) {
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return nil, err
	}

	meta := TikaMetadata{}
	for key, value := range raw {
		var stringsValue []string
		if err := json.Unmarshal(value, &stringsValue); err == nil {
			meta[key] = stringsValue
			continue
		}

		var stringValue string
		if err := json.Unmarshal(value, &stringValue); err == nil {
			meta[key] = []string{stringValue}
			continue
		}

		var anyValue any
		if err := json.Unmarshal(value, &anyValue); err == nil {
			meta[key] = []string{fmt.Sprint(anyValue)}
		}
	}
	return meta, nil
}

func parseTikaRecursiveMetadata(body string) (string, TikaMetadata, error) {
	var documents []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &documents); err != nil {
		return "", nil, err
	}

	meta := TikaMetadata{}
	var textParts []string
	for _, document := range documents {
		for key, raw := range document {
			values, err := parseMetadataValue(raw)
			if err != nil {
				continue
			}
			if key == "X-TIKA:content" {
				textParts = append(textParts, values...)
				continue
			}
			meta[key] = append(meta[key], values...)
		}
	}
	return strings.Join(textParts, "\n"), meta, nil
}

func parseMetadataValue(raw json.RawMessage) ([]string, error) {
	var stringsValue []string
	if err := json.Unmarshal(raw, &stringsValue); err == nil {
		return stringsValue, nil
	}

	var stringValue string
	if err := json.Unmarshal(raw, &stringValue); err == nil {
		return []string{stringValue}, nil
	}

	var anyValue any
	if err := json.Unmarshal(raw, &anyValue); err != nil {
		return nil, err
	}
	return []string{fmt.Sprint(anyValue)}, nil
}

func (c *TikaClient) call(ctx context.Context, method, path, accept string, upload Request) (string, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(upload.Data))
	if err != nil {
		return "", err
	}
	contentType := upload.MIMEType
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(upload.FileName))
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Accept", accept)
	if upload.FileName != "" {
		request.Header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": upload.FileName}))
	}

	response, err := c.client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 200*1024*1024))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", fmt.Errorf("tika %s returned %d: %s", path, response.StatusCode, strings.TrimSpace(string(body)))
	}
	if readErr != nil {
		return "", readErr
	}
	return string(body), nil
}
