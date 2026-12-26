package parser

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/document"
)

// PageSelection identifies zero-based pages to copy, in output order. Repeated
// indices produce independent page dictionaries with the same content.
type PageSelection struct {
	Document *Document
	Pages    []int
}

// WritePages writes a new PDF containing the selected zero-based pages. It
// leaves the source unchanged and excludes unselected page content. Catalog
// metadata, outlines, document attachments, and document-level form trees are
// not copied. Page resources, annotations, and inherited attributes are copied.
func (d *Document) WritePages(ctx context.Context, w io.Writer, pages []int) error {
	if d == nil {
		return fmt.Errorf("write pages: nil document")
	}
	return d.doc.WritePages(ctx, w, pages)
}

// WritePageRange writes pages in the zero-based half-open interval [start,end).
// An empty or out-of-bounds interval returns an error without writing output.
func (d *Document) WritePageRange(ctx context.Context, w io.Writer, start, end int) error {
	if d == nil || d.doc == nil {
		return fmt.Errorf("write page range: nil document")
	}
	if start < 0 || end <= start || end > d.doc.GetPageCount() {
		return fmt.Errorf("write page range: invalid range [%d,%d)", start, end)
	}
	pages := make([]int, end-start)
	for i := range pages {
		pages[i] = start + i
	}
	return d.WritePages(ctx, w, pages)
}

// WritePageSelections writes one PDF by concatenating page selections. Page
// indices are zero-based and each selection may reorder or repeat pages.
// The same catalog-level exclusions as WritePages apply.
func WritePageSelections(ctx context.Context, w io.Writer, selections []PageSelection) error {
	internal := make([]document.PageSelection, len(selections))
	for i, s := range selections {
		if s.Document == nil {
			return fmt.Errorf("write page selections: nil document at %d", i)
		}
		internal[i] = document.PageSelection{Document: s.Document.doc, Pages: s.Pages}
	}
	return document.WritePageSelections(ctx, w, internal)
}

// MergePDFs combines all pages from the supplied PDFs into one PDF, in input
// order. It copies page-level structures as described by WritePages; it does
// not combine catalog-level metadata, outlines, attachments, or form trees.
func MergePDFs(ctx context.Context, inputs ...[]byte) ([]byte, error) {
	selections := make([]PageSelection, 0, len(inputs))
	backend := &Backend{}
	for _, data := range inputs {
		opened, err := backend.OpenBytes(ctx, data)
		if err != nil {
			return nil, err
		}
		d := opened.(*Document)
		pages := make([]int, d.doc.GetPageCount())
		for i := range pages {
			pages[i] = i
		}
		selections = append(selections, PageSelection{Document: d, Pages: pages})
	}
	var out bytes.Buffer
	if err := WritePageSelections(ctx, &out, selections); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// PageOrderedLayout locates the page sections of a PDF written by
// WritePageOrdered.
type PageOrderedLayout struct {
	// PageOffsets holds one byte offset per page plus a final entry that ends
	// the last page section. Zero-based page i occupies the bytes
	// [PageOffsets[i], PageOffsets[i+1]). Bytes from the final entry to the end
	// of the file hold objects shared between pages, document-level objects,
	// the page dictionaries and page tree, and the cross-reference stream.
	PageOffsets []int64
}

// PageCount returns the number of page sections.
func (l PageOrderedLayout) PageCount() int {
	return max(len(l.PageOffsets)-1, 0)
}

// ByteRange returns the contiguous bytes that hold the page sections in the
// zero-based half-open page interval [start,end).
func (l PageOrderedLayout) ByteRange(start, end int) (offset, length int64, err error) {
	if start < 0 || end <= start || end > l.PageCount() {
		return 0, 0, fmt.Errorf("page byte range: invalid range [%d,%d)", start, end)
	}

	return l.PageOffsets[start], l.PageOffsets[end] - l.PageOffsets[start], nil
}

// WritePageOrdered writes the whole document with the objects that only one
// page uses stored contiguously, and returns where each page's objects start.
// A reader that loads the file with HTTP range requests can then fetch those
// objects for any page interval as one byte range.
//
// A page uses the objects its dictionary references and the objects referenced
// by the attributes it inherits from the page tree, such as Resources.
//
// When a page's resource dictionary lists a font or an XObject that the page's
// content does not use, the output can give that page its own resource
// dictionary without that entry, as a new object numbered after the last
// object of the source. A resource dictionary that many pages share therefore
// does not make every font and image a shared object. A page gets its own
// dictionary only when the removed entries reach more bytes of stream data,
// such as embedded font programs and image data, than the dictionary adds to
// the output. A page also keeps its resource dictionary when its use cannot be
// established, for example when a content stream does not decode. A large
// entry that several of the new dictionaries repeat, such as a dictionary of
// patterns, is stored once as another new object that they refer to. The open
// document is not modified.
//
// Unlike WritePages, the output keeps every page and the catalog-level
// structures, with the same object numbers as WritePDF. Objects used by more
// than one page, such as fonts, are stored once after the page sections and
// are not part of any page's byte range. Page dictionaries and the page tree
// are stored together near the end of the file. Non-stream objects are packed
// into object streams, so the output declares PDF 1.5 or later. Like WritePDF,
// the output is unencrypted and does not preserve digital signatures. Output
// is streamed to w, so an error after validation can leave partial output.
func (d *Document) WritePageOrdered(ctx context.Context, w io.Writer) (PageOrderedLayout, error) {
	if d == nil {
		return PageOrderedLayout{}, fmt.Errorf("write page-ordered PDF: nil document")
	}
	layout, err := d.doc.WritePageOrdered(ctx, w)
	if err != nil {
		return PageOrderedLayout{}, err
	}

	return PageOrderedLayout{
		PageOffsets: layout.PageOffsets,
	}, nil
}
