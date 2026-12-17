package parser_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser"
	"github.com/stretchr/testify/require"
)

func TestPageOperationsPublicAPI(t *testing.T) {
	ctx := context.Background()
	input := singlePagePDF(t, "")
	merged, err := parser.MergePDFs(ctx, input, input, input)
	require.NoError(t, err)
	opened, err := parser.NewBackend().OpenBytes(ctx, merged)
	require.NoError(t, err)
	d := opened.(*parser.Document)
	count, err := d.PageCount(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, count)
	var out bytes.Buffer
	require.NoError(t, d.WritePageRange(ctx, &out, 1, 3))
	selected, err := parser.NewBackend().OpenBytes(ctx, out.Bytes())
	require.NoError(t, err)
	count, err = selected.PageCount(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	for _, bounds := range [][2]int{{-1, 1}, {0, 4}, {2, 2}, {3, 2}} {
		out.Reset()
		require.Error(t, d.WritePageRange(ctx, &out, bounds[0], bounds[1]))
		require.Empty(t, out.Bytes())
	}
	out.Reset()
	require.NoError(t, parser.WritePageSelections(ctx, &out, []parser.PageSelection{{Document: d, Pages: []int{2, 0}}, {Document: d, Pages: []int{1}}}))
	selected, err = parser.NewBackend().OpenBytes(ctx, out.Bytes())
	require.NoError(t, err)
	count, err = selected.PageCount(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, count)
}

func TestMergePDFsRejectsInvalidInputs(t *testing.T) {
	for _, inputs := range [][][]byte{nil, {[]byte("bad PDF")}, {singlePagePDF(t, ""), []byte("bad PDF")}} {
		result, err := parser.MergePDFs(context.Background(), inputs...)
		require.Error(t, err)
		require.Nil(t, result)
	}
	var out bytes.Buffer
	var nilDocument *parser.Document
	require.Error(t, nilDocument.WritePages(context.Background(), &out, []int{0}))
	require.Error(t, parser.WritePageSelections(context.Background(), &out, []parser.PageSelection{{Document: nil}}))
	require.Empty(t, out.Bytes())
}

func TestPageOrderedLayoutByteRange(t *testing.T) {
	ctx := context.Background()
	input := singlePagePDF(t, "BT (page) Tj ET")
	merged, err := parser.MergePDFs(ctx, input, input, input)
	require.NoError(t, err)
	opened, err := parser.NewBackend().OpenBytes(ctx, merged)
	require.NoError(t, err)

	var out bytes.Buffer
	layout, err := opened.(*parser.Document).WritePageOrdered(ctx, &out)
	require.NoError(t, err)
	require.Equal(t, 3, layout.PageCount())

	// A page interval is the span from its first page's start to the start of
	// the page after its last, so adjacent intervals tile without gaps.
	offset, length, err := layout.ByteRange(1, 3)
	require.NoError(t, err)
	require.Equal(t, layout.PageOffsets[1], offset)
	require.Equal(t, layout.PageOffsets[3]-layout.PageOffsets[1], length)
	require.Positive(t, length)
	require.LessOrEqual(t, offset+length, int64(out.Len()))

	for _, bounds := range [][2]int{{-1, 1}, {0, 4}, {2, 2}, {3, 2}} {
		_, _, err := layout.ByteRange(bounds[0], bounds[1])
		require.Error(t, err)
	}
	_, _, err = parser.PageOrderedLayout{}.ByteRange(0, 1)
	require.Error(t, err)

	var nilDocument *parser.Document
	_, err = nilDocument.WritePageOrdered(ctx, &out)
	require.Error(t, err)
}
