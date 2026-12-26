# Docmill documentation

Docmill is a pure-Go PDF library. It converts PDFs with embedded text to
Markdown. It also operates on PDFs: it copies and merges pages, serves large
documents by page range over HTTP, reads and fills forms, extracts images,
opens password-protected files, and creates and verifies digital signatures.
Each guide in this index covers one part of that scope.

## Use Docmill

- [Integration guide](integration.md): choose APIs, convert a PDF, open a PDF
  from a reader, configure extraction, copy pages, serve a PDF over HTTP,
  handle errors, and manage output and concurrency.
- [Guidance for consuming agents](agent-consumers.md): integrate Docmill or
  replace another library while preserving the application's contract.
- [Native PDF operations](pdf-operations.md): page copying and merging,
  page-ordered output for HTTP range requests, image formats, encryption,
  attachments, and active-content inspection.
- [Signature images, signing, and verification](signatures.md): visible image placement,
  cryptographic signing,
  signature metadata, byte integrity, certificate trust, and coverage.
- [CLI quick start](../README.md#usage): conversion and AcroForm commands. The
  other operations are Go APIs.
- Go API reference for
  [`pkg/pdf`](https://pkg.go.dev/github.com/ivanvanderbyl/docmill/v2/pkg/pdf),
  [`pkg/parser`](https://pkg.go.dev/github.com/ivanvanderbyl/docmill/v2/pkg/parser),
  and [`pkg/pdfhttp`](https://pkg.go.dev/github.com/ivanvanderbyl/docmill/v2/pkg/pdfhttp):
  published APIs for Markdown extraction, the native parser and its PDF
  operations, and the HTTP handler. Use `go doc` in your checkout for its exact
  version.

## Develop and evaluate Docmill

- [Repository agent guidance](../AGENTS.md): code style, ownership, validation,
  and rules for document-general extraction algorithms.
- [DPBench workflow](../benchmarks/dpbench/README.md): corpus setup, tool
  configuration, and cross-tool evaluation.
- [Native PDF operation validation](benchmarks/2026-11-09-native-pdf-operations.md),
  [signature operation validation](benchmarks/2026-11-09-signature-operations.md),
  [cryptographic signing validation](benchmarks/2026-11-09-pdf-signing.md),
  [page-ordered output validation](benchmarks/2026-12-17-page-ordered-output.md),
  [shared resource dictionary validation](benchmarks/2026-12-18-page-ordered-shared-resources.md),
  [resource dictionary cost validation](benchmarks/2026-12-19-page-ordered-resource-dictionary-cost.md),
  and [repeated resource entry validation](benchmarks/2026-12-26-page-ordered-repeated-resource-entries.md):
  dated evidence with its scope and limits.
- [Historical incident regressions](pdf-incident-regressions.md): public
  regression cases and what they establish.
- [Observability](../deploy/observability/README.md): OpenTelemetry setup and
  signals.

Documents under `plans/` and `research/` record proposals and investigations.
They do not establish current API availability. Benchmark reports describe the
versions, hardware, and datasets recorded in each report.
