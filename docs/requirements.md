# Requirements

## Purpose

The DLP Content Extraction Service provides synchronous content extraction for uploaded files. It is intended to sit in front of DLP, classification, audit, and policy workflows that need normalized line-oriented text, basic metadata, source-code classification, MSIP sensitivity label identifiers, deterministic content hashes, and traceability for every request.

The service is optimized for low latency on common text, source-code, and modern Office files while retaining broad file-format coverage through Apache Tika. The 600 ms latency target is an SLO. Requests are not cancelled at 600 ms because the public contract is synchronous completion. When extraction exceeds the SLO, the service returns the synchronous result and records the violation through telemetry and metrics.

## Scope

In scope:

- HTTP API for multipart file uploads.
- Synchronous extraction only.
- Upload limit of 100 MB by default.
- Line-oriented content response.
- SHA-256 hash over the returned content lines.
- Metadata normalization for category, subcategory, MIME type, file name, size, and MSIP label identifiers.
- Source-code detection and category override.
- Native extraction fast paths for text-like files, source code, selected OOXML files, selected PDFs, and image OCR.
- Apache Tika fallback for broad document coverage.
- OpenTelemetry tracing and Prometheus metrics.
- Local development with Docker Compose, Apache Tika, Jaeger, and Tesseract OCR.
- Regression fixtures for representative PDF, XLSX, DOCX, and PNG files.

Out of scope for the current service:

- Asynchronous jobs.
- Persistent storage of uploads, extracted content, or extraction history.
- User authentication or authorization.
- Antivirus scanning.
- Human review workflows.
- Full document layout reconstruction.
- Guaranteed sub-600 ms extraction for every possible file type and every 100 MB payload.
- Semantic chunking beyond line splitting.

## Users And Consumers

Primary consumers:

- DLP policy engines that need extracted file content.
- Metadata classification services.
- Security and compliance audit pipelines.
- Developer and product scanners that need source-code classification.

Operational users:

- Platform engineers who deploy and scale the service.
- SREs who observe latency, errors, and SLO violations.
- Developers adding support for more file families.

## Public API Requirements

### POST /v1/extract

The service must expose `POST /v1/extract`.

Request requirements:

- Content type must be `multipart/form-data`.
- The file part field name must be `file`.
- The service must reject missing file parts with `400`.
- The service must reject malformed multipart requests with `400`.
- The service must reject requests over `MAX_FILE_BYTES` with `413`.
- The default max upload size must be 100 MB.

Response requirements:

- Success status must be `200`.
- Error responses must be JSON.
- Success response must include:
  - `content`: array of strings.
  - `contentHash`: string formatted as `sha256:<hex>`.
  - `metadata`: object.
  - `sourceCode`: object.
  - `traceId`: active trace ID.

Example success response:

```json
{
  "content": ["line 1", "line 2"],
  "contentHash": "sha256:8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4",
  "metadata": {
    "category": "Product",
    "subCategory": "SourceCode",
    "msipLabels": [],
    "mimeType": "text/x-go",
    "fileName": "main.go",
    "sizeBytes": 1234
  },
  "sourceCode": {
    "isSourceCode": true,
    "language": "Go",
    "confidence": 0.98
  },
  "traceId": "18348bbfb15adeb9bcbac160d719788f"
}
```

### GET /healthz

The service must expose `GET /healthz`.

Requirements:

- Return `200` when the process is alive.
- Return JSON `{"status":"ok"}`.
- Must not depend on Apache Tika readiness.

### GET /readyz

The service must expose `GET /readyz`.

Requirements:

- Return `200` when the service is ready to handle configured extraction paths.
- If Tika fallback is enabled, readiness must verify Tika availability.
- If Tika fallback is disabled, readiness must return ready and identify that fallback is disabled.
- Return `503` if Tika fallback is enabled and Tika is unavailable.

### GET /metrics

The service must expose `GET /metrics`.

Requirements:

- Return Prometheus-compatible metrics.
- Include request count, extraction duration, and SLO violation metrics.

## Content Extraction Requirements

### Content Shape

- `content` must be a list of strings.
- Each returned string must represent one extracted line.
- The service must not return each word as a separate string.
- Empty lines must be dropped by default.
- Line order must preserve the extractor output order.
- Leading and trailing whitespace must be trimmed per line.
- Tables may be represented as tab-separated line strings when the source format supports rows and cells.
- If no human-readable content is found, return an empty array instead of binary-looking garbage.

### Hashing

- The service must compute the hash after line splitting and line cleanup.
- The hash input must be `strings.Join(content, "\n")`.
- The hash algorithm must be SHA-256.
- The response format must be `sha256:<lowercase-hex>`.
- Identical content lists must always produce identical hashes.

### Metadata

The response metadata object must include:

- `category`
- `subCategory`
- `msipLabels`
- `mimeType`
- `fileName`
- `sizeBytes`

Default metadata:

- `category`: `Document`
- `subCategory`: `General`
- `msipLabels`: empty list when absent.

Metadata from Tika or native document parts may override category and subcategory when the file is not source code.

### MSIP Labels

MSIP label extraction requirements:

- Return only unique MSIP or sensitivity label identifiers.
- Do not return display names such as `Confidential - Internal Operations Only`.
- Do not return enabled flags such as `True`.
- Do not return owner emails.
- Do not return site IDs, set dates, content bits, action IDs, or assignment methods.
- Deduplicate labels.
- Sort labels for deterministic responses.
- Return an empty list when no supported label identifier key is present.

Supported identifier-style keys include:

- `MSIP_Label_GUID`
- `MSIP_Label_ID`
- `Label_GUID`
- `Label_ID`
- `Sensitivity_Label_ID`
- `Classification_Label_ID`
- Keys ending with `_label_guid`
- Keys ending with `_label_id`

### Source-Code Classification

The service must detect source code using:

- File extension.
- MIME type.
- Textual content signals.

When a file is detected as source code:

- `sourceCode.isSourceCode` must be `true`.
- `sourceCode.language` should be set when known.
- `sourceCode.confidence` must represent the strength of the signal.
- `metadata.category` must be forced to `Product`.
- `metadata.subCategory` must be forced to `SourceCode`.
- Tika metadata must not override this category/subcategory decision.

## File-Type Requirements

The service must support broad file coverage through native parsers and Apache Tika. Support means the service makes a best effort to return human-readable line-oriented content and metadata. Some formats may require Tika or OCR and may exceed the 600 ms SLO.

Required families:

- Plain text and UTF-8 textual files.
- Source code files.
- JSON, XML, YAML, JavaScript, TypeScript, SVG, and other text-like formats.
- PDF.
- Microsoft Word OOXML files: `.docx`, `.docm`.
- Microsoft Excel OOXML files: `.xlsx`, `.xlsm`.
- Microsoft PowerPoint OOXML files: `.pptx`, `.pptm`.
- Legacy Microsoft Office files through Tika: `.doc`, `.xls`, `.ppt`.
- OpenDocument files through Tika: `.odt`, `.ods`, `.odp`.
- RTF through Tika.
- PNG, JPEG, TIFF, and BMP images through OCR when enabled.
- Unknown binary formats with a bounded printable-string fallback only when doing so does not produce binary noise.

## Latency And Performance Requirements

SLO:

- Target extraction latency is less than 600 ms.
- The target applies most strongly to native fast-path files.
- The service must not abort solely because the request crosses 600 ms.
- Requests over 600 ms must still complete synchronously when possible.
- SLO violations must be recorded in spans, logs, and metrics.

Native fast path requirements:

- Text and source-code files should avoid Tika.
- Native OOXML extraction should avoid Tika for `.docx`, `.docm`, `.xlsx`, `.xlsm`, `.pptx`, and `.pptm` when possible.
- Native extraction must bound memory and read work per internal document part.

Tika requirements:

- Tika must be used for broad coverage when native extraction is unreliable.
- Tika timeout must be long enough to preserve synchronous completion.
- Tika failure should not cause binary garbage to be returned.

OCR requirements:

- OCR is optional and controlled by configuration.
- OCR may exceed 600 ms for screenshot-heavy images.
- OCR timeouts must be configurable.

## Observability Requirements

Tracing:

- Use OpenTelemetry.
- Return the trace ID in every API response.
- Create spans around HTTP request handling and extraction orchestration.
- Create spans for native extraction, Tika extraction, image OCR, metadata extraction, source detection, hashing, and response handling where practical.
- Record file name, file size, MIME type, source-code flag, content line count, content hash, duration, and SLO status as span attributes where safe.

Metrics:

- Expose `content_extractions_total`.
- Expose `content_extraction_duration_seconds`.
- Expose `content_extraction_slo_exceeded_total`.
- Label by MIME type and status where appropriate.

Logging:

- Log service startup.
- Log telemetry initialization errors.
- Log extraction errors.
- Log SLO violations with duration, configured SLO, and file name.

## Security Requirements

- Enforce upload size limit before reading unbounded data.
- Avoid shelling out except for the configured OCR command.
- Use context timeouts for Tika and OCR calls.
- Do not persist uploaded files.
- Remove temporary OCR files after use.
- Run the container as a non-root user.
- Do not return raw binary data as content.
- Avoid logging extracted content by default.

## Configuration Requirements

The service must support these environment variables:

| Name | Default | Requirement |
| --- | --- | --- |
| `ADDR` | `:8080` | HTTP listen address. |
| `TIKA_URL` | `http://127.0.0.1:9998` | Base URL for Apache Tika Server. |
| `TIKA_FALLBACK_ENABLED` | `true` | Enables or disables Tika fallback. |
| `TIKA_TIMEOUT_MS` | `120000` | Timeout for Tika calls. |
| `OCR_ENABLED` | `true` | Enables or disables OCR for image files. |
| `OCR_COMMAND` | `tesseract` | OCR executable. |
| `OCR_TIMEOUT_MS` | `5000` | Timeout for OCR calls. |
| `MAX_FILE_BYTES` | `104857600` | Upload limit. |
| `SLO_MS` | `600` | Latency SLO threshold. |
| `SERVICE_NAME` | `dlp-content-extraction-service` | OpenTelemetry service name. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://127.0.0.1:4318` | OTLP HTTP endpoint. |
| `OTEL_TRACES_EXPORTER` | `otlp` | Set to `none` to disable trace export. |

## Test Requirements

Unit tests must cover:

- Source-code detection by extension.
- Source-code detection by MIME type.
- Source-code detection by content signals.
- Source-code metadata category override.
- Hash determinism.
- Line splitting and empty-line dropping.
- MSIP label identifier filtering.
- Native DOCX paragraph and table-row extraction.
- Native XLSX row extraction and MSIP metadata harvesting.
- Native PDF extraction guardrails against binary or compressed noise.
- Tika recursive metadata parsing.

Fixture tests must cover:

- `internal/testdata/fixtures/sample-data.pdf`
- `internal/testdata/fixtures/mip-compliance-3mb.xlsx`
- `internal/testdata/fixtures/employee-info-rahul-prasad.docx`
- `internal/testdata/fixtures/data-marketplace.png`

Integration tests should cover:

- Multipart upload success for text, source code, PDF, Office, and image files.
- Tika unavailable behavior for Tika-required files.
- `413` response for uploads over the configured max size.
- Trace ID returned in success and error responses.
- Metrics emitted for successful, failed, and SLO-exceeded requests.

Performance tests should cover:

- Native text/source-code extraction under the 600 ms SLO.
- Native DOCX and XLSX extraction under the 600 ms SLO for representative files.
- PDF and Office Tika-backed extraction latency measurement.
- OCR latency measurement with SLO violation metrics.

## Acceptance Criteria

The service is acceptable when:

- `docker compose up --build` starts service, Tika, and Jaeger.
- `GET /healthz` returns `200`.
- `GET /readyz` returns `200` when Tika is running.
- `POST /v1/extract` returns correct JSON for multipart uploads.
- Files over 100 MB are rejected with `413`.
- Text and source-code files avoid Tika and return line arrays.
- Source-code files return `Product/SourceCode`.
- XLSX rows are returned as lines, not individual words.
- DOCX paragraphs are returned as lines and table rows preserve cells with tabs.
- PDFs do not return binary-looking compressed content.
- PNG screenshots use OCR when enabled and do not return binary content when OCR is disabled or fails.
- MSIP labels contain only unique label identifiers.
- `contentHash` is deterministic.
- Every response includes `traceId`.
- SLO violations are visible in logs, traces, and metrics.
