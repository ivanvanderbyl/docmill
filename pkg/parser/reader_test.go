package parser_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"

	"github.com/ivanvanderbyl/docmill/v2/pkg/page"
	"github.com/ivanvanderbyl/docmill/v2/pkg/parser"
	"github.com/ivanvanderbyl/docmill/v2/pkg/pdf"
	"github.com/stretchr/testify/require"
)

// cancellingReader cancels a context the first time it is read, as a caller
// does when its request ends while a download is in progress.
type cancellingReader struct {
	r      io.Reader
	cancel context.CancelFunc
	reads  int
}

func (c *cancellingReader) Read(p []byte) (int, error) {
	c.reads++
	c.cancel()

	return c.r.Read(p)
}

// remainReader reports a remaining byte count the way an object storage
// reader does. The count can be wrong, for example for an object that is
// decompressed while it is read.
type remainReader struct {
	io.Reader
	remain int64
}

func (r remainReader) Remain() int64 {
	return r.remain
}

func firstPageCells(t *testing.T, doc pdf.Document) []page.TextCell {
	t.Helper()

	ctx := context.Background()
	first, err := doc.Page(ctx, 0)
	require.NoError(t, err)
	cells, err := first.TextCells(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, cells)

	return cells
}

func TestOpenReader(t *testing.T) {
	ctx := context.Background()
	data, err := os.ReadFile("testdata/security/plain.pdf")
	require.NoError(t, err)
	backend := &parser.Backend{}

	expected, err := backend.OpenBytes(ctx, data)
	require.NoError(t, err)
	expectedCells := firstPageCells(t, expected)

	for name, reader := range map[string]io.Reader{
		"in memory":   bytes.NewReader(data),
		"short reads": iotest.OneByteReader(bytes.NewReader(data)),
		"understated size": remainReader{
			Reader: bytes.NewReader(data),
			remain: int64(len(data) / 2),
		},
		"overstated size": remainReader{
			Reader: bytes.NewReader(data),
			remain: int64(len(data) * 4),
		},
	} {
		t.Run(name, func(t *testing.T) {
			opened, err := backend.OpenReader(ctx, reader)
			require.NoError(t, err)
			require.Equal(t, expectedCells, firstPageCells(t, opened))
		})
	}

	t.Run("read error", func(t *testing.T) {
		errRead := errors.New("connection reset")
		truncated := io.MultiReader(bytes.NewReader(data[:len(data)/2]), iotest.ErrReader(errRead))

		opened, err := backend.OpenReader(ctx, truncated)
		require.ErrorIs(t, err, errRead)
		require.Nil(t, opened)
	})

	t.Run("cancelled during read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(ctx)
		reader := &cancellingReader{
			r:      iotest.OneByteReader(bytes.NewReader(data)),
			cancel: cancel,
		}

		opened, err := backend.OpenReader(ctx, reader)
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, opened)
		require.Equal(t, 1, reader.reads, "the source is not read after cancellation")
	})
}
