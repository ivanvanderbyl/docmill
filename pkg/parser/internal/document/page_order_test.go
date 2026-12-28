package document

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/objects"
	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/parser"
	"github.com/stretchr/testify/require"
)

const (
	pageOrderFirstContent  = 6
	pageOrderSecondContent = 5
	pageOrderSharedFont    = 9

	pageOrderFirstText  = "BT /F1 9 Tf (FIRST_PAGE) Tj ET"
	pageOrderSecondText = "BT /F1 9 Tf (SECOND_PAGE) Tj ET"
)

func contentStream(content string) string {
	return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content)
}

// pageOrderPDF numbers its objects against page order: the second page's
// content precedes the first page's, and the shared font program comes last.
// The first page links to the second, and both pages use the font.
func pageOrderPDF(t *testing.T) *Document {
	t.Helper()

	// The font program is large enough to push later offsets past 64 KB, so
	// the cross-reference stream needs three-byte offsets.
	fontProgram := "SHARED_FONT" + strings.Repeat("f", 70<<10)
	d, e := Open(buildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R /Outlines 10 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 300 400] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 6 0 R /Resources << /Font << /F1 8 0 R >> >> /Annots [7 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 5 0 R /Resources << /Font << /F1 8 0 R >> >> >>",
		contentStream(pageOrderSecondText),
		contentStream(pageOrderFirstText),
		"<< /Type /Annot /Subtype /Link /Rect [0 0 10 10] /Dest [4 0 R /Fit] >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /FontFile 9 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(fontProgram), fontProgram),
		"<< /Type /Outlines /Count 0 /Title (document outline) >>",
	}, "1 0 R"))
	require.Equal(t, parser.Success, e)

	return d
}

func writePageOrdered(t *testing.T, d *Document) ([]byte, PageOrderedLayout) {
	t.Helper()

	var out bytes.Buffer
	layout, err := d.WritePageOrdered(context.Background(), &out)
	require.NoError(t, err)

	return out.Bytes(), layout
}

func TestWritePageOrderedPlacesObjectsByPage(t *testing.T) {
	out, layout := writePageOrdered(t, pageOrderPDF(t))

	require.Len(t, layout.PageOffsets, 3)
	first := bytes.Index(out, []byte("FIRST_PAGE"))
	second := bytes.Index(out, []byte("SECOND_PAGE"))
	shared := bytes.Index(out, []byte("SHARED_FONT"))

	// Each page's content lies in its own section even though the source
	// stores the second page's content first.
	require.GreaterOrEqual(t, int64(first), layout.PageOffsets[0])
	require.Less(t, int64(first), layout.PageOffsets[1])
	// The link from the first page must not pull the second page's content
	// into the first page's section.
	require.GreaterOrEqual(t, int64(second), layout.PageOffsets[1])
	require.Less(t, int64(second), layout.PageOffsets[2])
	// An object both pages use belongs to neither page's section.
	require.GreaterOrEqual(t, int64(shared), layout.PageOffsets[2])
}

// imageStream returns an image XObject whose data starts with marker, so a
// test can find where the object was written. The data is long enough that a
// page which lists the image without drawing it is worth its own resource
// dictionary.
func imageStream(marker string) string {
	data := marker + strings.Repeat("i", 1<<10)

	return fmt.Sprintf(
		"<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length %d >>\nstream\n%s\nendstream",
		len(data),
		data,
	)
}

func requireInPageSection(t *testing.T, out []byte, layout PageOrderedLayout, marker string, page int) {
	t.Helper()

	at := int64(bytes.Index(out, []byte(marker)))
	require.GreaterOrEqual(t, at, layout.PageOffsets[page], marker)
	require.Less(t, at, layout.PageOffsets[page+1], marker)
}

// A page uses the resources of its nearest ancestor that declares them, so
// those objects belong to the pages that inherit them. Here each page reaches
// a different image: the first inherits from the intermediate node, the
// second declares its own, and the third inherits from the root node.
func TestWritePageOrderedPlacesInheritedResources(t *testing.T) {
	d, e := Open(buildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 6 0 R] /Count 3 /MediaBox [0 0 300 400] /Resources << /XObject << /Im1 7 0 R >> >> >>",
		"<< /Type /Pages /Parent 2 0 R /Kids [4 0 R 5 0 R] /Count 2 /Resources << /XObject << /Im1 8 0 R >> >> >>",
		"<< /Type /Page /Parent 3 0 R /Contents 10 0 R >>",
		"<< /Type /Page /Parent 3 0 R /Contents 10 0 R /Resources << /XObject << /Im1 9 0 R >> >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents 10 0 R >>",
		imageStream("ROOT_NODE_IMAGE"),
		imageStream("INTERMEDIATE_NODE_IMAGE"),
		imageStream("OWN_IMAGE"),
		contentStream("/Im1 Do"),
	}, "1 0 R"))
	require.Equal(t, parser.Success, e)

	out, layout := writePageOrdered(t, d)

	require.Len(t, layout.PageOffsets, 4)
	requireInPageSection(t, out, layout, "INTERMEDIATE_NODE_IMAGE", 0)
	requireInPageSection(t, out, layout, "OWN_IMAGE", 1)
	requireInPageSection(t, out, layout, "ROOT_NODE_IMAGE", 2)
}

// When pages share one resource dictionary, each page gets its own dictionary
// that lists only the XObjects it draws, so each image belongs to one page. A
// page whose dictionary lists nothing unused keeps that dictionary.
func TestWritePageOrderedTrimsSharedResources(t *testing.T) {
	d, e := Open(buildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 /MediaBox [0 0 300 400] /Resources << /XObject << /Im1 9 0 R /Im2 10 0 R /Im3 11 0 R >> /ExtGState << /GS1 << /LW 2 >> >> >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 7 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 8 0 R /Resources << /XObject << /Im3 11 0 R >> >> >>",
		contentStream("q /GS1 gs /Im1 Do Q"),
		contentStream("q /Im2 Do Q"),
		contentStream("/Im3 Do"),
		imageStream("FIRST_IMAGE"),
		imageStream("SECOND_IMAGE"),
		imageStream("THIRD_IMAGE"),
	}, "1 0 R"))
	require.Equal(t, parser.Success, e)

	out, layout := writePageOrdered(t, d)

	requireInPageSection(t, out, layout, "FIRST_IMAGE", 0)
	requireInPageSection(t, out, layout, "SECOND_IMAGE", 1)
	requireInPageSection(t, out, layout, "THIRD_IMAGE", 2)

	requireCrossReferenceStream(t, out)
	got, e := Open(out)
	require.Equal(t, parser.Success, e)
	for i, name := range []string{"Im1", "Im2"} {
		resources := got.GetPageDict(i).GetDictFor("Resources")
		require.NotNil(t, resources)
		require.Equal(t, []string{name}, resources.GetDictFor("XObject").GetKeys())
		// Categories other than fonts and XObjects are kept whole.
		require.Equal(t, 2, resources.GetDictFor("ExtGState").GetDictFor("GS1").GetIntegerFor("LW"))
	}
	require.True(t, got.GetPageDict(2).GetObjectFor("Resources").IsInline())

	// The rewrite reads the source document without changing it.
	require.False(t, d.GetPageDict(0).KeyExist("Resources"))
	require.Len(t, d.GetPageDict(0).GetDictFor("Parent").GetDictFor("Resources").GetDictFor("XObject").GetKeys(), 3)
}

// The trimmed dictionaries made from one resource dictionary repeat its other
// entries. A large entry is stored once, and each trimmed dictionary refers to
// it.
func TestWritePageOrderedStoresRepeatedEntriesOnce(t *testing.T) {
	const states = 12

	var graphicsStates strings.Builder
	for i := range states {
		fmt.Fprintf(&graphicsStates, "/GS%d << /LW %d >> ", i, i)
	}
	d, e := Open(buildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf(
			"<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 /MediaBox [0 0 300 400] /Resources << /XObject << /Im1 9 0 R /Im2 10 0 R /Im3 11 0 R >> /ExtGState << %s >> /ProcSet [/PDF] >> >>",
			graphicsStates.String(),
		),
		"<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 7 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 8 0 R >>",
		contentStream("/Im1 Do"),
		contentStream("/Im2 Do"),
		contentStream("/Im3 Do"),
		imageStream("FIRST_IMAGE"),
		imageStream("SECOND_IMAGE"),
		imageStream("THIRD_IMAGE"),
	}, "1 0 R"))
	require.Equal(t, parser.Success, e)

	out, layout := writePageOrdered(t, d)

	requireCrossReferenceStream(t, out)
	requireInPageSection(t, out, layout, "SECOND_IMAGE", 1)
	got, e := Open(out)
	require.Equal(t, parser.Success, e)

	var shared uint32
	for i := range 3 {
		resources := got.GetPageDict(i).GetDictFor("Resources")
		require.Len(t, resources.GetDictFor("XObject").GetKeys(), 1)

		ref := objects.ToReference(resources.GetObjectFor("ExtGState"))
		require.NotNil(t, ref, "page %d", i)
		if i == 0 {
			shared = ref.GetRefObjNum()
		}
		require.Equal(t, shared, ref.GetRefObjNum(), "page %d", i)

		// A value smaller than a new object can add stays in each dictionary.
		require.True(t, resources.GetObjectFor("ProcSet").IsInline())
	}
	stored := objects.ToDictionary(got.GetOrParseIndirectObject(shared))
	require.NotNil(t, stored)
	require.Len(t, stored.GetKeys(), states)
	require.Equal(t, states-1, stored.GetDictFor(fmt.Sprintf("GS%d", states-1)).GetIntegerFor("LW"))

	// The rewrite reads the source document without changing it.
	source := d.GetPageDict(0).GetDictFor("Parent").GetDictFor("Resources")
	require.True(t, source.GetObjectFor("ExtGState").IsInline())
}

// trimCasePDF builds a one-page document whose resource dictionary lists the
// XObjects Target and Unused. The arguments add entries to the XObject
// dictionary, the resource dictionary, and the page dictionary, and add
// objects numbered from 7.
func trimCasePDF(t *testing.T, content, xobjects, resources, page string, extra ...string) *Document {
	t.Helper()

	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 300 400] >>",
		fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /XObject << /Target 5 0 R /Unused 6 0 R %s >> %s >> %s >>",
			xobjects,
			resources,
			page,
		),
		contentStream(content),
		imageStream("TARGET_IMAGE"),
		imageStream("UNUSED_IMAGE"),
	}
	d, e := Open(buildPDF(append(objs, extra...), "1 0 R"))
	require.Equal(t, parser.Success, e)

	return d
}

func formStream(dict, content string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(content), content)
}

func writtenXObjectNames(t *testing.T, d *Document) []string {
	t.Helper()

	out, _ := writePageOrdered(t, d)
	got, e := Open(out)
	require.Equal(t, parser.Success, e)

	return got.GetPageDict(0).GetDictFor("Resources").GetDictFor("XObject").GetKeys()
}

// Content other than the page's own can resolve a name in the page's resource
// dictionary. In every case here only such content draws Target, so Target
// must stay listed while Unused is removed.
func TestWritePageOrderedKeepsResourcesUsedByNestedContent(t *testing.T) {
	const form = "/Type /XObject /Subtype /Form /BBox [0 0 10 10]"

	cases := map[string]*Document{
		"form without resources": trimCasePDF(t, "/Fm Do", "/Fm 7 0 R", "", "",
			formStream(form, "/Target Do"),
		),
		"name missing from form resources": trimCasePDF(t, "/Fm Do", "/Fm 7 0 R", "", "",
			formStream(form+" /Resources << /XObject << /Other 8 0 R >> >>", "/Other Do /Target Do"),
			imageStream("OTHER_IMAGE"),
		),
		"form nested in a form with resources": trimCasePDF(t, "/Fm Do", "/Fm 7 0 R", "", "",
			formStream(form+" /Resources << /XObject << /Inner 8 0 R >> >>", "/Inner Do"),
			formStream(form, "/Target Do"),
		),
		// The innermost form is listed only by the outer form's dictionary, and
		// the middle form, which draws it, has no dictionary.
		"form found in an enclosing form's resources": trimCasePDF(t, "/Fm Do", "/Fm 7 0 R", "", "",
			formStream(form+" /Resources << /XObject << /Middle 8 0 R /Innermost 9 0 R >> >>", "/Middle Do"),
			formStream(form, "/Innermost Do"),
			formStream(form, "/Target Do"),
		),
		// The name does not occur in the content as the dictionary spells it.
		"name selected under an escape": trimCasePDF(t, "/T#61rget Do", "", "", ""),
		"type 3 glyph": trimCasePDF(t, "BT /T3 9 Tf (a) Tj ET", "", "/Font << /T3 7 0 R >>", "",
			"<< /Type /Font /Subtype /Type3 /FontBBox [0 0 1 1] /FontMatrix [1 0 0 1 0 0] /CharProcs << /a 8 0 R >> /Encoding << /Differences [97 /a] >> /FirstChar 97 /LastChar 97 /Widths [1] >>",
			formStream("", "/Target Do"),
		),
		"annotation appearance": trimCasePDF(t, "", "", "", "/Annots [7 0 R]",
			"<< /Type /Annot /Subtype /Stamp /Rect [0 0 10 10] /AP << /N << /On 8 0 R >> >> /AS /On >>",
			formStream(form, "/Target Do"),
		),
		"tiling pattern": trimCasePDF(t, "/Pattern cs /P1 scn", "", "/Pattern << /P1 7 0 R >>", "",
			formStream("/Type /Pattern /PatternType 1 /PaintType 1 /TilingType 1 /BBox [0 0 1 1] /XStep 1 /YStep 1", "/Target Do"),
		),
		"soft mask group": trimCasePDF(t, "/GS1 gs", "", "/ExtGState << /GS1 << /SMask << /S /Alpha /G 7 0 R >> >> >>", "",
			formStream(form, "/Target Do"),
		),
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			names := writtenXObjectNames(t, d)
			require.Contains(t, names, "Target")
			require.NotContains(t, names, "Unused")
		})
	}
}

// A content stream that cannot be decoded says nothing about what the page
// uses, so the page keeps every entry. The undecoded bytes here read as a use
// of Target and must not be taken for one.
func TestWritePageOrderedKeepsResourcesOfUndecodableContent(t *testing.T) {
	d, e := Open(buildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 300 400] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /XObject << /Target 5 0 R /Unused 6 0 R >> >> >>",
		formStream("/Filter /FlateDecode", "/Target Do"),
		imageStream("TARGET_IMAGE"),
		imageStream("UNUSED_IMAGE"),
	}, "1 0 R"))
	require.Equal(t, parser.Success, e)

	require.Equal(t, []string{"Target", "Unused"}, writtenXObjectNames(t, d))
}

// sparedCasePDF builds a document of pageCount pages that inherit one
// resource dictionary. Every page selects the font Used, and none selects
// Unused. The arguments give the two font dictionaries, entries to add to the
// resource dictionary, and objects numbered from 6.
func sparedCasePDF(t *testing.T, pageCount int, used, unused, resources string, extra ...string) *Document {
	t.Helper()

	first := 6 + len(extra)
	var kids strings.Builder
	for i := range pageCount {
		fmt.Fprintf(&kids, "%d 0 R ", first+i)
	}
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf(
			"<< /Type /Pages /Kids [%s] /Count %d /MediaBox [0 0 300 400] /Resources << /Font << /Used 4 0 R /Unused 5 0 R >> %s >> >>",
			kids.String(),
			pageCount,
			resources,
		),
		contentStream("BT /Used 9 Tf (a) Tj ET"),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica " + used + " >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier " + unused + " >>",
	}
	objs = append(objs, extra...)
	for range pageCount {
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /Contents 3 0 R >>")
	}
	d, e := Open(buildPDF(objs, "1 0 R"))
	require.Equal(t, parser.Success, e)

	return d
}

// writtenFontNames returns the fonts that the resource dictionary of each
// written page lists. Every page must list the same fonts.
func writtenFontNames(t *testing.T, d *Document) []string {
	t.Helper()

	out, _ := writePageOrdered(t, d)
	got, e := Open(out)
	require.Equal(t, parser.Success, e)

	var names []string
	for i := range got.GetPageCount() {
		page := got.GetPageDict(i)
		resources := page.GetDictFor("Resources")
		if resources == nil {
			resources = page.GetDictFor("Parent").GetDictFor("Resources")
		}
		listed := resources.GetDictFor("Font").GetKeys()
		if i > 0 {
			require.ElementsMatch(t, names, listed, "page %d", i)
		}
		names = listed
	}

	return names
}

// A page's own resource dictionary costs every reader some bytes, so a page
// gets one only when that spares it more: when the entries it stops listing
// reach streams that it reaches no other way. Other objects do not count,
// because the writer packs them into object streams that a reader fetches
// whole. In every case here the page keeps the unused font.
func TestWritePageOrderedKeepsEntriesThatSpareNoStream(t *testing.T) {
	const descriptor = "<< /Type /FontDescriptor /FontName /Embedded /FontFile 7 0 R >>"

	program := contentStream(strings.Repeat("p", 1<<10))

	cases := map[string]*Document{
		"font without a font program": sparedCasePDF(t, 1, "", "", ""),
		"font program that the used font shares": sparedCasePDF(t, 1,
			"/FontDescriptor 6 0 R", "/FontDescriptor 6 0 R", "", descriptor, program,
		),
		"stream that another category lists": sparedCasePDF(t, 1,
			"", "/FontDescriptor 6 0 R", "/Pattern << /P1 7 0 R >>", descriptor, program,
		),
		"stream smaller than a resource dictionary": sparedCasePDF(t, 1,
			"", "/FontDescriptor 6 0 R", "", descriptor, contentStream("p"),
		),
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			require.ElementsMatch(t, []string{"Unused", "Used"}, writtenFontNames(t, d))
		})
	}
}

// A page stops listing a font whose font program only that font reaches. Each
// page that gets its own dictionary also adds to the page dictionaries and
// cross-reference data that every reader fetches first, so a stream that is
// worth removing from the one page of a short document is not worth removing
// from every page of a long one.
func TestWritePageOrderedWeighsTrimmingAgainstPageCount(t *testing.T) {
	const descriptor = "<< /Type /FontDescriptor /FontName /Embedded /FontFile 7 0 R >>"

	program := contentStream(strings.Repeat("p", 512))

	short := sparedCasePDF(t, 1, "", "/FontDescriptor 6 0 R", "", descriptor, program)
	require.Equal(t, []string{"Used"}, writtenFontNames(t, short))

	long := sparedCasePDF(t, 100, "", "/FontDescriptor 6 0 R", "", descriptor, program)
	require.ElementsMatch(t, []string{"Unused", "Used"}, writtenFontNames(t, long))
}

func TestWritePageOrderedKeepsDocument(t *testing.T) {
	source := pageOrderPDF(t)
	out, _ := writePageOrdered(t, source)

	require.True(t, bytes.HasPrefix(out, []byte("%PDF-1.7\r\n")))
	requireCrossReferenceStream(t, out)
	got, e := Open(out)
	require.Equal(t, parser.Success, e)
	require.Equal(t, 2, got.GetPageCount())

	// Object numbers are unchanged, so every reference still resolves to the
	// object it named in the source.
	for i := range 2 {
		require.Equal(t, source.GetPageDict(i).GetObjNum(), got.GetPageDict(i).GetObjNum())
	}
	firstPage := got.GetPageDict(0)
	require.Equal(t, pageOrderFirstText, streamText(t, firstPage.GetStreamFor("Contents")))
	require.Equal(t, pageOrderSecondText, streamText(t, got.GetPageDict(1).GetStreamFor("Contents")))
	require.Equal(t, 300, firstPage.GetDictFor("Parent").GetArrayFor("MediaBox").GetIntegerAt(2))

	link := firstPage.GetArrayFor("Annots").GetDictAt(0)
	require.Same(t, got.GetPageDict(1), link.GetArrayFor("Dest").GetDictAt(0))

	font := firstPage.GetDictFor("Resources").GetDictFor("Font").GetDictFor("F1")
	require.Same(t, font, got.GetPageDict(1).GetDictFor("Resources").GetDictFor("Font").GetDictFor("F1"))
	require.True(t, strings.HasPrefix(streamText(t, font.GetStreamFor("FontFile")), "SHARED_FONT"))

	// Unlike page copying, catalog-level structures survive.
	outlines := objects.ToDictionary(got.GetOrParseIndirectObject(10))
	require.NotNil(t, outlines)
	require.Equal(t, "document outline", outlines.GetByteStringFor("Title"))
}

var crossReferenceStreamPattern = regexp.MustCompile(
	`^\d+ 0 obj\r\n<<.*/Columns (\d+) .*/Length (\d+) .*/Size (\d+) .*/W \[1 (\d+) 2\].*>>\r\nstream\r\n`,
)

// requireCrossReferenceStream decodes the cross-reference stream without the
// parser, which silently recovers from a malformed one by scanning the file.
// Every in-use entry must point at its object, and every packed entry must
// name an in-use object stream.
func requireCrossReferenceStream(t *testing.T, out []byte) {
	t.Helper()

	var offset int
	tail := out[bytes.LastIndex(out, []byte("startxref")):]
	_, err := fmt.Sscanf(string(tail), "startxref\r\n%d", &offset)
	require.NoError(t, err)

	match := crossReferenceStreamPattern.FindSubmatch(out[offset:])
	require.NotNil(t, match, "cross-reference stream dictionary")
	fields := make([]int, 4)
	for i := range fields {
		fields[i], err = strconv.Atoi(string(match[i+1]))
		require.NoError(t, err)
	}
	columns, length, size, width := fields[0], fields[1], fields[2], fields[3]
	require.Equal(t, 1+width+2, columns)

	body := out[offset+len(match[0]):]
	reader, err := zlib.NewReader(bytes.NewReader(body[:length]))
	require.NoError(t, err)
	rows, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Len(t, rows, size*(1+columns))

	kinds := make([]byte, size)
	values := make([]int, size)
	row := make([]byte, columns)
	for objNum := range size {
		encoded := rows[objNum*(1+columns):][:1+columns]
		require.Equal(t, byte(2), encoded[0], "PNG Up row filter")
		for i := range row {
			row[i] += encoded[1+i]
		}
		kinds[objNum] = row[0]
		for _, b := range row[1 : 1+width] {
			values[objNum] = values[objNum]<<8 | int(b)
		}
	}

	for objNum, kind := range kinds {
		switch kind {
		case 1:
			header := fmt.Sprintf("%d 0 obj\r\n", objNum)
			require.True(t, bytes.HasPrefix(out[values[objNum]:], []byte(header)), "object %d offset", objNum)
		case 2:
			require.Equal(t, byte(1), kinds[values[objNum]], "object %d stream", objNum)
		}
	}
}

func streamText(t *testing.T, stream *objects.Stream) string {
	t.Helper()

	require.NotNil(t, stream)
	acc := objects.NewStreamAcc(stream)
	acc.LoadAllDataFiltered()

	return strings.TrimSpace(string(acc.GetSpan()))
}

// A section with more objects than one object stream holds must split them
// across streams without losing any.
func TestWritePageOrderedSplitsLargeSections(t *testing.T) {
	const annotations = 2*objectStreamCapacity + 3

	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
	}
	var refs strings.Builder
	for i := range annotations {
		fmt.Fprintf(&refs, "%d 0 R ", 4+i)
	}
	objs = append(objs, "<< /Type /Page /Parent 2 0 R /Annots ["+refs.String()+"] >>")
	for i := range annotations {
		objs = append(objs, fmt.Sprintf("<< /Type /Annot /Subtype /Text /Rect [0 0 1 1] /Contents (note %d) >>", i))
	}
	d, e := Open(buildPDF(objs, "1 0 R"))
	require.Equal(t, parser.Success, e)

	out, _ := writePageOrdered(t, d)

	requireCrossReferenceStream(t, out)
	got, e := Open(out)
	require.Equal(t, parser.Success, e)
	annots := got.GetPageDict(0).GetArrayFor("Annots")
	require.Equal(t, annotations, annots.Len())
	for i := range annotations {
		require.Equal(t, fmt.Sprintf("note %d", i), annots.GetDictAt(i).GetByteStringFor("Contents"))
	}
}

func TestWritePageOrderedReportsFailures(t *testing.T) {
	d := pageOrderPDF(t)

	_, err := d.WritePageOrdered(context.Background(), nil)
	require.Error(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	_, err = d.WritePageOrdered(ctx, &out)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, out.Bytes())

	_, err = d.WritePageOrdered(context.Background(), shortPageWriter{})
	require.ErrorIs(t, err, io.ErrShortWrite)
}

func TestWritePageOrderedQPDFValidation(t *testing.T) {
	qpdf, err := exec.LookPath("qpdf")
	if err != nil {
		t.Skip("qpdf is not installed")
	}

	out, _ := writePageOrdered(t, pageOrderPDF(t))
	path := filepath.Join(t.TempDir(), "ordered.pdf")
	require.NoError(t, os.WriteFile(path, out, 0600))
	log, err := exec.Command(qpdf, "--check", path).CombinedOutput()
	require.NoError(t, err, string(log))
}
