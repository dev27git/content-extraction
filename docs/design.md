# Design

## Overview

The service is a synchronous HTTP content extraction API written in Go. It receives a multipart upload, reads the file into a bounded in-memory buffer, detects MIME type and source-code characteristics, chooses the fastest reliable extraction path, normalizes content into lines, computes a deterministic hash, builds metadata, and returns JSON with the active trace ID.

The core design balances two competing needs:

- Low latency for common file types.
- Broad support for many document formats.

To do that, the service uses native parsers for fast and predictable paths, then uses Apache Tika as a sidecar for richer formats and unknown document types.

## Key Design Decisions

### Synchronous API

All extraction is synchronous. The service does not expose job creation, polling, callbacks, or durable work queues.

Reason:

- DLP workflows often need a decision during the current request.
- The public contract is simple for callers.

Tradeoff:

- OCR and some Tika-backed files can exceed the 600 ms latency SLO.
- The service records SLO violations instead of returning partial results or forcing async behavior.

### 600 ms As SLO, Not Hard Timeout

The service treats `SLO_MS` as an observability threshold. It does not cancel extraction when that threshold is crossed.

Reason:

- A hard 600 ms timeout caused incomplete parsing and bad fallback behavior for some PDF and Office files.
- Returning binary-looking content is worse than returning a slower, correct result.

Implementation:

- `Result.SLOExceeded` is computed from actual duration.
- Logs include SLO violation events.
- Prometheus records SLO violations.
- Spans include `slo.exceeded` and `duration.ms`.

### Native Fast Paths First

Native extraction is used when it is reliable and materially faster than Tika.

Native fast paths:

- Text-like files.
- Source-code files.
- OOXML Word files: `.docx`, `.docm`.
- OOXML Excel files: `.xlsx`, `.xlsm`.
- OOXML PowerPoint files: `.pptx`, `.pptm` through generic XML text extraction.
- Selected PDFs where native extraction produces human-looking text.
- Images through local OCR when enabled.

Reason:

- Avoiding Tika round trips gives the best chance of meeting the 600 ms SLO.
- Native OOXML extraction gives better row and paragraph control for DLP content.

### Tika Sidecar For Broad Coverage

Apache Tika handles file types that are hard to parse correctly in native Go code.

Preferred Tika paths:

- PDF when Tika fallback is enabled.
- Legacy Office files: `.doc`, `.xls`, `.ppt`.
- RTF.
- OpenDocument formats.
- Unknown rich document formats.

Reason:

- Tika has broad parser coverage and mature metadata extraction.
- Building complete parsers for every document family in this service would be fragile and slow.

### No Binary Garbage In Responses

The service must avoid returning compressed bytes, raw image bytes, or unreadable binary strings as extracted content.

Design rules:

- Images use OCR when enabled.
- Images return an empty content list if OCR is disabled or fails.
- PDFs do not use printable-string fallback.
- Native PDF extraction validates human-looking text before accepting it.
- Unknown binaries may use bounded printable strings only as a last resort.

### Line-Oriented Output

The service returns `[]string`, where every entry is an extracted line.

Rules:

- Drop empty lines.
- Trim leading and trailing whitespace.
- Preserve order from the extractor.
- Preserve table rows as one string per row when possible.
- Use tab characters between table cells.
- Do not split each word into a separate string.

Reason:

- DLP scanning often needs line-level evidence.
- Word-level output loses document structure and creates very large payloads.

### MSIP Labels Are Identifier-Only

`metadata.msipLabels` returns only label IDs or GUIDs.

Excluded values:

- Label display names.
- Enabled flags.
- Owners.
- Site IDs.
- Assignment methods.
- Dates.
- Content bit fields.

Reason:

- The caller asked for the unique ID attached to the MSIP label.
- Returning name, owner, and enabled values mixes unrelated metadata into a field that is expected to contain identifiers.

## Request Processing Flow

```mermaid
flowchart TD
  A["HTTP POST /v1/extract"] --> B["Read multipart file with max-size guard"]
  B --> C["Normalize MIME type"]
  C --> D["Detect source code"]
  D --> E{"Text/source fast path?"}
  E -- "yes" --> F["Use native text bytes"]
  E -- "no" --> G{"Image file?"}
  G -- "yes" --> H["Run OCR if enabled"]
  G -- "no" --> I{"Prefer Tika?"}
  H --> J{"OCR returned text?"}
  J -- "yes" --> N["Clean and split lines"]
  J -- "no" --> I
  I -- "yes" --> K["Call Tika /rmeta/text"]
  I -- "no" --> L["Native bounded extraction"]
  K --> M{"Tika returned text?"}
  M -- "yes" --> N
  M -- "no" --> L
  L --> O{"Native returned text?"}
  O -- "yes" --> N
  O -- "no" --> P["Final Tika attempt or safe fallback"]
  P --> N
  F --> N
  N --> Q["Compute sha256 over joined lines"]
  Q --> R["Build metadata"]
  R --> S["Record metrics and span attributes"]
  S --> T["Return JSON response"]
```

## Extraction Strategy

### Text And Source Code

Detection:

- MIME type starts with `text/`.
- Known text-like application MIME types.
- Source-code extension.
- Source-code MIME prefix.
- Textual sample with source-code signals.

Extraction:

- Use uploaded bytes directly when UTF-8 and not binary-looking.
- Split into lines.
- Detect source code before metadata building.

Category behavior:

- Source code always returns `Product/SourceCode`.

### DOCX And DOCM

Extraction:

- Open the OOXML ZIP package.
- Read Word text parts:
  - `word/document.xml`
  - headers
  - footers
  - footnotes
  - endnotes
  - comments
- Parse only visible text runs from `w:t`.
- Ignore field instruction text such as `DOCPROPERTY`.
- Treat paragraphs as lines.
- Treat table rows as tab-separated lines.
- Merge text runs inside a paragraph so words are not split.

Metadata:

- Read `docProps/` XML.
- Read MSIP or sensitivity metadata XML parts when present.

### XLSX And XLSM

Extraction:

- Open the OOXML ZIP package.
- Parse shared strings.
- Parse worksheet XML files in sheet order.
- Convert each non-empty row into one tab-separated line.
- Trim trailing empty cells.

Metadata:

- Read `docProps/` XML.
- Detect MSIP metadata rows when the row has a property-string cell and value cell.
- Return only identifier-like MSIP labels.

### PPTX And PPTM

Extraction:

- Open the OOXML ZIP package.
- Read slide XML content parts.
- Extract XML character data.

Known limitation:

- Current native PPTX support is generic text extraction rather than full shape-order reconstruction.
- Tika can be used for broader PowerPoint parsing if native output is insufficient.

### PDF

Extraction:

- Prefer Tika when fallback is enabled because PDF structure varies widely.
- Native fallback uses:
  - `ledongthuc/pdf` text rows.
  - Decoded PDF text streams.
  - Literal-string extraction.
- Native output is accepted only when it looks like human-readable text.

Guardrails:

- Do not return compressed stream bytes.
- Do not return replacement-character-heavy text.
- Do not use generic printable-string fallback for PDFs.

### Images

Extraction:

- Detect raster image formats by MIME type or extension.
- Prepare image for OCR by flattening transparency onto white and downscaling large dimensions.
- Call configured OCR command, default `tesseract`.
- Clean OCR output and drop very short or low-signal lines.

Known limitation:

- OCR is CPU-heavy and often exceeds 600 ms.
- Accuracy depends on image quality, resolution, fonts, and screenshot layout.

### Legacy And Unknown Documents

Extraction:

- Use Tika for legacy Office, OpenDocument, RTF, and unknown rich documents.
- If Tika is unavailable or returns no text, try native bounded extraction.
- For unknown binary files, use printable strings only if it avoids binary-looking noise.

## Metadata Design

Metadata is built after extraction because Tika and native extractors can contribute metadata.

Default metadata:

```json
{
  "category": "Document",
  "subCategory": "General",
  "msipLabels": [],
  "mimeType": "...",
  "fileName": "...",
  "sizeBytes": 0
}
```

Category resolution:

1. Start with `Document/General`.
2. If source code, force `Product/SourceCode`.
3. Otherwise, use available `category`, `dc:subject`, or `subject` metadata when present.
4. Otherwise, keep defaults.

Subcategory resolution:

1. Start with `General`.
2. If source code, force `SourceCode`.
3. Otherwise, use `subcategory` or `sub-category` metadata when present.
4. Otherwise, keep default.

MSIP label resolution:

1. Normalize metadata keys to lowercase token form.
2. Ignore non-identifier fields such as name, owner, enabled, method, date, site, action, and content bits.
3. Accept only identifier-style keys.
4. Split semicolon-delimited values.
5. Trim, deduplicate, and sort.

## Hash Design

The content hash is computed over the returned content list, not the original file bytes.

Algorithm:

```go
hashInput := strings.Join(content, "\n")
sum := sha256.Sum256([]byte(hashInput))
contentHash := "sha256:" + hex.EncodeToString(sum[:])
```

Reason:

- Hash represents the normalized extraction result.
- Same visible content produces the same hash even when original file metadata differs.
- Callers can use the hash to compare extracted-content equivalence.

## MIME Design

MIME normalization order:

1. Use multipart-provided content type if it is specific.
2. Use known extension mapping for Office and PDF types.
3. Use Go extension MIME lookup when specific.
4. Use `http.DetectContentType`.
5. If detection is generic and bytes look textual, return `text/plain; charset=utf-8`.

Reason:

- Browsers and clients often upload Office files as `application/octet-stream`.
- Extension mapping prevents misclassifying ZIP-based Office files.

## Observability Design

Tracing:

- The HTTP mux is wrapped with `otelhttp`.
- Handler span: `handler.extract`.
- Service span: `extract.service`.
- Native extraction span: `extract.native` or `extract.native.bounded`.
- Tika span: `tika.extract`.
- OCR span: `extract.image_ocr`.

Important attributes:

- `file.name`
- `file.size`
- `file.mime_type`
- `source_code`
- `content.lines`
- `content.hash`
- `duration.ms`
- `slo.exceeded`

Metrics:

- `content_extractions_total{mime_type,status}`
- `content_extraction_duration_seconds{mime_type,status}`
- `content_extraction_slo_exceeded_total{mime_type}`

Statuses:

- `ok`
- `slo_exceeded`
- `error`

## Error Handling Design

Client errors:

- Bad multipart request: `400`.
- Missing file field: `400`.
- File over max size: `413`.

Extraction errors:

- Fatal extraction errors return `502`.
- Extractor-specific failures may fall back to another path.
- Tika unavailability is surfaced through `/readyz`.

Fallback rules:

- Prefer slower correct extraction over fast incorrect extraction.
- Never fall back to binary-looking text for images or PDFs.
- Return empty content when no safe extraction exists.

## Performance Design

Performance levers:

- Avoid Tika for text and source code.
- Avoid Tika for native OOXML when native extraction is accurate enough.
- Keep one pooled Tika HTTP client with idle connections.
- Limit internal ZIP part reads.
- Use line splitting and hashing in linear time.
- Avoid full layout reconstruction.

SLO realities:

- Text/source code should generally be far below 600 ms.
- Representative native DOCX and XLSX files should generally be near or below 600 ms.
- Tika-backed PDF and legacy Office can vary widely.
- OCR is expected to be slower and should be tracked as SLO-exceeded when needed.

## Design Constraints

- The service reads each uploaded file into memory up to `MAX_FILE_BYTES`.
- The current process has no durable queue.
- Tika is a network sidecar dependency.
- OCR uses a local executable and temporary file.
- Broad file-type support depends partly on Tika parser coverage.

## Future Design Options

Possible improvements:

- Add streaming upload spooling to disk for large files.
- Add async extraction mode for expensive OCR and large Tika workloads.
- Add file-type-specific worker pools and concurrency limits.
- Add cache by original file hash.
- Add native PPTX shape-order parser.
- Add native DOC binary support if required.
- Add optional high-accuracy OCR service integration.
- Add redaction controls for logs and spans.
- Add extraction confidence per line or per file.
