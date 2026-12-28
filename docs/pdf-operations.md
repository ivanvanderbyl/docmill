# Native PDF operations

The native `parser.Backend` supports PDF page copying, merging, page-ordered
output for HTTP range requests, image extraction, attachment enumeration, and
password-protected documents. These APIs operate in
memory and do not require pdfcpu or a PDFium shared library. For installation,
complete examples, ownership, and error handling, start with the
[integration guide](integration.md).

Open a document and obtain its native operations:

```go
backend := &parser.Backend{}
opened, err := backend.OpenBytes(ctx, input)
if err != nil {
    return err
}
defer opened.Close()
doc := opened.(*parser.Document)
```

`backend.OpenReader(ctx, reader)` opens the same document from an `io.Reader`,
such as a Cloud Storage object reader. See
[Open a PDF from a reader](integration.md#open-a-pdf-from-a-reader) for its
reading contract.

## Copy and merge pages

`doc.WritePages(ctx, writer, []int{2, 0, 2})` copies the third, first, and third
pages in that order. Indices are zero-based. Duplicate selections create separate
page dictionaries. `doc.WritePageRange(ctx, writer, 0, 3)` copies the first three
pages; its end index is exclusive. Empty and out-of-range selections return an
error before writing output.

The writer preserves page contents, resources, annotations, and inherited
MediaBox, CropBox, Rotate, and Resources values. It remaps indirect references
into the new document. It does not copy catalog-level outlines, attachments,
metadata, or the AcroForm field tree. Do not use page copying to preserve an
interactive form's document-level behavior or a digital signature. Use
`doc.WritePDF` when you need to serialize the whole document. It also rewrites
the file and does not preserve digital signatures. See the
[signature guide](signatures.md) for operations on signed input.

`parser.WritePageSelections` combines selections from open native documents.
`parser.MergePDFs(ctx, first, second)` combines every page from PDF byte slices.
For password-protected inputs, open each document with its password and use
`WritePageSelections`.

## Serve page ranges over HTTP

A viewer that loads a PDF with HTTP range requests, such as PDF.js, downloads
only the bytes it needs for the pages on screen. How many bytes that is depends
on where the file stores each page's objects. `doc.WritePageOrdered(ctx, writer)`
rewrites the whole document so that the objects of each page are stored
together, and returns a `parser.PageOrderedLayout` that records where each page
starts.

The output has these parts, in file order:

1. One section per page, in page order. A section holds the objects that only
   that page uses, such as its content streams, images, and annotations.
2. Objects that more than one page uses, such as fonts. They are grouped by the
   first page that uses them.
3. Document-level objects, such as outlines, named destinations, the structure
   tree, and the AcroForm field tree.
4. The page dictionaries, the page tree, the catalog, and the cross-reference
   stream.

A page uses the objects that its dictionary references. It also uses the
objects referenced by the `Resources`, `MediaBox`, `CropBox`, and `Rotate`
values that it inherits from its nearest ancestor in the page tree. An
inherited object is stored in the page's section when one page inherits it, and
with the shared objects when several pages do.

A resource dictionary that serves many pages lists the fonts and XObjects of
all of them. A viewer that loads everything a page's resource dictionary lists,
as PDF.js does, would download all of those objects to show any one of those
pages. To prevent that, the writer reads each page's content to find the fonts
and XObjects that the page uses. When the page's resource dictionary lists a
font or an XObject that the page does not use, the writer can give the page its
own resource dictionary without that entry. A font or an image that only one
page uses is then stored in that page's section, even when the source lists it
in a dictionary that many pages share or inherit.

A page's own resource dictionary also adds bytes to the output. The dictionary
is stored in the page's section. Each new dictionary also adds a few bytes to
the page dictionaries and the cross-reference stream, which a viewer downloads
before it shows any page. The writer therefore gives a page its own resource
dictionary only when the removed entries reach more bytes of stream data than
the dictionary adds. Stream data is, for example, an embedded font program or
the data of an image. The writer does not count stream data that the page
still reaches through an entry that it keeps. A document whose unused entries
are fonts without embedded font programs keeps the resource dictionaries of
its source.

The writer applies these rules:

- It removes entries only from the `Font` and `XObject` categories. It keeps
  the entries of the other categories, such as `ExtGState`, `ColorSpace`,
  `Pattern`, and `Shading`, without change.
- A page uses a font or an XObject when the page's content selects it by name.
  A page also uses it when content nested in the page can select it from the
  page's resource dictionary. Nested content is a form XObject, an annotation
  appearance, a Type 3 font glyph, a tiling pattern, or a soft mask.
- When the writer cannot establish what a page uses, the page keeps its
  resource dictionary. One cause is a content stream that does not decode.
- A page can keep an entry that it does not use. The writer removes an entry
  only when it finds no use of it, and only from a page that gets its own
  resource dictionary.

The new resource dictionaries of pages that had the same resource dictionary
in the source repeat the entries that the writer does not change. When such an
entry is a dictionary or an array that the source stores inside the resource
dictionary, and it is more than about 128 bytes larger than a reference, the
writer stores it once as a new object. Each of those new resource dictionaries
then refers to that object. The object is stored with the objects that more
than one page uses. A smaller entry stays in each new resource dictionary, so
that a viewer gets it with the page's section.

The writer does not modify the open document. A new resource dictionary or a
new object for a repeated entry exists only in the output.

`layout.PageOffsets` has one entry per page and a final entry that ends the last
page section. `layout.ByteRange(start, end)` returns the offset and length of
the sections for the zero-based half-open page interval `[start, end)`.

Unlike `WritePages`, the output keeps every page and every catalog-level
structure, and each object of the source keeps its object number. A resource
dictionary that the writer creates for a page, and an object that it creates
for a repeated entry, are new objects, numbered after the last object of the
source. The writer packs non-stream
objects into compressed object streams and writes a cross-reference stream, so
the output declares PDF 1.5 or later. Like `WritePDF`, the output is
unencrypted and does not preserve digital signatures. `WritePageOrdered` writes
to the writer as it serialises, so a failed write can leave partial output.

The `pdfhttp` package serves the rewritten document:

```go
handler, err := pdfhttp.NewHandler(ctx, doc)
if err != nil {
	return fmt.Errorf("prepare PDF for range requests: %w", err)
}
mux := http.NewServeMux()
mux.Handle("/documents/report.pdf", handler)
```

The fragment uses `fmt`, `net/http`, and
`github.com/ivanvanderbyl/docmill/v2/pkg/pdfhttp`. It assumes `doc` is an open
`*parser.Document`.

`NewHandler` rewrites the document once and keeps the result in memory. The
source document and the rewritten copy are both in memory during that call.
`pdfhttp.NewHandlerFromReader(ctx, reader)` reads the PDF from an `io.Reader`
with the empty password and then does the same.
The handler holds only the rewritten copy, does not change after construction,
and serves concurrent requests. It answers `GET` and `HEAD` in two forms:

- Without a query, it serves the whole document. It supports `Range`,
  `If-Range`, and `If-None-Match`, and sends an `ETag` derived from the
  rewritten bytes. Point a range-loading viewer at this URL.
- With `start` and `end` query parameters, it serves the bytes of the page
  sections for the zero-based half-open page interval `[start, end)` as one
  response. The `Docmill-Byte-Range` response header gives the position of
  those bytes in the document as `bytes first-last/total`, where `last` is
  inclusive. An interval outside the document returns status 400.

A page-interval response is a part of the document, not a PDF that a viewer can
open. It holds the objects that only those pages use. A viewer also needs the
end of the file and any shared objects, which it gets from the whole-document
URL with range requests. Use a page-interval request to fetch pages ahead of
the viewer, for example the next ten pages, and supply those bytes when the
viewer asks for a range that they cover.

The handler does not authenticate requests, set cache lifetimes, or limit
document size. Apply those policies in your application.

Whether a page-ordered file reduces transfer depends on the source file. In the
[page-ordered output validation](benchmarks/2026-12-17-page-ordered-output.md),
PDF.js downloaded about one third as many bytes to show a page of a file that
groups objects by kind. It downloaded about one third more for one
5,364-page file that already stored each page's objects together. In the
[shared resource dictionary validation](benchmarks/2026-12-18-page-ordered-shared-resources.md),
PDF.js downloaded the whole 1,793 KB of a 15-page file whose pages inherit one
resource dictionary before the writer gave pages their own dictionaries, and
355 KB after. Measure your own documents before you adopt page-ordered output
for them.

## Extract images

`doc.ExtractImages(ctx, nil)` extracts images from all pages. Supply zero-based
page indices to restrict extraction. Each result includes its page index,
resource name, dimensions, encoding, and encoded bytes. Use `Decode()` to obtain a Go `image.Image`, or convert the result directly:

```go
pngBytes, err := extracted.PNG()
jpegBytes, err := extracted.JPEG(&jpeg.Options{Quality: 90})
```

`PNG()` preserves decoded pixels and transparency. `JPEG()` composites onto a
white background because JPEG has no alpha channel; nil options use Go's
standard default quality. JPEG encoding is lossy even for JPEG input. Both
methods decode `Data` rather than trusting the format and dimension fields,
and omit source metadata such as EXIF and ICC profiles. These methods convert
already-extracted images; they do not add support for raw PDF codecs.

Image extraction returns image resources rather than a rendered page. Page text,
vector graphics, clipping, image placement, and blending are not a page preview.
Use a renderer when a complete page preview is required.

Supported image features include Gray, RGB, CMYK, Indexed, RGB matrix/TRC and grayscale TRC ICC
profiles, 1/2/4/8/16-bit samples, decode arrays, color-key and image masks,
soft masks, matte correction, JPEG, and supported CCITT fax encodings. JBIG2,
JPEG 2000, ICC lookup-table profiles, CMYK ICC profiles, and unsupported
color spaces return an error. CalGray, CalRGB, Lab, Separation, DeviceN, mixed
Group 3 fax, and Group 3 fax without end-of-line markers are not supported.
Masks must match the image dimensions; mask resampling is not supported. Extraction does not silently omit an image when decoding fails.

## Password-protected documents

`backend.OpenBytesWithPassword(ctx, input, password)` accepts a user or owner
password. `OpenBytes` tries the empty password. `OpenReaderWithPassword` and
`OpenReader` do the same for an `io.Reader`. Use `errors.Is` to distinguish
`parser.ErrPasswordRequired`, `parser.ErrWrongPassword`,
`parser.ErrUnsupportedEncryption`, and `parser.ErrInvalidPDF`.

The standard security handler supports revisions 2 through 6 with RC4 or AES.
Revision 3 is accepted with a 40-bit key (`/V 1`) and with a longer key
(`/V 2`). For a revision 3 key shorter than 128 bits, PDF producers derive the
owner key in two different ways. The handler accepts an owner password under
the derivation in ISO 32000-1, which PDFium uses, and under the derivation that
Ghostscript, qpdf, and Poppler use.
Mixed stream and string crypt filters and unsupported security handlers return
an error. Identity crypt-filter configurations still require password
authentication; this is stricter than PDFium's no-encryption shortcut. `doc.IsEncrypted(ctx)` identifies encrypted inputs even when they
open with an empty user password. `WritePDF`, `WritePageOrdered`, and page-copy
operations write unencrypted output. Passwords and access permissions are not copied to that
output.

## Inspect uploads

`doc.Attachments(ctx)` lists metadata from the catalog's EmbeddedFiles name tree.
It does not decode attachment payloads. Attachment names are untrusted metadata;
do not use them as filesystem paths without validation.

`doc.HasActiveContent(ctx)` scans parsed indirect objects, including objects
outside the page tree, for EmbeddedFiles and JavaScript keys and JavaScript or
Launch names. This conservatively implements an upload policy. It is not a
sanitizer, malware scanner, or proof that a PDF is safe. A policy may reject a
file when attachments are present or this check returns true. Handle inspection
errors explicitly.

## Conformance references

The implementation references PDFium revision
[`6688c576fd851f4159c6fae39396da50939de110`](https://pdfium.googlesource.com/pdfium/+/6688c576fd851f4159c6fae39396da50939de110/):

- `fpdfsdk/fpdf_ppo.cpp`, `core/fpdfapi/edit/cpdf_pageexporter.cpp`, and
  `core/fpdfapi/edit/cpdf_pageorganizer.cpp`: page copying and reference mapping.
- `fpdfsdk/fpdf_attachment.cpp`, `core/fpdfdoc/cpdf_nametree.cpp`, and
  `core/fpdfdoc/cpdf_filespec.cpp`: attachment metadata and filename precedence.
- `core/fpdfdoc/cpdf_action.cpp`: action names used by upload inspection.
- `core/fpdfapi/parser/cpdf_security_handler.cpp` and `cpdf_crypto_handler.cpp`:
  password authentication and object decryption.
- `core/fpdfapi/page/cpdf_dib.cpp` and image color-space implementations:
  image samples, decoding, and transparency.

Tests construct small PDFs to isolate each contract. Independent QPDF checks
validate serialization and encrypted fixtures where documented in the tests.
