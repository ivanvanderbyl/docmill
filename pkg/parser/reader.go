package parser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/document"
	docpdf "github.com/ivanvanderbyl/docmill/v2/pkg/pdf"
)

// maxPresizedRead bounds the memory reserved from a reader's size hint before
// any byte is read, so a wrong hint cannot commit an arbitrary allocation.
const maxPresizedRead = 1 << 30

// OpenReader reads r to the end and parses the bytes into a Document. Use it
// for a source that is not already a byte slice, such as an object storage
// reader, a file, or an HTTP body. See OpenReaderWithPassword for the reading
// contract.
func (b *Backend) OpenReader(ctx context.Context, r io.Reader) (docpdf.Document, error) {
	return b.OpenReaderWithPassword(ctx, r, "")
}

// OpenReaderWithPassword reads r to the end and opens the PDF with the
// supplied user or owner password.
//
// The whole PDF is held in memory, as with OpenBytesWithPassword, and the read
// is not limited. Bound the size of an untrusted source before calling, for
// example with http.MaxBytesReader. The caller keeps ownership of r and closes
// it when r needs closing.
//
// An error from r is returned wrapped, so errors.Is and errors.As identify it,
// and the bytes read before it are not parsed. Cancelling ctx stops the read
// before the next call to r.Read. It does not interrupt a Read that has
// already started.
func (b *Backend) OpenReaderWithPassword(ctx context.Context, r io.Reader, password string) (docpdf.Document, error) {
	data, err := readPDF(ctx, r)
	if err != nil {
		return nil, err
	}

	// data is not shared with the caller, so the document can keep it without
	// the copy that OpenBytesWithPassword makes.
	d, e := document.OpenOwnedWithPassword(data, password)

	return openedDocument(d, e, password)
}

func readPDF(ctx context.Context, r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, errors.New("read PDF: nil reader")
	}

	source := contextReader{
		ctx: ctx,
		r:   r,
	}
	data, err := readToEnd(source, remainingBytes(r))
	if err != nil {
		return nil, fmt.Errorf("read PDF: %w", err)
	}

	return data, nil
}

// readToEnd reads r until io.EOF. A positive remaining count within
// maxPresizedRead reserves the result once, which avoids growing and copying
// the buffer while a large document arrives.
func readToEnd(r io.Reader, remaining int64) ([]byte, error) {
	if remaining <= 0 || remaining > maxPresizedRead {
		return io.ReadAll(r)
	}

	var buf bytes.Buffer
	// ReadFrom needs bytes.MinRead of free space to observe io.EOF without
	// growing the buffer.
	buf.Grow(int(remaining) + bytes.MinRead)
	if _, err := buf.ReadFrom(r); err != nil {
		return nil, err
	}
	if buf.Len() < buf.Cap()/2 {
		// The count overstated the source. Do not keep the unused reservation
		// alive for the lifetime of the document.
		return bytes.Clone(buf.Bytes()), nil
	}

	return buf.Bytes(), nil
}

// remainingBytes returns how many bytes r reports it has left, or 0 when r
// does not say. In-memory readers such as *bytes.Reader report it through Len.
// Readers of stored objects, such as a Cloud Storage object reader, report it
// through Remain and return a negative count when it is unknown. The count is
// only a hint: reading continues to io.EOF whatever it says.
func remainingBytes(r io.Reader) int64 {
	switch sized := r.(type) {
	case interface{ Len() int }:
		return int64(sized.Len())
	case interface{ Remain() int64 }:
		return sized.Remain()
	default:
		return 0
	}
}

// contextReader stops reading once its context is done.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}

	return c.r.Read(p)
}
