// Package pdfhttp serves a PDF over HTTP so that a browser can show any page
// range of a large document without downloading the whole file.
//
// A Handler holds one document rewritten by parser.Document.WritePageOrdered:
// the objects that only one page uses are contiguous, and the structure needed
// to locate pages sits at the end of the file. A viewer that loads PDFs with
// HTTP range requests, such as PDF.js, can then reach a page's own objects in
// one range. How much less it downloads depends on how the source file was
// ordered.
package pdfhttp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser"
)

// ByteRangeHeader is the response header that locates a page-range response
// inside the full document. Its value uses the Content-Range syntax,
// "bytes first-last/total", with an inclusive last byte.
const ByteRangeHeader = "Docmill-Byte-Range"

const (
	startParam = "start"
	endParam   = "end"
)

// Handler serves one page-ordered PDF from memory. It is immutable after
// construction and safe for concurrent requests.
//
// GET and HEAD without a query serve the whole document and honour Range,
// If-Range, and conditional headers, which is all a range-loading viewer
// needs.
//
// GET and HEAD with start and end query parameters serve the bytes of the
// zero-based half-open page interval [start,end) as one response. The
// ByteRangeHeader response header gives their position in the document, so a
// client can hand them to its viewer before the viewer asks for them. These
// bytes hold the objects only those pages use. Objects shared between pages
// and the document structure are in the remainder of the file after the last
// page and are fetched with ordinary range requests.
type Handler struct {
	data   []byte
	layout parser.PageOrderedLayout
	etag   string
}

// NewHandler rewrites doc into page order and returns a handler for the
// result. The handler keeps only the rewritten bytes, so doc and its source
// can be released afterwards. The served document is unencrypted and does not
// preserve digital signatures, as described by WritePageOrdered.
func NewHandler(ctx context.Context, doc *parser.Document) (*Handler, error) {
	var out bytes.Buffer
	layout, err := doc.WritePageOrdered(ctx, &out)
	if err != nil {
		return nil, err
	}

	data := out.Bytes()
	sum := sha256.Sum256(data)

	return &Handler{
		data:   data,
		layout: layout,
		etag:   hex.EncodeToString(sum[:16]),
	}, nil
}

// NewHandlerFromReader reads a PDF from r, such as an object storage reader or
// a bytes.Reader, and returns a handler for it. It reads r to the end under
// the contract of parser.Backend.OpenReaderWithPassword: the read is not
// limited, r is not closed, and an error from r is returned wrapped. To serve
// a password-protected PDF, open it with that method and pass the document to
// NewHandler.
func NewHandlerFromReader(ctx context.Context, r io.Reader) (*Handler, error) {
	opened, err := (&parser.Backend{}).OpenReader(ctx, r)
	if err != nil {
		return nil, err
	}
	defer opened.Close()

	return NewHandler(ctx, opened.(*parser.Document))
}

// PageCount returns the number of pages in the served document.
func (h *Handler) PageCount() int {
	return h.layout.PageCount()
}

// Size returns the length in bytes of the served document.
func (h *Handler) Size() int64 {
	return int64(len(h.data))
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	query := r.URL.Query()
	if !query.Has(startParam) && !query.Has(endParam) {
		h.serveDocument(w, r)
		return
	}
	h.servePages(w, r, query)
}

func (h *Handler) serveDocument(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("Content-Type", "application/pdf")
	header.Set("ETag", `"`+h.etag+`"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(h.data))
}

func (h *Handler) servePages(w http.ResponseWriter, r *http.Request, query url.Values) {
	start, end, err := pageInterval(query)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	offset, length, err := h.layout.ByteRange(start, end)
	if err != nil {
		http.Error(w, fmt.Sprintf("pages [%d,%d) are outside the document's %d pages", start, end, h.PageCount()), http.StatusBadRequest)
		return
	}

	header := w.Header()
	// A page section is a fragment of the document, not a PDF a viewer can open.
	header.Set("Content-Type", "application/octet-stream")
	header.Set("ETag", fmt.Sprintf(`"%s-%d-%d"`, h.etag, start, end))
	header.Set(ByteRangeHeader, byteRange(offset, length, h.Size()))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(h.data[offset:offset+length]))
}

func pageInterval(query url.Values) (start, end int, err error) {
	start, err = strconv.Atoi(query.Get(startParam))
	if err != nil {
		return 0, 0, fmt.Errorf("%s must be a zero-based page index", startParam)
	}
	end, err = strconv.Atoi(query.Get(endParam))
	if err != nil {
		return 0, 0, fmt.Errorf("%s must be an exclusive zero-based page index", endParam)
	}

	return start, end, nil
}

// byteRange formats a span in Content-Range syntax. An empty span, which
// occurs when the pages own no objects, has no last byte to name.
func byteRange(offset, length, total int64) string {
	if length == 0 {
		return fmt.Sprintf("bytes */%d", total)
	}

	return fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, total)
}
