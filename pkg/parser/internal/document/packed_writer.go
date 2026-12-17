package document

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/objects"
)

const (
	// packedFileVersion is PDF 1.5, the first version with object streams and
	// cross-reference streams.
	packedFileVersion = 15

	// objectStreamCapacity bounds how many objects a reader must decode to
	// reach one of them.
	objectStreamCapacity = 128

	xrefFree   uint8 = 0
	xrefInUse  uint8 = 1
	xrefPacked uint8 = 2

	xrefFreeGeneration = 0xFFFF
	// pngUpPredictor is the PNG "Up" row filter: each row stores the difference
	// from the row above, which makes ascending offsets highly compressible.
	pngUpPredictor = 2
)

// xrefEntry is one cross-reference stream row (ISO 32000-1, table 18).
type xrefEntry struct {
	kind uint8
	// value is a byte offset for xrefInUse and an object stream number for
	// xrefPacked.
	value uint64
	// index is the position inside the object stream for xrefPacked.
	index uint16
}

// packedFileWriter serialises a PDF whose non-stream objects are packed into
// compressed object streams and whose cross-reference data is a compressed
// stream. Objects are written in call order, so the caller controls which
// bytes sit together. Output is flushed as it grows; a failed write is
// reported by finish.
type packedFileWriter struct {
	w         io.Writer
	buf       bytes.Buffer
	flushSize int
	flushed   int64
	err       error

	// entries is indexed by object number and grows as object streams and the
	// cross-reference stream take numbers above the document's own.
	entries []xrefEntry

	index    bytes.Buffer
	payload  bytes.Buffer
	deflated bytes.Buffer
	zw       *zlib.Writer
}

func newPackedFileWriter(w io.Writer, lastObjNum uint32, flushSize int) *packedFileWriter {
	f := &packedFileWriter{
		w:         w,
		flushSize: flushSize,
		entries:   make([]xrefEntry, int(lastObjNum)+1),
	}
	for i := range f.entries {
		f.entries[i] = xrefEntry{
			kind:  xrefFree,
			index: xrefFreeGeneration,
		}
	}
	f.zw = zlib.NewWriter(&f.deflated)

	return f
}

func (f *packedFileWriter) offset() int64 {
	return f.flushed + int64(f.buf.Len())
}

func (f *packedFileWriter) writeHeader(version int) {
	version = max(version, packedFileVersion)
	fmt.Fprintf(&f.buf, "%%PDF-%d.%d\r\n%%\xA1\xB3\xC5\xD7\r\n", version/10, version%10)
}

// writeSection writes objNums as one contiguous run of bytes: object streams
// holding the non-stream objects, then the stream objects, which cannot be
// packed.
func (f *packedFileWriter) writeSection(objs map[uint32]objects.Object, objNums []uint32) {
	batch := make([]uint32, 0, min(len(objNums), objectStreamCapacity))
	for _, objNum := range objNums {
		obj := objs[objNum]
		if obj == nil || obj.Type() == objects.TypeStream {
			continue
		}
		batch = append(batch, objNum)
		if len(batch) == objectStreamCapacity {
			f.writeObjectStream(objs, batch)
			batch = batch[:0]
		}
	}
	f.writeObjectStream(objs, batch)

	for _, objNum := range objNums {
		if obj := objs[objNum]; obj != nil && obj.Type() == objects.TypeStream {
			f.writeObject(objNum, obj)
		}
	}
}

func (f *packedFileWriter) writeObject(objNum uint32, obj objects.Object) {
	if f.err != nil {
		return
	}
	f.entries[objNum] = xrefEntry{
		kind:  xrefInUse,
		value: uint64(f.offset()),
	}
	fmt.Fprintf(&f.buf, "%d 0 obj\r\n", objNum)
	writePDFObjectBody(&f.buf, obj, map[objects.Object]bool{})
	f.buf.WriteString("\r\nendobj\r\n")
	f.flushIfFull()
}

// writeObjectStream packs objNums into one object stream (ISO 32000-1,
// 7.5.7): an index of "number offset" pairs followed by the object bodies.
func (f *packedFileWriter) writeObjectStream(objs map[uint32]objects.Object, objNums []uint32) {
	if len(objNums) == 0 || f.err != nil {
		return
	}

	streamNum := f.allocate()
	f.index.Reset()
	f.payload.Reset()
	for i, objNum := range objNums {
		fmt.Fprintf(&f.index, "%d %d ", objNum, f.payload.Len())
		writePDFObjectBody(&f.payload, objs[objNum], map[objects.Object]bool{})
		f.payload.WriteByte('\n')
		f.entries[objNum] = xrefEntry{
			kind:  xrefPacked,
			value: uint64(streamNum),
			index: uint16(i),
		}
	}

	dict := objects.NewDictionary()
	dict.SetNewNameFor("Type", "ObjStm")
	dict.SetNewNumberFor("N", int32(len(objNums)))
	dict.SetNewNumberFor("First", int32(f.index.Len()))
	f.writeFlateStream(streamNum, dict, f.index.Bytes(), f.payload.Bytes())
}

// finish writes the cross-reference stream, which also carries the trailer
// keys, and flushes the remaining output.
func (f *packedFileWriter) finish(trailer *objects.Dictionary) error {
	if f.err != nil {
		return f.err
	}

	streamNum := f.allocate()
	offset := f.offset()
	f.entries[streamNum] = xrefEntry{
		kind:  xrefInUse,
		value: uint64(offset),
	}

	// The widest value is this stream's own offset or the highest object
	// stream number, whichever is larger.
	valueWidth := byteWidth(max(uint64(offset), uint64(len(f.entries))))
	columns := 1 + valueWidth + 2
	f.payload.Reset()
	row := make([]byte, columns)
	above := make([]byte, columns)
	for _, entry := range f.entries {
		row[0] = entry.kind
		putUintBE(row[1:1+valueWidth], entry.value)
		binary.BigEndian.PutUint16(row[1+valueWidth:], entry.index)

		f.payload.WriteByte(pngUpPredictor)
		for i := range row {
			f.payload.WriteByte(row[i] - above[i])
		}
		row, above = above, row
	}

	trailer.SetNewNameFor("Type", "XRef")
	trailer.SetNewNumberFor("Size", int32(len(f.entries)))
	widths := trailer.SetNewArrayFor("W")
	for _, width := range []int{1, valueWidth, 2} {
		widths.Append(objects.NewNumberFromInt(int32(width)))
	}
	parms := trailer.SetNewDictFor("DecodeParms")
	parms.SetNewNumberFor("Predictor", 10+pngUpPredictor)
	parms.SetNewNumberFor("Columns", int32(columns))
	f.writeFlateStream(streamNum, trailer, f.payload.Bytes())
	fmt.Fprintf(&f.buf, "startxref\r\n%d\r\n%%%%EOF\r\n", offset)

	return f.flush()
}

func (f *packedFileWriter) writeFlateStream(objNum uint32, dict *objects.Dictionary, parts ...[]byte) {
	f.deflated.Reset()
	f.zw.Reset(&f.deflated)
	for _, part := range parts {
		// Writes to a bytes.Buffer cannot fail.
		_, _ = f.zw.Write(part)
	}
	_ = f.zw.Close()

	dict.SetNewNameFor("Filter", "FlateDecode")
	dict.SetNewNumberFor("Length", int32(f.deflated.Len()))
	f.entries[objNum] = xrefEntry{
		kind:  xrefInUse,
		value: uint64(f.offset()),
	}
	fmt.Fprintf(&f.buf, "%d 0 obj\r\n", objNum)
	writePDFDictionary(&f.buf, dict, map[objects.Object]bool{})
	f.buf.WriteString("\r\nstream\r\n")
	f.buf.Write(f.deflated.Bytes())
	f.buf.WriteString("\r\nendstream\r\nendobj\r\n")
	f.flushIfFull()
}

func (f *packedFileWriter) allocate() uint32 {
	f.entries = append(f.entries, xrefEntry{})

	return uint32(len(f.entries) - 1)
}

func (f *packedFileWriter) flushIfFull() {
	if f.buf.Len() >= f.flushSize {
		_ = f.flush()
	}
}

func (f *packedFileWriter) flush() error {
	if f.err != nil {
		return f.err
	}
	n, err := f.w.Write(f.buf.Bytes())
	if err == nil && n != f.buf.Len() {
		err = io.ErrShortWrite
	}
	f.flushed += int64(n)
	f.buf.Reset()
	f.err = err

	return err
}

func byteWidth(value uint64) int {
	return max((bits.Len64(value)+7)/8, 1)
}

func putUintBE(dst []byte, value uint64) {
	for i := len(dst) - 1; i >= 0; i-- {
		dst[i] = byte(value)
		value >>= 8
	}
}
