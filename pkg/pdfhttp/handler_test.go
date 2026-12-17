package pdfhttp_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser"
	"github.com/ivanvanderbyl/docmill/v2/pkg/pdfhttp"
	"github.com/stretchr/testify/require"
)

// threePagePDF stores its content streams in reverse page order, so serving
// pages by position in the source file would return the wrong content.
func threePagePDF() []byte {
	bodies := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 /MediaBox [0 0 200 100] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 8 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 7 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>",
		"<< /Length 10 >>\nstream\nPAGE_THREE\nendstream",
		"<< /Length 8 >>\nstream\nPAGE_TWO\nendstream",
		"<< /Length 8 >>\nstream\nPAGE_ONE\nendstream",
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(bodies))
	for i, body := range bodies {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(bodies)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(bodies)+1, xrefOffset)

	return buf.Bytes()
}

func newHandler(t *testing.T) *pdfhttp.Handler {
	t.Helper()

	ctx := context.Background()
	opened, err := parser.NewBackend().OpenBytes(ctx, threePagePDF())
	require.NoError(t, err)
	handler, err := pdfhttp.NewHandler(ctx, opened.(*parser.Document))
	require.NoError(t, err)

	return handler
}

func serve(t *testing.T, handler http.Handler, method, target string, header http.Header) (*http.Response, []byte) {
	t.Helper()

	request := httptest.NewRequest(method, target, nil)
	maps.Copy(request.Header, header)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	response := recorder.Result()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)

	return response, body
}

func TestHandlerServesDocumentByByteRange(t *testing.T) {
	handler := newHandler(t)

	response, document := serve(t, handler, http.MethodGet, "/doc", nil)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "application/pdf", response.Header.Get("Content-Type"))
	require.Equal(t, "bytes", response.Header.Get("Accept-Ranges"))
	require.Len(t, document, int(handler.Size()))

	reopened, err := parser.NewBackend().OpenBytes(context.Background(), document)
	require.NoError(t, err)
	count, err := reopened.PageCount(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, count)
	require.Equal(t, 3, handler.PageCount())

	response, body := serve(t, handler, http.MethodGet, "/doc", http.Header{"Range": {"bytes=20-119"}})
	require.Equal(t, http.StatusPartialContent, response.StatusCode)
	require.Equal(t, fmt.Sprintf("bytes 20-119/%d", len(document)), response.Header.Get("Content-Range"))
	require.Equal(t, document[20:120], body)

	// A viewer revalidates ranges against the entity tag it saw first.
	etag := response.Header.Get("ETag")
	require.NotEmpty(t, etag)
	response, _ = serve(t, handler, http.MethodGet, "/doc", http.Header{"If-None-Match": {etag}})
	require.Equal(t, http.StatusNotModified, response.StatusCode)

	response, body = serve(t, handler, http.MethodHead, "/doc", nil)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, fmt.Sprint(len(document)), response.Header.Get("Content-Length"))
	require.Empty(t, body)
}

func TestHandlerServesPageIntervals(t *testing.T) {
	handler := newHandler(t)
	_, document := serve(t, handler, http.MethodGet, "/doc", nil)

	for _, tc := range []struct {
		target string
		want   []string
		absent []string
	}{
		{"/doc?start=0&end=1", []string{"PAGE_ONE"}, []string{"PAGE_TWO", "PAGE_THREE"}},
		{"/doc?start=1&end=3", []string{"PAGE_TWO", "PAGE_THREE"}, []string{"PAGE_ONE"}},
		{"/doc?start=0&end=3", []string{"PAGE_ONE", "PAGE_TWO", "PAGE_THREE"}, nil},
	} {
		t.Run(tc.target, func(t *testing.T) {
			response, body := serve(t, handler, http.MethodGet, tc.target, nil)
			require.Equal(t, http.StatusOK, response.StatusCode)
			require.Equal(t, "application/octet-stream", response.Header.Get("Content-Type"))
			for _, marker := range tc.want {
				require.Contains(t, string(body), marker)
			}
			for _, marker := range tc.absent {
				require.NotContains(t, string(body), marker)
			}

			// The header must place the body exactly where it sits in the
			// document, because a client feeds it to a viewer at that offset.
			var first, last, total int
			_, err := fmt.Sscanf(response.Header.Get(pdfhttp.ByteRangeHeader), "bytes %d-%d/%d", &first, &last, &total)
			require.NoError(t, err)
			require.Equal(t, len(document), total)
			require.Equal(t, document[first:last+1], body)
		})
	}
}

func TestHandlerRejectsInvalidRequests(t *testing.T) {
	handler := newHandler(t)

	for _, target := range []string{
		"/doc?start=0",
		"/doc?end=2",
		"/doc?start=one&end=2",
		"/doc?start=-1&end=1",
		"/doc?start=2&end=2",
		"/doc?start=2&end=1",
		"/doc?start=0&end=4",
	} {
		response, _ := serve(t, handler, http.MethodGet, target, nil)
		require.Equal(t, http.StatusBadRequest, response.StatusCode, target)
		require.Empty(t, response.Header.Get(pdfhttp.ByteRangeHeader), target)
	}

	response, _ := serve(t, handler, http.MethodPost, "/doc", nil)
	require.Equal(t, http.StatusMethodNotAllowed, response.StatusCode)
	require.Equal(t, "GET, HEAD", response.Header.Get("Allow"))
}
