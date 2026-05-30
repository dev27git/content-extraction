# Implementation

## Repository Layout

```text
cmd/server/main.go                 Process entrypoint.
internal/app/app.go                HTTP routes, multipart upload handling, JSON responses.
internal/app/context.go            Trace-context helpers.
internal/config/config.go          Environment-based configuration.
internal/extract/service.go        Extraction orchestration.
internal/extract/native.go         Native parsers and bounded fallback extractors.
internal/extract/tika.go           Apache Tika HTTP client and recursive metadata parsing.
internal/extract/metadata.go       Category, subcategory, and MSIP metadata normalization.
internal/extract/source.go         Source-code detection.
internal/extract/lines.go          Line splitting and textual/binary checks.
internal/extract/hash.go           SHA-256 content hash.
internal/extract/types.go          Request, result, metadata, and source-code DTOs.
internal/metrics/metrics.go        Prometheus metrics.
internal/telemetry/telemetry.go    OpenTelemetry initialization.
internal/testdata/fixtures         Regression files used by tests.
Dockerfile                         Multi-stage service container image.
docker-compose.yml                 Local service, Tika, and Jaeger stack.
```

## Startup Path

Entry point: `cmd/server/main.go`.

Startup sequence:

1. Create a signal-aware root context for `SIGINT` and `SIGTERM`.
2. Create a JSON `slog` logger.
3. Load configuration from environment with `config.FromEnv()`.
4. Initialize OpenTelemetry with `telemetry.Init`.
5. Build the HTTP handler with `app.New`.
6. Start `http.Server`.
7. On shutdown signal, gracefully stop the HTTP server.
8. Flush telemetry with a bounded timeout.

Key implementation details:

- Telemetry can be disabled with `OTEL_TRACES_EXPORTER=none`.
- The server uses `ReadHeaderTimeout` to protect against slow header reads.
- The container runs as non-root user `65532`.

## Configuration Implementation

File: `internal/config/config.go`.

Configuration is environment-based and has safe defaults for local development.

Important defaults:

- `ADDR=:8080`
- `TIKA_URL=http://127.0.0.1:9998`
- `TIKA_FALLBACK_ENABLED=true`
- `TIKA_TIMEOUT_MS=120000`
- `OCR_ENABLED=true`
- `OCR_COMMAND=tesseract`
- `OCR_TIMEOUT_MS=5000`
- `MAX_FILE_BYTES=104857600`
- `SLO_MS=600`
- `SERVICE_NAME=dlp-content-extraction-service`

Parsing behavior:

- Empty values use defaults.
- Invalid or non-positive integer values use defaults.
- Boolean values support common true/false strings.

## HTTP Implementation

File: `internal/app/app.go`.

Routes:

- `GET /healthz`
- `GET /readyz`
- `GET /metrics`
- `POST /v1/extract`

Handler construction:

- Creates a Tika client only when Tika fallback is enabled.
- Creates an extraction service with config-derived options.
- Wraps the mux with `otelhttp.NewHandler`.

### Upload Handling

Implementation method: `Handler.readUpload`.

Steps:

1. Wrap request body with `http.MaxBytesReader`.
2. Create a multipart reader.
3. Iterate parts until the `file` field is found.
4. Read the file part through `io.LimitReader`.
5. Reject files over configured max size.
6. Normalize MIME type using file name, multipart content type, and content sniffing.
7. Return `extract.Request`.

Behavior:

- Missing `file` field returns `400`.
- Malformed multipart returns `400`.
- Oversized upload returns `413`.

### Response Handling

Success response maps `extract.Result` to JSON:

```go
type extractResponse struct {
    Content     []string           `json:"content"`
    ContentHash string             `json:"contentHash"`
    Metadata    extract.Metadata   `json:"metadata"`
    SourceCode  extract.SourceCode `json:"sourceCode"`
    TraceID     string             `json:"traceId"`
}
```

Errors use:

```go
type errorResponse struct {
    Error   string `json:"error"`
    TraceID string `json:"traceId,omitempty"`
}
```

## Extraction Orchestration

File: `internal/extract/service.go`.

Main method: `Service.Extract`.

Processing sequence:

1. Start `extract.service` span.
2. Normalize MIME type.
3. Detect source code.
4. Set file and source attributes on the span.
5. Choose extraction path.
6. Clean extracted text.
7. Split text into lines.
8. Hash lines.
9. Build metadata.
10. Determine SLO status.
11. Set content and timing span attributes.
12. Return `Result`.

Extraction path order:

1. If text or source-code fast path applies, use raw bytes.
2. Else if image, try OCR.
3. Else if Tika should be preferred, try Tika.
4. Else try native bounded extraction.
5. Else try Tika.
6. Else use safe fallback.

The service prefers correctness over returning a fast but broken result.

## MIME Detection Implementation

File: `internal/extract/service.go`.

Function: `NormalizeMIME`.

Order:

1. Respect provided multipart content type when it is not generic.
2. Check known extension mappings.
3. Use `mime.TypeByExtension`.
4. Use `http.DetectContentType`.
5. Convert generic MIME to text when bytes look textual.

Known extension mappings include:

- `.docx`
- `.xlsx`
- `.pptx`
- `.doc`
- `.xls`
- `.ppt`
- `.pdf`

## Source-Code Detection Implementation

File: `internal/extract/source.go`.

Signals:

- Known source-code extensions.
- Source-code MIME prefixes.
- Textual content plus source-code token signals.

Known extensions include:

- C, C++, C#, Go, Java, Kotlin, PHP, Python, Ruby, Rust, Scala, Shell, SQL, Swift.
- JavaScript, TypeScript, JSX, TSX, Vue.
- HTML, CSS, XML, YAML.

Confidence model:

- Extension match: `0.98`.
- MIME match: `0.90`.
- Content signal match: `0.70`.
- No match: `0`.

Metadata override is applied in `BuildMetadata`, not in the detector.

## Native Extraction Implementation

File: `internal/extract/native.go`.

Main function: `ExtractNative`.

Dispatch:

- `.docx`, `.docm`, `.xlsx`, `.xlsm`, `.pptx`, `.pptm`: `extractOOXML`.
- `.pdf`: `extractPDF`.
- Textual bytes: raw string.
- Other binary: `ExtractPrintableStrings` as low-confidence fallback.

Internal reads are bounded with `maxNativeReadBytes`.

### DOCX

Function: `extractDOCX`.

Implementation details:

- Opens the OOXML ZIP package.
- Reads content parts in deterministic order.
- `word/document.xml` is processed before headers, footers, notes, and comments.
- Uses an XML decoder.
- Captures only `w:t` character data.
- Handles `w:tab` as `\t`.
- Handles `w:br` and `w:cr` as spaces.
- Ends paragraphs as lines.
- Ends table rows as tab-separated lines.
- Normalizes whitespace within tab-separated segments.
- Reads `docProps/` metadata.
- Reads MSIP and sensitivity XML parts when present.

Why this matters:

- Word often splits a visible phrase across multiple text runs.
- The parser merges runs into one paragraph line, so output is line-based rather than word-based.
- Field instruction text is not returned as visible content.

### XLSX

Function: `extractXLSX`.

Implementation details:

- Reads shared strings from `xl/sharedStrings.xml`.
- Reads worksheet XML files in sheet-number order.
- Parses rows and cells using XML streaming.
- Resolves shared-string indexes.
- Preserves sparse cell position by column reference.
- Trims trailing empty cells.
- Joins each non-empty row with tabs.
- Harvests MSIP-like row metadata from property/value columns.

### PPTX

Function: `extractOOXML`.

Implementation details:

- Reads `ppt/slides/slide*.xml`.
- Extracts XML character data.
- Joins extracted text with newlines.

Current limitation:

- It does not reconstruct full presentation layout or speaker notes.

### PDF

Function: `extractPDF`.

Implementation details:

- Extracts PDF metadata from document info and XMP XML where possible.
- Tries the `ledongthuc/pdf` library first.
- Tries decoded text streams.
- Tries literal strings.
- Accepts text only when it passes human-readable checks.

Guardrails:

- Rejects replacement-character-heavy text.
- Rejects compressed or binary-looking noise.
- Does not return generic printable strings for PDFs through final fallback.

### Image OCR

Function: `Service.extractImageOCR`.

Implementation details:

- Runs only when `OCR_ENABLED=true`.
- Uses context timeout from `OCR_TIMEOUT_MS`.
- Decodes images through Go image decoders.
- Flattens alpha onto white.
- Downscales images larger than 2400 pixels in either dimension.
- Encodes the preprocessed image as PNG.
- Writes a temporary file.
- Calls `tesseract <file> stdout --psm 6 -l eng`.
- Deletes the temporary file.
- Filters low-signal OCR lines.

## Tika Implementation

File: `internal/extract/tika.go`.

Client:

- Uses one `http.Client`.
- Sets a two-minute client timeout.
- Uses pooled HTTP transport.
- Trims the configured base URL.

Readiness:

- `Ready` calls `GET /version`.
- Non-2xx responses return an error.

Extraction:

- Calls `PUT /rmeta/text`.
- Sends original file bytes.
- Sets `Content-Type` from normalized MIME type.
- Sets `Accept: application/json`.
- Sets `Content-Disposition` with uploaded file name.
- Limits response body reads to 200 MB.
- Parses recursive metadata JSON.

Recursive metadata parsing:

- Aggregates `X-TIKA:content` into extracted text.
- Aggregates all other keys into `TikaMetadata`.
- Supports scalar strings, string arrays, and other JSON values.

## Line Splitting Implementation

File: `internal/extract/lines.go`.

Function: `SplitLines`.

Behavior:

- Uses `bufio.Scanner`.
- Allows tokens up to 8 MB.
- Trims whitespace per scanned line.
- Drops empty lines.
- If scanner returns no lines but the whole text is non-empty, returns the trimmed text as one line.

Textual detection:

- Requires valid UTF-8.
- Rejects NUL bytes.
- Allows normal whitespace controls.
- Rejects excessive control characters.

## Hash Implementation

File: `internal/extract/hash.go`.

Function: `HashLines`.

Behavior:

- Joins lines using `\n`.
- Computes SHA-256.
- Returns `sha256:<hex>`.

## Metadata Implementation

File: `internal/extract/metadata.go`.

Function: `BuildMetadata`.

Steps:

1. Initialize defaults.
2. Extract MSIP labels.
3. Set MIME type, file name, and size.
4. If source code, force `Product/SourceCode`.
5. Otherwise, apply category metadata when present.
6. Otherwise, apply subcategory metadata when present.

Function: `ExtractMSIPLabels`.

Steps:

1. Iterate metadata keys and values.
2. Normalize keys.
3. Accept only identifier-style MSIP/sensitivity keys.
4. Reject non-ID keys.
5. Split semicolon-delimited values.
6. Trim values.
7. Deduplicate.
8. Sort.

## Telemetry Implementation

File: `internal/telemetry/telemetry.go`.

Behavior:

- If `OTEL_TRACES_EXPORTER=none`, installs a no-op tracer provider.
- Otherwise, creates an OTLP HTTP trace exporter.
- Creates a resource with the service name.
- Uses schemaless resource construction to avoid OpenTelemetry schema URL conflicts.
- Installs W3C trace context and baggage propagators.
- Returns a shutdown function.

Important note:

- The service uses semantic convention package `v1.26.0` to avoid schema mismatch with other OpenTelemetry dependencies.

## Metrics Implementation

File: `internal/metrics/metrics.go`.

Metrics:

- `content_extractions_total`
- `content_extraction_duration_seconds`
- `content_extraction_slo_exceeded_total`

Duration buckets:

```text
0.025, 0.05, 0.1, 0.25, 0.5, 0.6, 1, 2.5, 5, 10, 30, 60
```

Statuses:

- `ok`
- `slo_exceeded`
- `error`

## Docker Implementation

### Service Image

File: `Dockerfile`.

Stages:

1. Build with Go.
2. Runtime on Debian slim.

Runtime packages:

- `ca-certificates`
- `tesseract-ocr`
- `tesseract-ocr-eng`

Security:

- Runs as user `65532:65532`.

### Compose Stack

File: `docker-compose.yml`.

Services:

- `service`
- `tika`
- `jaeger`

Ports:

- Service: `8080`
- Tika: `9998`
- Jaeger UI: `16686`
- OTLP gRPC: `4317`
- OTLP HTTP: `4318`

## Testing Implementation

Unit test areas:

- App handler behavior.
- MIME normalization.
- Source-code detection.
- Metadata normalization.
- Hashing.
- Line splitting.
- Native extraction.
- Tika parsing.

Fixture tests:

- `sample-data.pdf`
- `mip-compliance-3mb.xlsx`
- `employee-info-rahul-prasad.docx`
- `data-marketplace.png`

Useful commands:

```sh
go test ./...
go test ./internal/extract -run TestReferenceFixtures
go test ./internal/extract -run TestReferenceImageOCRWhenAvailable
```

For sandboxed local runs, keep build caches inside the repo:

```sh
GOCACHE=$(pwd)/.cache/go-build GOMODCACHE=$(pwd)/.cache/go-mod go test ./...
```

## Local Verification Commands

Start the full stack:

```sh
docker compose up --build
```

Health:

```sh
curl http://127.0.0.1:8080/healthz
curl http://127.0.0.1:8080/readyz
```

Text:

```sh
curl -F "file=@README.md" http://127.0.0.1:8080/v1/extract
```

PDF:

```sh
curl --location "http://127.0.0.1:8080/v1/extract" \
  --form "file=@/Users/rp/Documents/sample-data.pdf"
```

XLSX:

```sh
curl --location "http://127.0.0.1:8080/v1/extract" \
  --form "file=@/Users/rp/Documents/sample_files/MIP_Compliance_Final_3MB.xlsx"
```

PNG:

```sh
curl --location "http://127.0.0.1:8080/v1/extract" \
  --form "file=@/Users/rp/Downloads/Data Marketplace (1).png"
```

DOCX:

```sh
curl --location "http://127.0.0.1:8080/v1/extract" \
  --form "file=@/Users/rp/Downloads/Concentric_India - EmployeeInfo_Rahul Prasad.docx"
```

## Adding A New File Type

Recommended steps:

1. Add or confirm MIME normalization in `NormalizeMIME`.
2. Decide whether the type should prefer native extraction, Tika, OCR, or fallback.
3. Add native parsing in `internal/extract/native.go` only if it is bounded and reliable.
4. Add metadata normalization rules if the format exposes relevant fields.
5. Add unit tests for parser behavior.
6. Add or update fixture tests for representative real files.
7. Verify line shape, hash stability, metadata, SLO metrics, and trace ID.

Do not add a native parser that returns binary-looking text simply to avoid Tika. Slow correct output is better than fast incorrect output.

## Known Implementation Limits

- Uploads are read into memory up to the configured maximum.
- OCR depends on local Tesseract and may be slow.
- Native PPTX extraction is basic.
- Legacy Office coverage depends on Tika.
- Tika extraction latency depends on file complexity and JVM state.
- Native PDF parsing is best-effort and intentionally conservative.
- The service does not persist results or cache by file hash.
