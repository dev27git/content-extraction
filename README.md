# DLP Content Extraction Service

Low-latency synchronous content extraction service for DLP workflows.

## Features

- `POST /v1/extract` multipart upload API with a 100 MB file limit
- Native fast path for text and source-code files
- Native bounded extraction for text, source code, Office ZIP documents, PDFs, and binary printable strings
- Apache Tika sidecar parsing for broad document formats when native extraction is not reliable
- Line-based content output with deterministic `sha256:` content hash
- Source-code detection with `Product/SourceCode` category override
- MSIP/sensitivity label metadata normalization
- OpenTelemetry tracing and Prometheus metrics
- Local Docker Compose with Tika and Jaeger

## Documentation

- [Requirements](docs/requirements.md): API contract, extraction behavior, metadata rules, SLOs, and acceptance criteria.
- [Design](docs/design.md): extraction strategy, fallback order, metadata design, observability, and tradeoffs.
- [Implementation](docs/implementation.md): package layout, code-level behavior, local verification, and extension guidance.
- [Architecture](docs/architecture.md): system topology, runtime dataflow, module boundaries, operations, and scaling.

## Run Locally

```sh
docker compose up --build
```

Service:

- API: http://127.0.0.1:8080
- Jaeger UI: http://127.0.0.1:16686

Example:

```sh
curl -F "file=@README.md" http://127.0.0.1:8080/v1/extract
```

## Configuration

| Environment variable | Default | Description |
| --- | --- | --- |
| `ADDR` | `:8080` | HTTP listen address |
| `TIKA_URL` | `http://127.0.0.1:9998` | Apache Tika Server base URL |
| `TIKA_FALLBACK_ENABLED` | `true` | Enable Tika parsing for document formats |
| `TIKA_TIMEOUT_MS` | `120000` | Max Tika call duration before returning a service error or lower-confidence fallback |
| `MAX_FILE_BYTES` | `104857600` | Upload limit, default 100 MB |
| `SLO_MS` | `600` | Latency SLO used for metrics and span attributes |
| `SERVICE_NAME` | `dlp-content-extraction-service` | OpenTelemetry service name |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://127.0.0.1:4318` | OTLP HTTP endpoint |
| `OTEL_TRACES_EXPORTER` | `otlp` | Set to `none` to disable trace export |

## Latency Model

Text/source files stay on the native fast path. Modern Office ZIP files use native OOXML parsing for paragraphs, table rows, and spreadsheet rows. PDF and legacy/unknown document formats use Tika when native extraction is not reliable. The 600 ms value is treated as an SLO: requests still finish synchronously, and slower extractions are reported through telemetry instead of truncating the extraction.

## API

### `POST /v1/extract`

Request: `multipart/form-data` with field `file`.

Response:

```json
{
  "content": ["line 1", "line 2"],
  "contentHash": "sha256:...",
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
  "traceId": "..."
}
```

### Health

- `GET /healthz`
- `GET /readyz`
- `GET /metrics`
