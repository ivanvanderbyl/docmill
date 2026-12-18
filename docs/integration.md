# Integrate Docmill in a Go application

Use Docmill to extract Markdown from PDFs with embedded text, inspect PDF
resources, write PDFs, or serve a PDF to a browser by page range. All of these
use the native Go parser. This guide targets Go application developers. For
individual operation contracts, see
[Native PDF operations](pdf-operations.md) and
[Signature images and verification](signatures.md).

## Choose the API

Import paths use the module prefix `github.com/ivanvanderbyl/docmill/v2`.

| Task | API | Result or constraint |
| --- | --- | --- |
| Convert a PDF to Markdown | `parser.NewBackend`, then `pdf.ExtractMarkdown` | Extracts embedded text and reconstructs document structure; no OCR. |
| Read page count, dimensions, or text | `pdf.Document` and `pdf.Page` | Common backend interfaces. |
| Open a PDF from an `io.Reader`, such as a Cloud Storage object or an in-memory reader | `(*parser.Backend).OpenReader` or `OpenReaderWithPassword` | Reads the whole source into memory without a size limit; see [Open a PDF from a reader](#open-a-pdf-from-a-reader). |
| Open an encrypted PDF | `(*parser.Backend).OpenBytesWithPassword` | Returns a `pdf.Document` backed by the native parser. |
| Copy, reorder, or truncate pages | `(*parser.Document).WritePages` or `WritePageRange` | Creates a new PDF with page-level content. |
| Merge PDFs | `parser.MergePDFs` or `WritePageSelections` | Copies pages; does not merge document-level form trees. |
| Serve a large PDF to a range-loading viewer | `(*parser.Document).WritePageOrdered`, `pdfhttp.NewHandler` | Rewrites the whole document with each page's objects stored together; see [page ranges over HTTP](pdf-operations.md#serve-page-ranges-over-http). |
| Extract image resources | `(*parser.Document).ExtractImages` | Encoded PNG/JPEG resources, not rendered page screenshots. |
| Read or fill AcroForm values | `AcroFormValues`, `SetAcroFormValues`, `WritePDF` | Filling changes in-memory values; save explicitly. |
| Read form geometry and labels | `(*parser.Page).FormFieldBoxes` | Includes unfilled fields and individual widgets. |
| Inspect attachment metadata or active content | `Attachments`, `HasActiveContent` | Inspection results for an application policy; no sanitisation. |
| Place an image, sign a PDF, or verify a signature | See [signature APIs](signatures.md) | Image placement, cryptographic signing, byte integrity, and certificate trust have distinct contracts. |

The CLI exposes PDF/JSON conversion, AcroForm commands, and benchmarking.
Use the Go APIs for the additional operations in this table.

The extra PDF operations belong to `*parser.Document`; they are not methods on
the smaller `pdf.Document` interface. When you open with `*parser.Backend`, the
returned document has this native type. Do not assume that type when your
application accepts arbitrary backend implementations.

## Select a dependency version

Pin the module version in your application's `go.mod` and commit `go.sum`.
Confirm that the selected version contains each API you use. Documentation in a
checkout describes that checkout; it does not establish that the same APIs have
been released in the module proxy.

For development against a local checkout, add a temporary module replacement:

```bash
go mod edit -replace=github.com/ivanvanderbyl/docmill/v2=/absolute/path/to/docmill
```

Remove the local replacement before publishing a consumer that must build on
other machines. The current repository requires Go 1.27.

## Convert a PDF to Markdown

This complete program reads a PDF, converts it with the default extraction
options, and writes Markdown to standard output:

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser"
	"github.com/ivanvanderbyl/docmill/v2/pkg/pdf"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: convert input.pdf")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return fmt.Errorf("read PDF: %w", err)
	}

	backend := parser.NewBackend()
	defer backend.Close()

	doc, err := backend.OpenBytes(ctx, data)
	if err != nil {
		return fmt.Errorf("open PDF: %w", err)
	}
	defer doc.Close()

	markdown, err := pdf.ExtractMarkdown(ctx, doc)
	if err != nil {
		return fmt.Errorf("extract Markdown: %w", err)
	}
	_, err = fmt.Fprint(os.Stdout, markdown)
	return err
}
```

The native backend parses in memory. Its close methods currently release no
external resources, but retaining the close calls keeps the consumer compatible
with the interface lifecycle.

### Set extraction options explicitly

`ExtractMarkdown` enables reading order, paragraph/list structure, headings,
and table detection. Inline bold, italic, and code formatting is disabled.

`ExtractMarkdownWithOptions` uses the options you supply; it does not merge
boolean fields with the defaults. To preserve default features while enabling
inline formatting and limiting page concurrency:

```go
markdown, err := pdf.ExtractMarkdownWithOptions(ctx, doc, pdf.ExtractionOptions{
	DetectTables:           true,
	ReadingOrder:           true,
	DetectStructure:        true,
	DetectHeadings:         true,
	EnableInlineFormatting: true,
	MaxParallelPages:       2,
})
```

`MaxParallelPages: 1` selects serial extraction. Values at or below zero use a
bounded default based on `GOMAXPROCS`, capped at 12 workers and the page count.
Bound document concurrency in your service as well as page concurrency within
each conversion.

An empty Markdown result does not establish that the PDF is empty. Image-only
pages have no embedded text to extract. Route documents requiring OCR to an
OCR-capable component; Docmill does not perform OCR.

## Open a PDF from a reader

`OpenBytes` takes a byte slice. When the PDF comes from another source, such as
a Cloud Storage object, a file, or an HTTP request body, pass its `io.Reader`
to `OpenReader`. This fragment opens a Cloud Storage object:

```go
func openObject(ctx context.Context, client *storage.Client, bucket, name string) (*parser.Document, error) {
	reader, err := client.Bucket(bucket).Object(name).NewReader(ctx)
	if err != nil {
		return nil, fmt.Errorf("open object: %w", err)
	}
	defer reader.Close()

	if reader.Attrs.Size > maxPDFBytes {
		return nil, fmt.Errorf("object is %d bytes, above the %d byte limit", reader.Attrs.Size, maxPDFBytes)
	}

	opened, err := (&parser.Backend{}).OpenReader(ctx, reader)
	if err != nil {
		return nil, fmt.Errorf("open PDF: %w", err)
	}

	return opened.(*parser.Document), nil
}
```

The fragment uses `context`, `fmt`, `cloud.google.com/go/storage`, and
`github.com/ivanvanderbyl/docmill/v2/pkg/parser`. `maxPDFBytes` is a limit that
your application chooses. Docmill does not depend on the Cloud Storage client.
`OpenReader` accepts any `io.Reader`, so the same call opens a `*bytes.Reader`,
an `*os.File`, or a request body:

```go
opened, err := backend.OpenReader(ctx, bytes.NewReader(data))
```

`OpenReader` has these properties:

- It reads the source to the end and holds the whole PDF in memory. It does not
  limit how much it reads. Bound an untrusted source before the call.
- It does not close the reader. Close the reader in your code when the reader
  needs closing.
- It returns an error from the reader wrapped, so `errors.Is` and `errors.As`
  identify it. It does not parse the bytes that it read before the error.
- It stops when the context is cancelled, before its next read from the source.
  It does not interrupt a read that has already started. Pass the same context
  to the source when the source accepts one, as `NewReader` does in the
  fragment.

The size check in the fragment uses the size that Cloud Storage reports. For a
source that reports no size, or a size that you do not trust, wrap the source
with `http.MaxBytesReader(nil, source, maxPDFBytes)`. `OpenReader` then returns
an error that matches `*http.MaxBytesError` when the source is larger.

`OpenReaderWithPassword` opens a password-protected PDF from a reader.
`OpenReader`, `OpenReaderWithPassword`, and `pdfhttp.NewHandlerFromReader` are
not in module version v2.0.13 or earlier.

## Open a password-protected document

```go
backend := &parser.Backend{}
opened, err := backend.OpenBytesWithPassword(ctx, input, password)
if err != nil {
	return fmt.Errorf("open PDF: %w", err)
}
defer opened.Close()
doc := opened.(*parser.Document)
```

Use `errors.Is` on returned or wrapped errors:

| Error | Consumer response |
| --- | --- |
| `parser.ErrPasswordRequired` | Request a password if the application supports encrypted input. |
| `parser.ErrWrongPassword` | Report that the supplied password did not authenticate. |
| `parser.ErrUnsupportedEncryption` | Report an unsupported encryption scheme. |
| `parser.ErrInvalidPDF` | Report a PDF that could not be parsed. |
| Context cancellation or deadline error | Stop the operation and propagate the caller's cancellation. |

`OpenBytes` tries the empty password. An encrypted PDF can therefore open
successfully without a supplied password. Call `IsEncrypted` when that distinction
matters to your application. Handle errors from later reads too: some objects
are decoded lazily.

## Copy pages and save output

The following fragment writes the third page, followed by the first page twice:

```go
var output bytes.Buffer
if err := doc.WritePages(ctx, &output, []int{2, 0, 0}); err != nil {
	return fmt.Errorf("copy PDF pages: %w", err)
}
if err := os.WriteFile("selected.pdf", output.Bytes(), 0600); err != nil {
	return fmt.Errorf("save PDF: %w", err)
}
```

The fragment uses `bytes`, `fmt`, and `os`. It assumes `doc` is an open
`*parser.Document` with at least three pages.

Indices are zero-based. `WritePageRange(ctx, writer, start, end)` uses an exclusive
end index: `[0, 3)` means the first three pages. A nil selection passed to
`ExtractImages` means all pages; a nil or empty page selection passed to
`WritePages` is invalid.

Page copying retains page content, resources, annotations, and inherited page
attributes. It excludes document-level outlines, attachments, metadata, and the
AcroForm field tree. It is not a way to preserve interactive forms or digital
signatures. Whole-document `WritePDF` also rewrites the file and does not preserve
existing digital signatures. `WritePageOrdered` has the same effect on
signatures.

`WritePDF`, `WritePageOrdered`, page copying, and image stamping produce
unencrypted output. Decide whether plaintext output is acceptable before
exporting an encrypted input, and before serving it with `pdfhttp`.
These operations leave the source document unchanged; `SetAcroFormValues` changes
its in-memory form state.

For a file destination, write to a buffer or temporary file and publish it only
after the operation succeeds. An `io.Writer` error can leave partial output.
Reopen saved output when validating the file that will be delivered.

## Serve a large PDF over HTTP

A PDF viewer that loads by HTTP range request, such as PDF.js, downloads only
the bytes it needs for the pages on screen. `pdfhttp.NewHandler` rewrites a
document so that each page's objects are stored together, which can reduce
those bytes, and serves the result. `WritePageOrdered` and the `pdfhttp`
package are available from module version v2.0.12.

This complete program serves one PDF at `http://localhost:8080/document.pdf`:

```go
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser"
	"github.com/ivanvanderbyl/docmill/v2/pkg/pdfhttp"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: serve input.pdf")
	}
	handler, err := newDocumentHandler(ctx, args[0])
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("/document.pdf", handler)

	return http.ListenAndServe("localhost:8080", mux)
}

func newDocumentHandler(ctx context.Context, path string) (*pdfhttp.Handler, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read PDF: %w", err)
	}

	backend := parser.NewBackend()
	defer backend.Close()

	doc, err := backend.OpenBytes(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("open PDF: %w", err)
	}
	defer doc.Close()

	handler, err := pdfhttp.NewHandler(ctx, doc.(*parser.Document))
	if err != nil {
		return nil, fmt.Errorf("prepare PDF for range requests: %w", err)
	}

	return handler, nil
}
```

The handler answers two kinds of request:

```bash
# A byte range of the whole document, as a range-loading viewer requests it.
curl -s -o /dev/null -D - -H 'Range: bytes=0-1023' http://localhost:8080/document.pdf

# The bytes of the first two pages, as one response.
curl -s -o pages.bin -D - 'http://localhost:8080/document.pdf?start=0&end=2'
```

The first request returns status 206 with a `Content-Range` header. The second
returns status 200 with a `Docmill-Byte-Range` header that gives the position
of the returned bytes in the document. Page indices are zero-based and `end` is
exclusive. A page-interval response is a part of the document, not a PDF that a
viewer can open.

Before you serve a document this way, check these consequences:

- The served copy is unencrypted and does not preserve digital signatures.
- The handler keeps one rewritten copy of the document in memory until your
  application releases the handler. The source bytes and the open document are
  not retained after `NewHandler` returns.
- The handler does not authenticate requests, set cache lifetimes, or limit
  document size.
- The reduction in transfer depends on how the source file orders its objects.
  A file that already stores each page's objects together can need more bytes
  after the rewrite.

When the PDF is not a local file, `pdfhttp.NewHandlerFromReader` reads it from
an `io.Reader` and builds the handler in one call. This fragment serves a Cloud
Storage object:

```go
func newObjectHandler(ctx context.Context, client *storage.Client, bucket, name string) (*pdfhttp.Handler, error) {
	reader, err := client.Bucket(bucket).Object(name).NewReader(ctx)
	if err != nil {
		return nil, fmt.Errorf("open object: %w", err)
	}
	defer reader.Close()

	return pdfhttp.NewHandlerFromReader(ctx, reader)
}
```

`NewHandlerFromReader` reads under the same contract as `OpenReader`, so apply
the size limit described in [Open a PDF from a reader](#open-a-pdf-from-a-reader).
It tries the empty password. For a PDF that needs a password, call
`OpenReaderWithPassword` and pass the document to `NewHandler`.

See [page ranges over HTTP](pdf-operations.md#serve-page-ranges-over-http) for
the file layout, the response contract, and the measured results.

## Manage ownership and concurrency

- Pass a request-scoped context through opening, extraction, inspection, and
  export. Cancellation is checked at operation boundaries and during some
  traversal loops; it is not a hard CPU or memory limit.
- Apply input-size and concurrent-job limits before loading untrusted files.
  The public APIs hold the whole PDF in memory, whether you supply a byte slice
  or a reader, and `OpenReader` does not limit how much it reads. Image
  extraction can allocate decoded pixels in addition to the source PDF.
- Read-only text, image, attachment, form-value, and active-content operations
  can share a native document. Full, page-ordered, and selected-page exports
  are covered by the same concurrent-read regression tests.
- A `pdfhttp.Handler` does not change after construction and serves concurrent
  requests. Each handler holds a full rewritten copy of its document, so bound
  the number and size of the documents that your service keeps handlers for.
- Serialise form mutations with reads and exports, or use separate document
  instances. Do not infer concurrent-mutation support from concurrent-read tests.
- Treat returned data as caller-owned results. Do not modify shared results
  while another goroutine reads them.

## Handle unsupported operations

Image decoding supports a defined set of codecs, colour spaces, and masks.
Extraction returns an error for unsupported images rather than silently
omitting them. See the [image support list](pdf-operations.md#extract-images)
before selecting an application fallback.

`Attachments` returns metadata, not extracted attachment payloads.
`HasActiveContent` reports a conservative set of declarations and actions; a
false result does not certify a document as safe. Keep application acceptance
policy separate from parsing success.

For signatures, check the [verification contract](signatures.md) before accepting
an output. A non-empty list, intact signed bytes, a trusted certificate chain,
and coverage of the current PDF are separate conditions.

## Verify an integration change

Use consumer-level tests with your representative PDFs. Check both success and
failure paths: password errors, invalid ranges, unsupported images, cancelled
requests, and output writer failures as relevant to the features you use.
For exports, reopen the output and assert the pages, text, forms, or image data
your application needs to retain.

When replacing another PDF library, record its observable contract first.
Compare page numbering, empty-input handling, error classification, retained
metadata, encryption, and signature behaviour explicitly. Parser recovery is not
proof that two libraries interpret every malformed PDF identically.

For changes to Docmill itself, follow [repository guidance](../AGENTS.md),
run `task check`, and use its paired native benchmark protocol when extraction
speed or output can change.
