# Architecture

## System Context

The Content Extraction Service is a stateless Go HTTP service. It accepts files from upstream clients, extracts normalized text and metadata, and returns the result synchronously. Apache Tika runs as a sidecar service for broad parser coverage. Jaeger receives OpenTelemetry traces during local development. Prometheus-compatible metrics are exposed directly by the service.

```mermaid
flowchart LR
  C["Client / DLP Workflow"] --> S["Go Content Extraction Service"]
  S --> T["Apache Tika Server"]
  S --> O["Tesseract OCR"]
  S --> J["Jaeger via OTLP HTTP"]
  P["Prometheus"] --> S
```

## Runtime Components

### Go Service

Responsibilities:

- Own the public HTTP API.
- Enforce upload limits.
- Normalize MIME type.
- Classify source-code files.
- Orchestrate extraction paths.
- Normalize line output.
- Build metadata.
- Compute content hash.
- Record metrics and traces.
- Return synchronous JSON responses.

Package areas:

- `internal/app`: HTTP and API boundary.
- `internal/extract`: extraction domain logic.
- `internal/config`: environment config.
- `internal/telemetry`: tracing setup.
- `internal/metrics`: Prometheus metrics.

### Apache Tika Server

Responsibilities:

- Parse broad document formats.
- Extract content from legacy Office, OpenDocument, RTF, complex PDFs, and unknown rich documents.
- Return recursive metadata from `/rmeta/text`.

Deployment:

- Runs as `apache/tika:2.9.2.1` in Docker Compose.
- Reached by the service at `TIKA_URL`.

### Tesseract OCR

Responsibilities:

- Extract text from image files when OCR is enabled.

Deployment:

- Installed in the service image.
- Called as a local process.
- Controlled by `OCR_ENABLED`, `OCR_COMMAND`, and `OCR_TIMEOUT_MS`.

### Jaeger

Responsibilities:

- Receive OTLP traces.
- Provide local trace UI for development and debugging.

Deployment:

- Runs as `jaegertracing/all-in-one`.
- UI available at `http://127.0.0.1:16686`.
- OTLP HTTP endpoint exposed on port `4318`.

### Prometheus Consumer

Responsibilities:

- Scrape `/metrics`.
- Alert on errors and SLO violations.

Deployment:

- Prometheus is not included in the current Compose file.
- Metrics are exposed in Prometheus format.

## Deployment Architecture

Local Docker Compose:

```mermaid
flowchart TB
  subgraph Compose["Docker Compose Network"]
    S["service:8080"]
    T["tika:9998"]
    J["jaeger:16686/4318"]
  end

  U["Developer curl/browser"] --> S
  S --> T
  S --> J
```

Service image:

- Go binary built in a multi-stage Dockerfile.
- Runtime base is Debian slim.
- Tesseract is installed for OCR.
- Container runs as non-root user.

Production deployment model:

- Run the Go service as a stateless horizontally scalable workload.
- Run Tika as a nearby service or sidecar pool.
- Export OTLP traces to the organization's collector.
- Scrape `/metrics`.
- Use readiness checks to keep pods out of rotation when Tika is required and unavailable.

## Request Dataflow

```mermaid
sequenceDiagram
  participant Client
  participant HTTP as HTTP Handler
  participant Extract as Extraction Service
  participant Native as Native Extractors
  participant OCR as Tesseract OCR
  participant Tika as Apache Tika
  participant OTEL as OpenTelemetry

  Client->>HTTP: POST /v1/extract multipart file
  HTTP->>HTTP: Enforce MAX_FILE_BYTES
  HTTP->>Extract: extract.Request
  Extract->>Extract: Normalize MIME and detect source code
  alt Text or source code
    Extract->>Native: Use raw textual content
  else Image
    Extract->>OCR: OCR preprocessed image
  else Tika-preferred document
    Extract->>Tika: PUT /rmeta/text
  else Native-supported document
    Extract->>Native: Bounded parser
  end
  Extract->>Extract: Split lines
  Extract->>Extract: Hash lines
  Extract->>Extract: Build metadata
  Extract->>OTEL: Record spans, attributes, SLO status
  Extract->>HTTP: Result
  HTTP->>Client: JSON with traceId
```

## Module Architecture

```mermaid
flowchart TD
  Main["cmd/server"] --> Config["internal/config"]
  Main --> Telemetry["internal/telemetry"]
  Main --> App["internal/app"]
  App --> Metrics["internal/metrics"]
  App --> Extract["internal/extract/service"]
  Extract --> Native["internal/extract/native"]
  Extract --> Tika["internal/extract/tika"]
  Extract --> Source["internal/extract/source"]
  Extract --> Metadata["internal/extract/metadata"]
  Extract --> Lines["internal/extract/lines"]
  Extract --> Hash["internal/extract/hash"]
```

Boundary rules:

- `cmd/server` wires dependencies and owns process lifecycle.
- `internal/app` owns HTTP status codes and request/response shape.
- `internal/extract` owns extraction behavior and domain DTOs.
- `internal/telemetry` owns tracer-provider setup only.
- `internal/metrics` owns metric definitions and recording helper.

## Extraction Architecture

The extraction layer uses an orchestrator pattern.

Primary type:

```go
type Service struct {
    tika        TikaExtractor
    slo         time.Duration
    useTika     bool
    tikaTimeout time.Duration
    ocrEnabled  bool
    ocrCommand  string
    ocrTimeout  time.Duration
}
```

The `TikaExtractor` interface allows tests to inject fake Tika behavior:

```go
type TikaExtractor interface {
    Extract(context.Context, Request) (string, TikaMetadata, error)
}
```

This keeps orchestration testable without requiring a live Tika server.

## Data Contracts

Internal request:

```go
type Request struct {
    FileName string
    MIMEType string
    Size     int64
    Data     []byte
}
```

Internal result:

```go
type Result struct {
    Content     []string
    ContentHash string
    Metadata    Metadata
    SourceCode  SourceCode
    Duration    time.Duration
    SLOExceeded bool
}
```

Public metadata:

```go
type Metadata struct {
    Category    string   `json:"category"`
    SubCategory string   `json:"subCategory"`
    MSIPLabels  []string `json:"msipLabels"`
    MIMEType    string   `json:"mimeType"`
    FileName    string   `json:"fileName"`
    SizeBytes   int64    `json:"sizeBytes"`
}
```

Public source-code classification:

```go
type SourceCode struct {
    IsSourceCode bool    `json:"isSourceCode"`
    Language     string  `json:"language,omitempty"`
    Confidence   float64 `json:"confidence"`
}
```

## Observability Architecture

Tracing:

- HTTP server instrumentation comes from `otelhttp`.
- Application spans are created with named tracers.
- Trace ID is returned in API responses.
- Local traces are exported to Jaeger through OTLP HTTP.

Metrics:

- Metrics are process-local Prometheus collectors.
- `/metrics` exposes the scrape endpoint.
- Histogram buckets include the 600 ms SLO threshold.

Logs:

- Structured JSON logs are emitted to stdout.
- SLO violations are warning logs.
- Fatal telemetry startup failures stop the process.

Trace-to-log relationship:

- API responses include `traceId`, which lets callers open the corresponding Jaeger trace.
- Logs include file name and timing for SLO breaches.

## Scalability Architecture

The Go service is stateless and can scale horizontally.

Scale-out considerations:

- Each instance needs access to Tika if fallback is enabled.
- Tika can be sidecar-per-instance or a shared internal service.
- OCR consumes CPU in the service container, so OCR-heavy workloads need CPU limits and concurrency planning.
- Large uploads are held in memory, so memory limits should account for concurrent max-size uploads.
- Tika JVM warmup and heap sizing affect tail latency.

Recommended production controls:

- Limit request concurrency at ingress or service level.
- Set CPU and memory requests based on representative files.
- Use readiness checks with Tika enabled.
- Track p95 and p99 latency per MIME type.
- Alert on SLO violation rate, not just individual slow requests.

## Failure Architecture

Expected failure modes:

- Client sends malformed multipart upload.
- Client sends file over max size.
- Tika is unavailable.
- Tika parser fails or times out.
- OCR binary is missing.
- OCR times out.
- Native parser cannot read the file.
- File has no extractable text.

Handling:

- Bad client input returns 4xx.
- Tika readiness failure returns `/readyz` 503.
- Tika extraction failure can fall back to native extraction.
- OCR failure can fall back to Tika or safe empty content depending on type.
- Images and PDFs avoid unsafe printable-string fallback.
- Fatal extraction failures return 502.

## Security Architecture

Security controls:

- Upload size limit with `http.MaxBytesReader`.
- Configurable extraction timeouts.
- No persistence of uploaded content.
- Temporary OCR files are deleted.
- Runtime container is non-root.
- Extracted content is not logged.
- Tika and Jaeger are internal dependencies in local Compose.

Security gaps to address before production:

- Authentication and authorization.
- TLS termination.
- Malware scanning.
- Per-tenant rate limits.
- Request concurrency limits.
- Content redaction for traces if new span attributes are added.
- Network policy between service and sidecars.

## Performance Architecture

Latency-critical path:

1. Upload read.
2. MIME normalization.
3. Source-code detection.
4. Extraction.
5. Line splitting.
6. Hashing.
7. JSON serialization.

Dominant latency sources:

- Tika JVM parsing.
- OCR process startup and image recognition.
- Large multipart upload read time.
- Very large JSON response serialization.

Architecture choices that reduce latency:

- Native fast path for text/source.
- Native OOXML parsing.
- Pooled Tika HTTP transport.
- Bounded internal reads.
- Avoiding layout reconstruction.

Architecture choices that preserve correctness:

- Tika fallback.
- Conservative PDF native validation.
- Empty image content instead of binary fallback.
- Identifier-only MSIP filtering.

## Operational Architecture

Health:

- `/healthz` checks process liveness.

Readiness:

- `/readyz` checks Tika when configured.

Metrics:

- `/metrics` should be scraped by monitoring.

Tracing:

- OTLP endpoint should point to the organization's collector in production.

Logs:

- Container stdout should be collected by the platform.

Local debugging:

- Use returned `traceId` to inspect Jaeger.
- Use MIME-type metrics to identify slow file families.
- Use fixture tests before changing extraction logic.

## Test Architecture

Test layers:

- Unit tests for pure functions and focused parser behavior.
- Service tests with fake Tika.
- Handler tests for HTTP behavior.
- Fixture tests for representative real files.
- Optional OCR test skipped when Tesseract is unavailable.

Fixture strategy:

- Keep representative files in `internal/testdata/fixtures`.
- Validate line shape, not only non-empty output.
- Validate metadata normalization.
- Validate that images do not produce binary-looking content when OCR is disabled.

## Future Architecture

Potential extensions:

- Add a content-addressed cache using original file SHA-256.
- Add async extraction for OCR and very large documents.
- Add queue-backed workers for Tika-heavy files.
- Add a dedicated OCR service with warmed workers.
- Add streaming upload spooling to disk.
- Add extraction confidence and extractor-name fields.
- Add per-format extraction policy.
- Add tenant-aware quotas and rate limits.
- Add production collector and dashboard manifests.
